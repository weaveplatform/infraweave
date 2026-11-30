package scim_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/orgadmin"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/scim"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/token"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

var errStore = errors.New("store unavailable")

// clientStore keeps one organization's providers and clients.
type clientStore struct {
	providers []sso.Provider
	clients   map[kernel.ULID]scim.Client
	sessions  []session.Session
	trail     []kernel.OrganizationAuditEntry
	fail      error
	failWrite error
	revoked   []kernel.ULID
}

func (s *clientStore) Providers(context.Context, kernel.OrganizationID) ([]sso.Provider, error) {
	return s.providers, s.fail
}

func (s *clientStore) SCIMClient(_ context.Context, _ kernel.OrganizationID, p kernel.ULID) (scim.Client, error) {
	for _, c := range s.clients {
		if c.ProviderID == p {
			return c, nil
		}
	}
	return scim.Client{}, port.ErrNotFound
}

func (s *clientStore) SCIMClientByID(_ context.Context, id kernel.ULID) (scim.Client, error) {
	if s.fail != nil {
		return scim.Client{}, s.fail
	}
	c, ok := s.clients[id]
	if !ok {
		return scim.Client{}, port.ErrNotFound
	}
	return c, nil
}

func (s *clientStore) CreateSCIMClient(_ context.Context, c scim.Client, e kernel.OrganizationAuditEntry) error {
	if s.failWrite != nil {
		return s.failWrite
	}
	for _, old := range s.clients {
		if old.ProviderID == c.ProviderID {
			return scim.ErrExists
		}
	}
	s.clients[c.ID] = c
	s.trail = append(s.trail, e)
	return nil
}

func (s *clientStore) ReplaceSCIMClient(ctx context.Context, next scim.Client, e kernel.OrganizationAuditEntry) ([]kernel.ULID, error) {
	if s.failWrite != nil {
		return nil, s.failWrite
	}
	old, err := s.SCIMClient(ctx, next.OrganizationID, next.ProviderID)
	if err != nil {
		return nil, err
	}
	delete(s.clients, old.ID)
	s.clients[next.ID] = next
	s.trail = append(s.trail, e)
	return s.revoked, nil
}

func (s *clientStore) DeleteSCIMClient(ctx context.Context, org kernel.OrganizationID, p kernel.ULID, e kernel.OrganizationAuditEntry) ([]kernel.ULID, error) {
	if s.failWrite != nil {
		return nil, s.failWrite
	}
	old, err := s.SCIMClient(ctx, org, p)
	if err != nil {
		return nil, err
	}
	delete(s.clients, old.ID)
	s.trail = append(s.trail, e)
	return s.revoked, nil
}

func (s *clientStore) CreateSession(_ context.Context, ss session.Session) error {
	if s.failWrite != nil {
		return s.failWrite
	}
	s.sessions = append(s.sessions, ss)
	return nil
}

type admins struct{ refuse bool }

func (a admins) Admit(context.Context, orgadmin.Actor) error {
	if a.refuse {
		return orgadmin.ErrForbidden
	}
	return nil
}

type issuer struct {
	got  token.Request
	fail error
}

func (i *issuer) Issue(_ context.Context, r token.Request) (string, token.Claims, error) {
	i.got = r
	return "jwt", token.Claims{Expiry: time.Now().Add(r.TTL)}, i.fail
}

// options refuses features in refuse, with err when it is set.
type options struct {
	refuse bool
	err    error
}

func (o options) AllowAccount(context.Context, kernel.OrganizationID, kernel.AccountID, string) error {
	if o.err != nil {
		return o.err
	}
	if o.refuse {
		return &featuresapi.Refusal{Feature: scim.Feature}
	}
	return nil
}

var org = kernel.NewOrganizationID()

func provider(kind sso.Kind, def, enabled bool) sso.Provider {
	p := sso.Provider{OrganizationID: org, ID: kernel.NewULID(), Kind: kind, Default: def}
	if enabled {
		p.EnabledAt = time.Now()
	}
	return p
}

func actor() orgadmin.Actor {
	return orgadmin.Actor{
		Principal: kernel.Principal{Kind: kernel.PrincipalBreakGlass, OrganizationID: org, ActorID: kernel.NewULID()},
		RemoteIP:  "192.0.2.1",
	}
}

func TestUnitSignInProvider(t *testing.T) {
	oidc, saml := provider(sso.OIDC, true, true), provider(sso.SAML, true, true)
	for name, c := range map[string]struct {
		ps   []sso.Provider
		want kernel.ULID
	}{
		"SAML first":       {[]sso.Provider{oidc, saml}, saml.ID},
		"OIDC alone":       {[]sso.Provider{oidc, provider(sso.SAML, true, false)}, oidc.ID},
		"default alone":    {[]sso.Provider{provider(sso.OIDC, false, true), oidc}, oidc.ID},
		"none enabled":     {[]sso.Provider{provider(sso.OIDC, true, false)}, kernel.ULID{}},
		"GitHub is no SSO": {[]sso.Provider{provider(sso.GitHubOAuth, true, true)}, kernel.ULID{}},
	} {
		p, err := scim.SignInProvider(c.ps)
		if c.want.IsZero() != errors.Is(err, scim.ErrNoProvider) || p.ID != c.want {
			t.Errorf("%s: %s, %v", name, p.ID, err)
		}
	}
	if got := scim.Audience("https://iw.example/"); got != "https://iw.example/scim/v2" {
		t.Errorf("Audience = %s", got)
	}
}

func clients(st *clientStore, a admins, f featuresapi.Options, iss *issuer, dropped *[]kernel.ULID) *scim.Clients {
	return scim.NewClients(scim.ClientDeps{
		Store: st, Admins: a, Tokens: iss, Features: f,
		Drop:      func(id kernel.ULID) { *dropped = append(*dropped, id) },
		PublicURL: "https://iw.example", Now: time.Now,
	})
}

// TestUnitClients checks the SSO tag's SCIM client: created once with its
// secret answered then alone, read without it, reset to a new client
// whose old sessions drop, and deleted, each by an organization admin.
func TestUnitClients(t *testing.T) {
	ctx := t.Context()
	p := provider(sso.SAML, true, true)
	revoked := kernel.NewULID()
	st := &clientStore{providers: []sso.Provider{p}, clients: map[kernel.ULID]scim.Client{}, revoked: []kernel.ULID{revoked}}
	var dropped []kernel.ULID
	c := clients(st, admins{}, nil, &issuer{}, &dropped)
	if _, err := c.Get(ctx, actor()); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("Get before Create = %v", err)
	}
	made, err := c.Create(ctx, actor())
	if err != nil || made.Secret == "" || made.ConnectorBaseURL != "https://iw.example/scim/v2" ||
		made.AccessTokenEndpoint != "https://iw.example/oauth/token" || made.Client.ProviderID != p.ID {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	if _, err := c.Create(ctx, actor()); !errors.Is(err, scim.ErrExists) {
		t.Errorf("a second Create = %v", err)
	}
	got, err := c.Get(ctx, actor())
	if err != nil || got.Secret != "" || got.Client.ID != made.Client.ID {
		t.Errorf("Get = %+v, %v", got, err)
	}
	reset, err := c.Reset(ctx, actor())
	if err != nil || reset.Secret == "" || reset.Secret == made.Secret || reset.Client.ID == made.Client.ID ||
		!slices.Equal(dropped, []kernel.ULID{revoked}) {
		t.Errorf("Reset = %+v, %v, dropped %v", reset, err, dropped)
	}
	if err := c.Delete(ctx, actor()); err != nil || len(dropped) != 2 {
		t.Errorf("Delete = %v, dropped %v", err, dropped)
	}
	if err := c.Delete(ctx, actor()); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("a second Delete = %v", err)
	}
	if _, err := c.Reset(ctx, actor()); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("Reset of no client = %v", err)
	}
	actions := make([]string, 0, len(st.trail))
	for _, e := range st.trail {
		actions = append(actions, e.Action)
		if e.AffectedResource.Type != scim.ResourceClient || e.RemoteIP != "192.0.2.1" ||
			!strings.Contains(string(e.Body), p.ID.String()) {
			t.Errorf("trail entry %+v", e)
		}
	}
	if !slices.Equal(actions, []string{scim.ActionClientCreate, scim.ActionClientReset, scim.ActionClientDelete}) {
		t.Errorf("trail = %v", actions)
	}

	refused := clients(st, admins{refuse: true}, nil, &issuer{}, &dropped)
	for name, call := range map[string]func() error{
		"Get":    func() error { _, err := refused.Get(ctx, actor()); return err },
		"Create": func() error { _, err := refused.Create(ctx, actor()); return err },
		"Reset":  func() error { _, err := refused.Reset(ctx, actor()); return err },
		"Delete": func() error { return refused.Delete(ctx, actor()) },
	} {
		if err := call(); !errors.Is(err, orgadmin.ErrForbidden) {
			t.Errorf("%s by a non-admin = %v", name, err)
		}
	}
	none := clients(&clientStore{clients: map[kernel.ULID]scim.Client{}}, admins{}, nil, &issuer{}, &dropped)
	if _, err := none.Create(ctx, actor()); !errors.Is(err, scim.ErrNoProvider) {
		t.Errorf("Create without a provider = %v", err)
	}
	failing := clients(&clientStore{fail: errStore}, admins{}, nil, &issuer{}, &dropped)
	if _, err := failing.Get(ctx, actor()); !errors.Is(err, errStore) {
		t.Errorf("Get on a failing store = %v", err)
	}
	st.failWrite = errStore
	for name, call := range map[string]func() error{
		"Create": func() error { _, err := c.Create(ctx, actor()); return err },
		"Reset":  func() error { _, err := c.Reset(ctx, actor()); return err },
	} {
		if err := call(); !errors.Is(err, errStore) {
			t.Errorf("%s on a failing store = %v", name, err)
		}
	}
	st.failWrite = nil
	if _, err := c.Create(ctx, actor()); err != nil {
		t.Fatal(err)
	}
	st.failWrite = errStore
	if err := c.Delete(ctx, actor()); !errors.Is(err, errStore) {
		t.Errorf("Delete on a failing store = %v", err)
	}
}

// TestUnitGrant checks the client credentials grant: the client's secret
// earns an hour's SCIM token for the SCIM base URL and a session of actor
// kind scim, and anything else is invalid_client.
func TestUnitGrant(t *testing.T) {
	ctx := t.Context()
	p := provider(sso.OIDC, true, true)
	st := &clientStore{providers: []sso.Provider{p}, clients: map[kernel.ULID]scim.Client{}}
	var dropped []kernel.ULID
	iss := &issuer{}
	made, err := clients(st, admins{}, nil, iss, &dropped).Create(ctx, actor())
	if err != nil {
		t.Fatal(err)
	}
	id := made.Client.ID.String()
	c := clients(st, admins{}, options{}, iss, &dropped)
	raw, ttl, err := c.Grant(ctx, id, made.Secret, "192.0.2.9")
	if err != nil || raw != "jwt" || ttl != time.Hour {
		t.Fatalf("Grant = %s %s, %v", raw, ttl, err)
	}
	if iss.got.Kind != token.KindSCIM || iss.got.Subject != "scim::"+id ||
		iss.got.Audience != "https://iw.example/scim/v2" || iss.got.TTL != time.Hour {
		t.Errorf("token request %+v", iss.got)
	}
	if ss := st.sessions[0]; ss.ActorKind != kernel.PrincipalSCIM || ss.ActorID != made.Client.ID ||
		ss.Channel != session.ChannelUnknown || ss.OrganizationID != org || ss.ID != iss.got.Session ||
		ss.IPAddress != "192.0.2.9" {
		t.Errorf("session %+v", ss)
	}
	for name, c := range map[string]struct {
		c          *scim.Clients
		id, secret string
		want       error
	}{
		"not an ID":   {c, "nope", made.Secret, scim.ErrInvalidClient},
		"no client":   {c, kernel.NewULID().String(), made.Secret, scim.ErrInvalidClient},
		"bad secret":  {c, id, "wrong", scim.ErrInvalidClient},
		"not in tier": {clients(st, admins{}, options{refuse: true}, iss, &dropped), id, made.Secret, scim.ErrInvalidClient},
		"features":    {clients(st, admins{}, options{err: errStore}, iss, &dropped), id, made.Secret, errStore},
		"store":       {clients(&clientStore{fail: errStore}, admins{}, nil, iss, &dropped), id, made.Secret, errStore},
		"issuer":      {clients(st, admins{}, nil, &issuer{fail: errStore}, &dropped), id, made.Secret, errStore},
	} {
		if _, _, err := c.c.Grant(ctx, c.id, c.secret, ""); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	st.failWrite = errStore
	if _, _, err := c.Grant(ctx, id, made.Secret, ""); !errors.Is(err, errStore) {
		t.Errorf("a failing session write = %v", err)
	}
}
