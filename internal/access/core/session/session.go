package session

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Channel is the login path a session came through.
type Channel string

// The channels a session comes through. infraweave's CLI is
// INFRAWEAVECTL.
//
// ref: decision 0006 § "Token kinds"
const (
	ChannelUnknown      Channel = "UNKNOWN"
	ChannelWeb          Channel = "WEB"
	ChannelTerraformCLI Channel = "TERRAFORM_CLI"
	ChannelCLI          Channel = "INFRAWEAVECTL"
)

// Session is the row behind a credential: revoking it revokes every token
// that names it as its jti.
type Session struct {
	ID             kernel.ULID
	OrganizationID kernel.OrganizationID
	// AccountID is the one account the session works in; zero for an
	// organization, break-glass or operator session, and for a member no
	// account admits.
	AccountID kernel.AccountID
	Channel   Channel
	ActorKind kernel.PrincipalKind
	ActorID   kernel.ULID
	MemberID  kernel.MemberID
	Login     string
	Name      string
	Email     string
	Admin     bool
	Teams     []string
	// OriginalMember and OriginalTeams retain authentication facts before
	// account LOGIN policies rewrite effective Teams. Unknown upstream
	// membership stays nil; a known null team list has OriginalTeamsKnown.
	OriginalMember     *bool
	OriginalTeamsKnown bool
	OriginalTeams      []string
	// The authenticating provider/subject belong to this exact session,
	// independently of the member's other linked identities.
	IdentityProviderID kernel.ULID
	IDPSubject         *string
	// IdentitySource is the provider's kind as an audit trail names it:
	// oidc, saml or github. It is the provider's, read with the session,
	// not the session's own.
	IdentitySource string
	// IDPSID is the provider's session the ID token named as sid, which a
	// back-channel logout ends the session by; empty when it named none.
	IDPSID string
	// IDPAdmin marks a session whose identity provider asserted the
	// organization admin role at its sign-in, as a GitHub OAuth provider
	// does for its GitHub organization's admins: the session's member holds
	// organization-admin without a row, in that session's line of account
	// switches alone.
	IDPAdmin  bool
	Scopes    []string
	IPAddress string
	CreatedAt time.Time
	ExpiresAt time.Time
	// IdleExpiresAt ends a browser session that goes unused; zero for
	// sessions that have no idle limit.
	IdleExpiresAt time.Time
	RevokedAt     time.Time
	// SecretHash is the SHA-256 of a browser session's cookie secret; nil
	// for a session a token names.
	SecretHash []byte
	// ParentID is a CLI session's browser session, which it outlives.
	ParentID kernel.ULID
	// ClientID and Resource are an OAuth grant's client and the MCP
	// resource its access tokens name as aud; empty for any other
	// session.
	ClientID string
	Resource string
	// MFAAssertedAt is when a security key's assertion last proved the
	// session's member at the browser, and ReauthenticatedAt when a fresh
	// sign-in through an identity provider last did; zero for never. A
	// session an account switch or a CLI token derives keeps both.
	MFAAssertedAt     time.Time
	ReauthenticatedAt time.Time
	// OrganizationIdle is the session's organization's idle limit, which
	// shortens the installation's when set; zero is the installation's. It
	// is the organization's, read with the session, not the session's own.
	OrganizationIdle time.Duration
}

// Idle is the idle limit of the session given the installation's idle:
// the organization's when it is shorter.
func (s Session) Idle(idle time.Duration) time.Duration {
	if s.OrganizationIdle > 0 && s.OrganizationIdle < idle {
		return s.OrganizationIdle
	}
	return idle
}

// Live reports whether the session authenticates at now: not revoked, and
// before its absolute and idle ends.
func (s Session) Live(now time.Time) bool {
	return s.RevokedAt.IsZero() && now.Before(s.ExpiresAt) &&
		(s.IdleExpiresAt.IsZero() || now.Before(s.IdleExpiresAt))
}

// Principal is who a request with the session's credential acts as.
func (s Session) Principal() kernel.Principal {
	return kernel.Principal{
		Kind:           s.ActorKind,
		ActorID:        s.ActorID,
		OrganizationID: s.OrganizationID,
		AccountID:      s.AccountID,
		MemberID:       s.MemberID,
		SessionID:      s.ID,
		Login:          s.Login,
		Name:           s.Name,
		Teams:          s.Teams,
		Admin:          s.Admin,
		Channel:        string(s.Channel),
		Scopes:         s.Scopes,
		Source:         s.source(),
		Identity:       s.identity(),
	}
}

// source and identity name the session's actor in an audit trail: a member
// by the login its identity provider asserted, an API key by its ID and any
// other by the login its session has. A run has neither.
func (s Session) source() string {
	switch s.ActorKind {
	case kernel.PrincipalUser:
		return s.IdentitySource
	case kernel.PrincipalAPIKey:
		return kernel.SourceAPIKey
	case kernel.PrincipalOrganization:
		return kernel.SourceOrganization
	case kernel.PrincipalBreakGlass:
		return kernel.SourceBreakGlass
	case kernel.PrincipalOperator:
		return kernel.SourceOperator
	case kernel.PrincipalSCIM:
		return kernel.SourceSCIM
	case kernel.PrincipalRun, kernel.PrincipalWorker, kernel.PrincipalRunner, kernel.PrincipalAnonymous, kernel.PrincipalChat:
	}
	return ""
}

func (s Session) identity() string {
	switch {
	case s.source() == "":
		return ""
	case s.ActorKind == kernel.PrincipalAPIKey:
		return s.ActorID.String()
	}
	return s.Login
}

// keyPrefix starts a session's message on infraweave_invalidate.
const keyPrefix = "session:"

// Key is the message a revocation sends on infraweave_invalidate, so every
// replica drops the session from its cache.
func Key(id kernel.ULID) string { return keyPrefix + id.String() }

// ParseKey reads the session a message names, and false for any other
// message.
func ParseKey(payload string) (kernel.ULID, bool) {
	raw, ok := strings.CutPrefix(payload, keyPrefix)
	if !ok {
		return kernel.ULID{}, false
	}
	id, err := kernel.ParseULID(raw)
	return id, err == nil
}

// CacheTTL is how long a replica trusts a session it read without reading
// it again, which bounds a revocation whose message is lost (decision
// 0006 § "Sessions").
const CacheTTL = 60 * time.Second

// sweepAt is the size at which a load drops the expired entries first, so
// sessions no request names again do not pile up.
const sweepAt = 1 << 14

// Cache is a replica's sessions, read through load and kept for CacheTTL,
// or until Drop or Flush.
type Cache struct {
	load func(context.Context, kernel.ULID) (Session, error)
	now  func() time.Time

	mu      sync.Mutex
	entries map[kernel.ULID]entry
}

type entry struct {
	s  Session
	at time.Time
}

// NewCache returns a cache that reads through load on the clock now.
func NewCache(load func(context.Context, kernel.ULID) (Session, error), now func() time.Time) *Cache {
	return &Cache{load: load, now: now, entries: map[kernel.ULID]entry{}}
}

// Get returns the session id, from the cache while it is younger than
// CacheTTL. A failed load is not cached.
func (c *Cache) Get(ctx context.Context, id kernel.ULID) (Session, error) {
	now := c.now()
	c.mu.Lock()
	e, ok := c.entries[id]
	c.mu.Unlock()
	if ok && now.Sub(e.at) < CacheTTL {
		return e.s, nil
	}
	s, err := c.load(ctx, id)
	if err != nil {
		return Session{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= sweepAt {
		for k, e := range c.entries {
			if now.Sub(e.at) >= CacheTTL {
				delete(c.entries, k)
			}
		}
	}
	c.entries[id] = entry{s: s, at: now}
	return s, nil
}

// Drop forgets the session id, so the next Get reads it again.
func (c *Cache) Drop(id kernel.ULID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, id)
}

// Flush forgets every session, as a lost notification connection requires.
func (c *Cache) Flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.entries)
}
