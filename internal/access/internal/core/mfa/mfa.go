package mfa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/orgadmin"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/organization"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
)

// The limits of the ceremonies and of MFA enforcement.
//
// ref: decision 0006 § "Human login"
const (
	// ChallengeTTL is how long a started ceremony waits for its finish.
	ChallengeTTL = 5 * time.Minute
	// ReauthenticationTTL is how recent a member's re-authentication must
	// be for the member to change MFA enforcement.
	ReauthenticationTTL = 10 * time.Minute
	// MaxName is the longest security key name, in characters.
	MaxName = 100
)

// The organization trail's actions of MFA enforcement and security keys,
// and the resource type a key is.
const (
	ActionEnforce   = audit.OrganizationMFAEnforce
	ActionKeyCreate = audit.SecurityKeyCreate
	ActionKeyDelete = audit.SecurityKeyDelete
	ResourceKey     = "SECURITY_KEY"
)

// Purpose is what a ceremony is started for.
type Purpose string

// The purposes of a ceremony, as security_key_challenges.purpose holds
// them.
const (
	PurposeRegistration Purpose = "registration"
	PurposeAssertion    Purpose = "assertion"
)

// Member is the member a ceremony is for.
type Member struct {
	ID          kernel.MemberID
	Login, Name string
}

// Key is a member's security key. Owner is its member's login.
type Key struct {
	ID             kernel.ULID
	OrganizationID kernel.OrganizationID
	MemberID       kernel.MemberID
	Owner          string
	Name           string
	CredentialID   []byte
	PublicKey      []byte
	SignCount      uint32
	BackupEligible bool
	CreatedAt      time.Time
	LastUsedAt     time.Time
}

// Holder is who a ceremony is for and what it is bound to: a member's
// browser session, or a sign-in held for the member's assertion. Its
// finish must come from the same.
type Holder struct {
	OrganizationID kernel.OrganizationID
	Member         Member
	SessionID      kernel.ULID
	SignInID       kernel.ULID
}

// Challenge is a started ceremony, a security_key_challenges row.
type Challenge struct {
	ID             kernel.ULID
	OrganizationID kernel.OrganizationID
	MemberID       kernel.MemberID
	SessionID      kernel.ULID
	SignInID       kernel.ULID
	Purpose        Purpose
	Challenge      string
	CreatedAt      time.Time
	ExpiresAt      time.Time
}

var (
	// ErrRegistered refuses a held sign-in's registration of a member that
	// has a key: a held sign-in registers only a member's first key, and
	// asserts with it.
	ErrRegistered = errors.New("the member has a security key")
	// ErrNoKey refuses an assertion by a member without a key.
	ErrNoKey = errors.New("the member has no security key")
	// ErrChallenge refuses a finish that names no live challenge of its
	// holder and purpose: unknown, used, expired, or another's.
	ErrChallenge = errors.New("no such ceremony")
	// ErrLastKey refuses the deletion of a member's own last key, or all
	// of its keys, while its organization enforces MFA.
	ErrLastKey = errors.New("the member's last security key while MFA is enforced")
	// ErrNoMember refuses a key operation by a principal that names no
	// member.
	ErrNoMember = errors.New("the caller is no member")
	// ErrNoSSO refuses enforcing MFA in an organization without an
	// enabled OIDC or SAML provider.
	ErrNoSSO = errors.New("no enabled OIDC or SAML provider")
	// ErrReauthenticate refuses a member's change of MFA enforcement
	// without a re-authentication within ReauthenticationTTL.
	ErrReauthenticate = errors.New("a re-authentication is required")
	// ErrDuplicate refuses a credential the organization holds already.
	ErrDuplicate = errors.New("the security key is registered already")
)

// Store keeps the security keys, the ceremonies and the organization's MFA
// enforcement. Everything is scoped to an organization, so a row of
// another organization is port.ErrNotFound.
type Store interface {
	// Organization reads org.
	Organization(ctx context.Context, org kernel.OrganizationID) (organization.Organization, error)
	CreateChallenge(ctx context.Context, c Challenge) error
	// ConsumeChallenge marks org's live challenge id consumed and returns
	// it; none, a consumed one or an expired one is port.ErrNotFound.
	ConsumeChallenge(ctx context.Context, org kernel.OrganizationID, id kernel.ULID) (Challenge, error)
	// MemberKeys are the member's keys, oldest first.
	MemberKeys(ctx context.Context, org kernel.OrganizationID, m kernel.MemberID) ([]Key, error)
	// Keys are every key of org, oldest first.
	Keys(ctx context.Context, org kernel.OrganizationID) ([]Key, error)
	// AddKey stores k and records e; a credential org holds is
	// ErrDuplicate.
	AddKey(ctx context.Context, k Key, e kernel.OrganizationAuditEntry) error
	// UseKey records k's assertion at at with the counter k carries, when
	// the key's counter is still was; otherwise it is ErrClone, as another
	// assertion moved it meanwhile.
	UseKey(ctx context.Context, k Key, was uint32, at time.Time) error
	// DeleteKeys deletes org's keys ids and records e for each in one
	// transaction, and returns them as they were. With last set, the
	// deletion is ErrLastKey when it leaves the member m no key while org
	// enforces MFA, decided under the organization's row lock.
	DeleteKeys(ctx context.Context, org kernel.OrganizationID, m kernel.MemberID, ids []kernel.ULID, last bool, e func(Key) kernel.OrganizationAuditEntry) ([]Key, error)
	// AssertSession records an assertion of the session id's member at at.
	AssertSession(ctx context.Context, id kernel.ULID, at time.Time) error
	// SetEnforced sets org's enforcement and records e; enabling it
	// needs an enabled OIDC or SAML provider, else ErrNoSSO, and revokes
	// every person's session of org but keep, which it returns, all
	// under the organization's row lock.
	SetEnforced(ctx context.Context, org kernel.OrganizationID, on bool, keep kernel.ULID, e kernel.OrganizationAuditEntry) ([]kernel.ULID, error)
}

// Sessions reads the session a principal acts through; port.Sessions is
// one.
type Sessions interface {
	Session(ctx context.Context, id kernel.ULID) (session.Session, error)
}

// Admins decides whether a principal holds the organization role;
// *orgadmin.Service is one.
type Admins interface {
	Admit(ctx context.Context, by orgadmin.Actor) error
}

// Deps are what the service needs.
type Deps struct {
	Store Store
	// Party is nil without a public URL whose host is a domain name:
	// every ceremony and enabling enforcement are then ErrNoRelyingParty.
	Party    *RelyingParty
	Sessions Sessions
	Admins   Admins
	// Drop drops a revoked or changed session from this replica's cache
	// at once.
	Drop func(kernel.ULID)
	Now  func() time.Time
}

// Service registers members' security keys and asserts with them, lists
// and deletes them, and enforces MFA in an organization.
//
// ref: decision 0006 § "Human login"
type Service struct{ d Deps }

// NewService returns the service on d.
func NewService(d Deps) *Service { return &Service{d: d} }

// Begin starts a ceremony of purpose for h and answers its options and
// the challenge ID its finish names. A held sign-in registers a key only
// for a member without one (ErrRegistered); an assertion needs a key
// (ErrNoKey); and either needs a relying party (ErrNoRelyingParty).
func (s *Service) Begin(ctx context.Context, h Holder, purpose Purpose) (json.RawMessage, kernel.ULID, error) {
	if s.d.Party == nil {
		return nil, kernel.ULID{}, ErrNoRelyingParty
	}
	keys, err := s.d.Store.MemberKeys(ctx, h.OrganizationID, h.Member.ID)
	if err != nil {
		return nil, kernel.ULID{}, err //nolint:wrapcheck // the store names the read
	}
	var (
		opts      json.RawMessage
		challenge string
	)
	switch purpose {
	case PurposeRegistration:
		if !h.SignInID.IsZero() && len(keys) > 0 {
			return nil, kernel.ULID{}, ErrRegistered
		}
		opts, challenge, err = s.d.Party.BeginRegistration(h.Member, keys)
	default:
		if len(keys) == 0 {
			return nil, kernel.ULID{}, ErrNoKey
		}
		opts, challenge, err = s.d.Party.BeginAssertion(h.Member, keys)
	}
	if err != nil {
		return nil, kernel.ULID{}, err
	}
	now := s.d.Now()
	c := Challenge{
		ID: kernel.NewULID(), OrganizationID: h.OrganizationID, MemberID: h.Member.ID,
		SessionID: h.SessionID, SignInID: h.SignInID, Purpose: purpose, Challenge: challenge,
		CreatedAt: now, ExpiresAt: now.Add(ChallengeTTL),
	}
	if err := s.d.Store.CreateChallenge(ctx, c); err != nil {
		return nil, kernel.ULID{}, err //nolint:wrapcheck // the store names the write
	}
	return opts, c.ID, nil
}

// Registered reports whether h's member has a security key.
func (s *Service) Registered(ctx context.Context, h Holder) (bool, error) {
	keys, err := s.d.Store.MemberKeys(ctx, h.OrganizationID, h.Member.ID)
	return len(keys) > 0, err //nolint:wrapcheck // the store names the read
}

// consume consumes the challenge raw names, which must be h's, of purpose.
func (s *Service) consume(ctx context.Context, h Holder, raw string, purpose Purpose) (Challenge, error) {
	id, err := kernel.ParseULID(raw)
	if err != nil {
		return Challenge{}, ErrChallenge
	}
	c, err := s.d.Store.ConsumeChallenge(ctx, h.OrganizationID, id)
	if errors.Is(err, port.ErrNotFound) {
		return Challenge{}, ErrChallenge
	}
	if err != nil {
		return Challenge{}, err //nolint:wrapcheck // the store names the write
	}
	if c.Purpose != purpose || c.MemberID != h.Member.ID || c.SessionID != h.SessionID || c.SignInID != h.SignInID {
		return Challenge{}, ErrChallenge
	}
	return c, nil
}

// Register finishes the registration the challenge names with the
// credential the browser created, as a key named name of h's member. A
// name that is blank or longer than MaxName is an
// *organization.FieldError naming name.
func (s *Service) Register(ctx context.Context, h Holder, challenge, name string, credential []byte) (Key, error) {
	switch {
	case strings.TrimSpace(name) == "":
		return Key{}, &organization.FieldError{Field: "name", Reason: "is empty"}
	case utf8.RuneCountInString(name) > MaxName:
		return Key{}, &organization.FieldError{Field: "name", Reason: fmt.Sprintf("is longer than %d characters", MaxName)}
	}
	c, err := s.consume(ctx, h, challenge, PurposeRegistration)
	if err != nil {
		return Key{}, err
	}
	keys, err := s.d.Store.MemberKeys(ctx, h.OrganizationID, h.Member.ID)
	if err != nil {
		return Key{}, err //nolint:wrapcheck // the store names the read
	}
	if !h.SignInID.IsZero() && len(keys) > 0 {
		return Key{}, ErrRegistered
	}
	k, err := s.d.Party.FinishRegistration(h.Member, keys, c.Challenge, credential)
	if err != nil {
		return Key{}, err
	}
	now := s.d.Now()
	k.ID, k.OrganizationID, k.MemberID, k.Owner = kernel.NewULID(), h.OrganizationID, h.Member.ID, h.Member.Login
	k.Name, k.CreatedAt = name, now
	e := entry(kernel.Principal{
		Kind: kernel.PrincipalUser, ActorID: h.Member.ID.ULID, OrganizationID: h.OrganizationID,
	}, "", ActionKeyCreate, "CREATE", k, now)
	if err := s.d.Store.AddKey(ctx, k, e); err != nil {
		return Key{}, err //nolint:wrapcheck // the store names the write and ErrDuplicate
	}
	return k, nil
}

// Assert finishes the assertion the challenge names with the browser's
// assertion by one of h's member's keys, and records the key's use. A
// session holder's session records the assertion too.
func (s *Service) Assert(ctx context.Context, h Holder, challenge string, assertion []byte) (Key, error) {
	c, err := s.consume(ctx, h, challenge, PurposeAssertion)
	if err != nil {
		return Key{}, err
	}
	keys, err := s.d.Store.MemberKeys(ctx, h.OrganizationID, h.Member.ID)
	if err != nil {
		return Key{}, err //nolint:wrapcheck // the store names the read
	}
	used, err := s.d.Party.FinishAssertion(h.Member, keys, c.Challenge, assertion)
	if err != nil {
		return Key{}, err
	}
	was := uint32(0)
	for _, k := range keys {
		if k.ID == used.ID {
			was = k.SignCount
		}
	}
	now := s.d.Now()
	if err := s.d.Store.UseKey(ctx, used, was, now); err != nil {
		return Key{}, err //nolint:wrapcheck // the store names the write and ErrClone
	}
	used.LastUsedAt = now
	if !h.SessionID.IsZero() {
		if err := s.d.Store.AssertSession(ctx, h.SessionID, now); err != nil {
			return Key{}, err //nolint:wrapcheck // as above
		}
		s.d.Drop(h.SessionID)
	}
	return used, nil
}

// admin reports whether by holds the organization role.
func (s *Service) admin(ctx context.Context, by orgadmin.Actor) (bool, error) {
	err := s.d.Admins.Admit(ctx, by)
	if errors.Is(err, orgadmin.ErrForbidden) {
		return false, nil
	}
	return err == nil, err //nolint:wrapcheck // the store names the read
}

// Keys lists the keys by may see: an organization admin's, the
// break-glass admin's among them, every key of the organization, any
// other member's its own.
func (s *Service) Keys(ctx context.Context, by orgadmin.Actor) ([]Key, error) {
	p := by.Principal
	admin, err := s.admin(ctx, by)
	if err != nil {
		return nil, err
	}
	if admin {
		return s.d.Store.Keys(ctx, p.OrganizationID) //nolint:wrapcheck // the store names the read
	}
	if p.MemberID.IsZero() {
		return nil, ErrNoMember
	}
	return s.d.Store.MemberKeys(ctx, p.OrganizationID, p.MemberID) //nolint:wrapcheck // as above
}

// Own are the keys of p's member, and never another's; none for a
// principal of no member.
func (s *Service) Own(ctx context.Context, p kernel.Principal) ([]Key, error) {
	if p.Kind != kernel.PrincipalUser || p.MemberID.IsZero() {
		return nil, nil
	}
	return s.d.Store.MemberKeys(ctx, p.OrganizationID, p.MemberID) //nolint:wrapcheck // the store names the read
}

// Delete deletes the key raw names: a member's own, or an organization
// admin's any. Another member's key, for a member that is no organization
// admin, is port.ErrNotFound, as Keys does not list it. A member's own
// last key while the organization enforces MFA is ErrLastKey.
func (s *Service) Delete(ctx context.Context, by orgadmin.Actor, raw string) (Key, error) {
	p := by.Principal
	id, err := kernel.ParseULID(raw)
	if err != nil {
		return Key{}, fmt.Errorf("%w: security key %q", port.ErrNotFound, raw)
	}
	keys, err := s.Keys(ctx, by)
	if err != nil {
		return Key{}, err
	}
	for _, k := range keys {
		if k.ID != id {
			continue
		}
		own := !p.MemberID.IsZero() && k.MemberID == p.MemberID
		out, err := s.d.Store.DeleteKeys(ctx, p.OrganizationID, k.MemberID, []kernel.ULID{id}, own, s.deleted(by))
		if err != nil {
			return Key{}, err //nolint:wrapcheck // the store names the write and ErrLastKey
		}
		return out[0], nil
	}
	return Key{}, fmt.Errorf("%w: security key %s", port.ErrNotFound, id)
}

// DeleteAll deletes every key of by's member and answers them, which
// the organization's MFA enforcement refuses with ErrLastKey while the
// member has a key. A principal of no member is ErrNoMember.
func (s *Service) DeleteAll(ctx context.Context, by orgadmin.Actor) ([]Key, error) {
	p := by.Principal
	if p.MemberID.IsZero() {
		return nil, ErrNoMember
	}
	keys, err := s.d.Store.MemberKeys(ctx, p.OrganizationID, p.MemberID)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	ids := make([]kernel.ULID, 0, len(keys))
	for _, k := range keys {
		ids = append(ids, k.ID)
	}
	//nolint:wrapcheck // the store names the write and ErrLastKey
	return s.d.Store.DeleteKeys(ctx, p.OrganizationID, p.MemberID, ids, true, s.deleted(by))
}

// deleted is the trail entry of by's deletion of a key.
func (s *Service) deleted(by orgadmin.Actor) func(Key) kernel.OrganizationAuditEntry {
	now := s.d.Now()
	return func(k Key) kernel.OrganizationAuditEntry {
		return entry(by.Principal, by.RemoteIP, ActionKeyDelete, "DELETE", k, now)
	}
}

// Enforced reports whether by's organization enforces MFA, to its
// organization admins.
func (s *Service) Enforced(ctx context.Context, by orgadmin.Actor) (bool, error) {
	if err := s.d.Admins.Admit(ctx, by); err != nil {
		return false, err //nolint:wrapcheck // ErrForbidden, answered as it is
	}
	o, err := s.d.Store.Organization(ctx, by.Principal.OrganizationID)
	if err != nil {
		return false, err //nolint:wrapcheck // the store names the read
	}
	return o.MFAEnforced, nil
}

// Toggle flips by's organization's enforcement and answers the new value.
// A member's session needs a re-authentication within
// ReauthenticationTTL (ErrReauthenticate); the break-glass admin's needs
// none. Enabling needs a relying party (ErrNoRelyingParty) and an enabled
// OIDC or SAML provider (ErrNoSSO), and revokes every person's session of
// the organization but by's, on every replica.
//
// ref: decision 0006 § "Members and identity providers"
func (s *Service) Toggle(ctx context.Context, by orgadmin.Actor) (bool, error) {
	p := by.Principal
	if err := s.d.Admins.Admit(ctx, by); err != nil {
		return false, err //nolint:wrapcheck // ErrForbidden, answered as it is
	}
	now := s.d.Now()
	if p.Kind != kernel.PrincipalBreakGlass {
		ss, err := s.d.Sessions.Session(ctx, p.SessionID)
		if err != nil {
			return false, err //nolint:wrapcheck // the store names the read
		}
		if ss.ReauthenticatedAt.IsZero() || now.Sub(ss.ReauthenticatedAt) > ReauthenticationTTL {
			return false, ErrReauthenticate
		}
	}
	o, err := s.d.Store.Organization(ctx, p.OrganizationID)
	if err != nil {
		return false, err //nolint:wrapcheck // the store names the read
	}
	on := !o.MFAEnforced
	// Enforcing without a relying party would hold every member's sign-in
	// for an assertion no key can make; disabling stays open to repair it.
	if on && s.d.Party == nil {
		return false, ErrNoRelyingParty
	}
	b, _ := json.Marshal(map[string]bool{"mfaEnforced": on}) //nolint:errchkjson // a boolean
	ids, err := s.d.Store.SetEnforced(ctx, p.OrganizationID, on, p.SessionID, kernel.OrganizationAuditEntry{
		OrganizationID: p.OrganizationID, ActorKind: p.Kind, ActorID: p.ActorID.String(),
		Action: ActionEnforce, EventType: "UPDATE",
		AffectedResource: kernel.AuditResource{Type: orgadmin.ResourceOrganization, ID: string(o.Slug)},
		Body:             b, RemoteIP: by.RemoteIP, CreatedAt: now,
	})
	if err != nil {
		return false, err //nolint:wrapcheck // the store names the write and ErrNoSSO
	}
	for _, id := range ids {
		s.d.Drop(id)
	}
	return on, nil
}

// entry is the trail entry of p's change to the key k.
func entry(p kernel.Principal, ip, action, eventType string, k Key, at time.Time) kernel.OrganizationAuditEntry {
	b, _ := json.Marshal(map[string]string{ //nolint:errchkjson // strings
		"name": k.Name, "owner": k.Owner,
	})
	return kernel.OrganizationAuditEntry{
		OrganizationID: k.OrganizationID, ActorKind: p.Kind, ActorID: p.ActorID.String(),
		Action: action, EventType: eventType,
		AffectedResource: kernel.AuditResource{Type: ResourceKey, ID: k.ID.String()},
		Body:             b, RemoteIP: ip, CreatedAt: at,
	}
}
