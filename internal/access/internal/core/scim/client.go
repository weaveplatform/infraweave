package scim

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/orgadmin"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/token"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
)

// BasePath is the SCIM service's path below server.public_url, its
// tokens' audience with it.
const BasePath = accessapi.SCIMBaseURL

// TokenPath is the token endpoint a SCIM client trades its credentials
// at, the authorization server's.
const TokenPath = accessapi.OAuthTokenPattern

// TokenTTL is a SCIM token's life.
//
// ref: decision 0006 § "Human login"
const TokenTTL = time.Hour

// Subject is the prefix of a SCIM token's sub, before the client's ID.
//
// ref: decision 0006 § "Token kinds"
const Subject = "scim::"

// Feature is the catalogue feature SCIM provisioning and its client need.
//
// ref: decision 0021 § "The feature catalogue (PD-05)"
const Feature = "scim"

// The organization trail's actions on SCIM clients, and the resource type
// they affect.
const (
	ActionClientCreate = audit.SCIMClientCreate
	ActionClientReset  = audit.SCIMClientReset
	ActionClientDelete = audit.SCIMClientDelete
	ResourceClient     = "SCIM_CLIENT"
)

var (
	// ErrExists refuses a second SCIM client of a provider.
	ErrExists = errors.New("SCIM client exists")
	// ErrNoProvider refuses a SCIM client operation of an organization
	// with no enabled OIDC or SAML provider to sign provisioned members in.
	ErrNoProvider = errors.New("no enabled OIDC or SAML provider")
	// ErrInvalidClient refuses a client-credentials grant whose client ID
	// or secret is not a SCIM client's, or whose organization's tier no
	// longer includes SCIM.
	ErrInvalidClient = errors.New("invalid SCIM client")
)

// Client is an identity provider's SCIM client. SecretHash is the SHA-256
// of its secret, which is answered once.
type Client struct {
	OrganizationID kernel.OrganizationID
	ID             kernel.ULID
	ProviderID     kernel.ULID
	SecretHash     []byte
	CreatedAt      time.Time
}

// ClientStore keeps SCIM clients and their tokens' sessions. Each write
// records e, its organization trail entry, in its own transaction.
type ClientStore interface {
	// Providers are org's identity providers.
	Providers(ctx context.Context, org kernel.OrganizationID) ([]sso.Provider, error)
	// SCIMClient is the provider's client; port.ErrNotFound when it has
	// none.
	SCIMClient(ctx context.Context, org kernel.OrganizationID, provider kernel.ULID) (Client, error)
	// SCIMClientByID reads the client id of any organization;
	// port.ErrNotFound when there is none.
	SCIMClientByID(ctx context.Context, id kernel.ULID) (Client, error)
	// CreateSCIMClient inserts c; a provider with a client is ErrExists.
	CreateSCIMClient(ctx context.Context, c Client, e kernel.OrganizationAuditEntry) error
	// ReplaceSCIMClient replaces the provider's client with next, revoking
	// the old client's sessions, which it returns; a provider with none is
	// port.ErrNotFound.
	ReplaceSCIMClient(ctx context.Context, next Client, e kernel.OrganizationAuditEntry) ([]kernel.ULID, error)
	// DeleteSCIMClient deletes the provider's client and revokes its
	// sessions, which it returns; a provider with none is
	// port.ErrNotFound.
	DeleteSCIMClient(ctx context.Context, org kernel.OrganizationID, provider kernel.ULID, e kernel.OrganizationAuditEntry) ([]kernel.ULID, error)
	// CreateSession inserts a SCIM token's session.
	CreateSession(ctx context.Context, s session.Session) error
}

// Admins admit the organization's admins; orgadmin.Service is one.
type Admins interface {
	Admit(ctx context.Context, by orgadmin.Actor) error
}

// Issuer issues SCIM tokens; *token.Service is one.
type Issuer interface {
	Issue(ctx context.Context, r token.Request) (string, token.Claims, error)
}

// ClientDeps are what the client service needs.
type ClientDeps struct {
	Store  ClientStore
	Admins Admins
	Tokens Issuer
	// Features checks Feature at each grant; nil checks none, as billing
	// off admits every feature.
	Features featuresapi.Options
	// Drop drops a revoked session from this replica's cache at once.
	Drop func(kernel.ULID)
	// PublicURL is server.public_url, the base of the connector URL and
	// the token endpoint, and with BasePath every SCIM token's aud.
	PublicURL string
	Now       func() time.Time
}

// Clients manages the SCIM client of an organization's sign-in provider
// for the SSO tag, and grants its tokens at the token endpoint.
//
// ref: decision 0006 § "Human login"
type Clients struct{ d ClientDeps }

// NewClients returns the service on d.
func NewClients(d ClientDeps) *Clients { return &Clients{d: d} }

// Settings is a client as the SSO tag answers it: Secret is empty but
// once, when it is created or reset.
type Settings struct {
	Client              Client
	Secret              string
	ConnectorBaseURL    string
	AccessTokenEndpoint string
}

// Audience is the SCIM base URL, every SCIM token's aud.
func Audience(publicURL string) string {
	return strings.TrimSuffix(publicURL, "/") + BasePath
}

// SignInProvider is the provider whose SCIM client the SSO tag
// addresses: the default SAML provider when it is enabled, otherwise the
// default OIDC provider when it is. Neither is ErrNoProvider.
//
// ref: decision 0006 § "Members and identity providers"
func SignInProvider(providers []sso.Provider) (sso.Provider, error) {
	for _, k := range []sso.Kind{sso.SAML, sso.OIDC} {
		for _, p := range providers {
			if p.Kind == k && p.Default && p.Enabled() {
				return p, nil
			}
		}
	}
	return sso.Provider{}, fmt.Errorf("%w: SCIM provisions the members of an enabled OIDC or SAML provider", ErrNoProvider)
}

// provider admits by and reads the organization's sign-in provider.
func (c *Clients) provider(ctx context.Context, by orgadmin.Actor) (sso.Provider, error) {
	if err := c.d.Admins.Admit(ctx, by); err != nil {
		return sso.Provider{}, err //nolint:wrapcheck // orgadmin.ErrForbidden, answered as it is
	}
	ps, err := c.d.Store.Providers(ctx, by.Principal.OrganizationID)
	if err != nil {
		return sso.Provider{}, err //nolint:wrapcheck // the store names the read
	}
	return SignInProvider(ps)
}

// settings is cl as the tag answers it, with secret.
func (c *Clients) settings(cl Client, secret string) Settings {
	base := strings.TrimSuffix(c.d.PublicURL, "/")
	return Settings{
		Client: cl, Secret: secret,
		ConnectorBaseURL: base + BasePath, AccessTokenEndpoint: base + TokenPath,
	}
}

// Get is the SCIM client of the caller's organization's sign-in provider,
// without its secret; port.ErrNotFound when it has none.
func (c *Clients) Get(ctx context.Context, by orgadmin.Actor) (Settings, error) {
	p, err := c.provider(ctx, by)
	if err != nil {
		return Settings{}, err
	}
	cl, err := c.d.Store.SCIMClient(ctx, p.OrganizationID, p.ID)
	if err != nil {
		return Settings{}, err //nolint:wrapcheck // the store names the read
	}
	return c.settings(cl, ""), nil
}

// Create creates the sign-in provider's SCIM client and answers its
// secret, this once; a provider with a client is ErrExists.
func (c *Clients) Create(ctx context.Context, by orgadmin.Actor) (Settings, error) {
	p, err := c.provider(ctx, by)
	if err != nil {
		return Settings{}, err
	}
	cl, secret := c.newClient(p)
	if err := c.d.Store.CreateSCIMClient(ctx, cl,
		entry(by, ActionClientCreate, "CREATE", cl.ID, p.ID, cl.CreatedAt)); err != nil {
		return Settings{}, err //nolint:wrapcheck // the store names the write
	}
	return c.settings(cl, secret), nil
}

// Reset replaces the sign-in provider's SCIM client with a new client ID
// and secret, answered this once, and ends the old client's tokens.
func (c *Clients) Reset(ctx context.Context, by orgadmin.Actor) (Settings, error) {
	p, err := c.provider(ctx, by)
	if err != nil {
		return Settings{}, err
	}
	cl, secret := c.newClient(p)
	ids, err := c.d.Store.ReplaceSCIMClient(ctx, cl,
		entry(by, ActionClientReset, "UPDATE", cl.ID, p.ID, cl.CreatedAt))
	if err != nil {
		return Settings{}, err //nolint:wrapcheck // the store names the write
	}
	c.drop(ids)
	return c.settings(cl, secret), nil
}

// Delete deletes the sign-in provider's SCIM client and ends its tokens;
// the provider is no longer SCIM-managed.
func (c *Clients) Delete(ctx context.Context, by orgadmin.Actor) error {
	p, err := c.provider(ctx, by)
	if err != nil {
		return err
	}
	cl, err := c.d.Store.SCIMClient(ctx, p.OrganizationID, p.ID)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	ids, err := c.d.Store.DeleteSCIMClient(ctx, p.OrganizationID, p.ID,
		entry(by, ActionClientDelete, "DELETE", cl.ID, p.ID, c.d.Now()))
	if err != nil {
		return err //nolint:wrapcheck // the store names the write
	}
	c.drop(ids)
	return nil
}

func (c *Clients) drop(ids []kernel.ULID) {
	for _, id := range ids {
		c.d.Drop(id)
	}
}

// newClient is a new client of p and its secret.
func (c *Clients) newClient(p sso.Provider) (Client, string) {
	secret, hash := session.NewSecret()
	return Client{
		OrganizationID: p.OrganizationID, ID: kernel.NewULID(), ProviderID: p.ID,
		SecretHash: hash, CreatedAt: c.d.Now().UTC().Truncate(time.Second),
	}, secret
}

// Grant is the client-credentials grant of a SCIM client: the client
// id's secret, compared in constant time, earns a token of kind scim whose
// aud is the SCIM base URL and whose sub is Subject and the client's ID,
// living TokenTTL, and a session of actor kind scim and channel UNKNOWN
// in the client's organization. An unknown client or a wrong secret is
// ErrInvalidClient, as is an organization whose tier no longer includes
// Feature.
//
// ref: decision 0006 § "Token kinds"
func (c *Clients) Grant(ctx context.Context, id, secret, ip string) (string, time.Duration, error) {
	u, err := kernel.ParseULID(id)
	if err != nil {
		return "", 0, ErrInvalidClient
	}
	cl, err := c.d.Store.SCIMClientByID(ctx, u)
	switch {
	case errors.Is(err, port.ErrNotFound):
		return "", 0, ErrInvalidClient
	case err != nil:
		return "", 0, err //nolint:wrapcheck // the store names the read
	}
	if subtle.ConstantTimeCompare(session.HashSecret(secret), cl.SecretHash) != 1 {
		return "", 0, ErrInvalidClient
	}
	if c.d.Features != nil {
		if err := c.d.Features.AllowAccount(ctx, cl.OrganizationID, kernel.AccountID{}, Feature); err != nil {
			if _, refused := errors.AsType[*featuresapi.Refusal](err); refused {
				return "", 0, fmt.Errorf("%w: %w", ErrInvalidClient, err)
			}
			return "", 0, err //nolint:wrapcheck // the features domain names the read
		}
	}
	sid := kernel.NewULID()
	raw, claims, err := c.d.Tokens.Issue(ctx, token.Request{
		Kind: token.KindSCIM, Subject: Subject + cl.ID.String(), Session: sid,
		Audience: Audience(c.d.PublicURL), TTL: TokenTTL,
	})
	if err != nil {
		return "", 0, fmt.Errorf("issue a SCIM token: %w", err)
	}
	if err := c.d.Store.CreateSession(ctx, session.Session{
		ID: sid, OrganizationID: cl.OrganizationID, Channel: session.ChannelUnknown,
		ActorKind: kernel.PrincipalSCIM, ActorID: cl.ID, Login: cl.ID.String(), Name: "SCIM",
		IPAddress: ip, CreatedAt: c.d.Now(), ExpiresAt: claims.Expiry,
	}); err != nil {
		return "", 0, err //nolint:wrapcheck // the store names the write
	}
	return raw, TokenTTL, nil
}

// entry is the trail entry of by's change to the client id of provider.
func entry(by orgadmin.Actor, action, eventType string, id, provider kernel.ULID, at time.Time) kernel.OrganizationAuditEntry {
	p := by.Principal
	b, _ := json.Marshal(map[string]string{"identityProvider": provider.String()}) //nolint:errchkjson // a string map
	return kernel.OrganizationAuditEntry{
		OrganizationID:   p.OrganizationID,
		ActorKind:        p.Kind,
		ActorID:          p.ActorID.String(),
		Action:           action,
		EventType:        eventType,
		AffectedResource: kernel.AuditResource{Type: ResourceClient, ID: id.String()},
		Body:             b,
		RemoteIP:         by.RemoteIP,
		CreatedAt:        at,
	}
}
