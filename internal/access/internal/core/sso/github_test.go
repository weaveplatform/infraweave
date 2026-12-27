package sso_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/oauth"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

func TestUnitGitHubEndpoints(t *testing.T) {
	for base, want := range map[string]sso.GitHubEndpoints{
		"https://github.com": {
			Authorize: "https://github.com/login/oauth/authorize",
			Token:     "https://github.com/login/oauth/access_token",
			API:       "https://api.github.com/",
		},
		"https://GitHub.com/": {
			Authorize: "https://GitHub.com/login/oauth/authorize",
			Token:     "https://GitHub.com/login/oauth/access_token",
			API:       "https://api.github.com/",
		},
		"https://ghe.example.com": {
			Authorize: "https://ghe.example.com/login/oauth/authorize",
			Token:     "https://ghe.example.com/login/oauth/access_token",
			API:       "https://ghe.example.com/api/v3/",
		},
	} {
		if got := sso.GitHubEndpointsOf(base); got != want {
			t.Errorf("GitHubEndpointsOf(%q) = %+v, want %+v", base, got, want)
		}
	}
}

func TestUnitGitHubIdentity(t *testing.T) {
	id, err := sso.GitHubIdentity(sso.GitHubUser{
		ID: 42, Login: "octo", Email: "octo@example.com", AvatarURL: "https://avatars.test/u/42",
		Teams: []string{"ops", "dev", "ops", ""}, Role: sso.GitHubMember,
	}, "acme-gh")
	if err != nil || id.Subject != "42" || id.Login != "octo" || id.Name != "octo" || id.Email != "octo@example.com" ||
		id.AvatarURL != "https://avatars.test/u/42" ||
		!slices.Equal(id.Groups, []string{"acme-gh/dev", "acme-gh/ops"}) || id.Admin {
		t.Errorf("a member: %+v, %v", id, err)
	}
	id, err = sso.GitHubIdentity(sso.GitHubUser{ID: 7, Login: "root", Name: "Root", Role: sso.GitHubAdmin}, "acme-gh")
	if err != nil || id.Name != "Root" || !id.Admin || id.Groups == nil || len(id.Groups) != 0 {
		t.Errorf("an admin: %+v, %v", id, err)
	}
	for name, c := range map[string]struct {
		u    sso.GitHubUser
		want error
	}{
		"no membership": {sso.GitHubUser{ID: 1, Login: "x"}, sso.ErrNotMember},
		"pending":       {sso.GitHubUser{ID: 1, Login: "x", Role: "pending"}, sso.ErrNotMember},
		"no ID":         {sso.GitHubUser{Login: "x", Role: sso.GitHubMember}, sso.ErrProvider},
		"no login":      {sso.GitHubUser{ID: 1, Role: sso.GitHubMember}, sso.ErrProvider},
	} {
		if _, err := sso.GitHubIdentity(c.u, "acme-gh"); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// gitHub is sso.GitHub answering user, recording the exchange and the
// check; owner is the user ID Check answers, user's when 0.
type gitHub struct {
	user        sso.GitHubUser
	exchangeErr error
	userErr     error
	checkErr    error
	owner       int64
	checked     sso.Client
	ep          sso.GitHubEndpoints
	client      sso.Client
	code, pkce  string
	token, org  string
}

func (g *gitHub) Exchange(_ context.Context, ep sso.GitHubEndpoints, c sso.Client, code, verifier string) (string, error) {
	g.ep, g.client, g.code, g.pkce = ep, c, code, verifier
	return "gho_token", g.exchangeErr
}

func (g *gitHub) User(_ context.Context, ep sso.GitHubEndpoints, org, token string) (sso.GitHubUser, error) {
	g.ep, g.org, g.token = ep, org, token
	return g.user, g.userErr
}

func (g *gitHub) Check(_ context.Context, ep sso.GitHubEndpoints, c sso.Client, token string) (int64, error) {
	g.ep, g.checked, g.token = ep, c, token
	if g.owner != 0 {
		return g.owner, g.checkErr
	}
	return g.user.ID, g.checkErr
}

// gitHubWorld is signInWorld with an enabled GitHub OAuth provider, the
// kind's default, and an older enabled one that is not.
type gitHubWorld struct {
	*signInWorld
	gh       *gitHub
	p, older sso.Provider
	// others are the providers of other kinds signInWorld holds.
	others int
}

func newGitHubWorld(t *testing.T) *gitHubWorld {
	t.Helper()
	w := &gitHubWorld{signInWorld: newSignInWorld(t)}
	w.gh = &gitHub{user: sso.GitHubUser{ID: 42, Login: "octo", Teams: []string{"ops"}, Role: sso.GitHubMember}}
	settings := sso.Settings{BaseURL: "https://ghe.example.com", ClientID: "gh-client", Organization: "acme-gh"}
	w.older = sso.Provider{
		OrganizationID: w.st.org.ID, ID: kernel.NewULID(), Kind: sso.GitHubOAuth, Name: "Older",
		Settings: settings, EnabledAt: t0,
	}
	w.p = sso.Provider{
		OrganizationID: w.st.org.ID, ID: kernel.NewULID(), Kind: sso.GitHubOAuth, Name: "GitHub",
		Settings: settings, EnabledAt: t0, Default: true,
	}
	w.others = len(w.st.ps)
	w.st.ps = append(w.st.ps, w.older, w.p)
	w.svc = sso.NewSignIn(sso.SignInDeps{
		Store: w.st, Party: w.party, GitHub: w.gh, Admins: admins{admin: w.admin}, Features: &w.feat,
		PublicURL: "https://iw.test/", Idle: time.Hour, MaxAge: 10 * time.Hour, Now: func() time.Time { return t0 },
	})
	return w
}

// TestUnitGitHubSignInThroughPages starts a sign-in through the pages and
// finishes it at the GitHub callback: the authorization request carries
// PKCE, the state and the GitHub scopes, and the session the identity.
func TestUnitGitHubSignInThroughPages(t *testing.T) {
	ctx := context.Background()
	w := newGitHubWorld(t)
	_, ps, err := w.svc.Organization(ctx, "acme")
	if err != nil || !slices.ContainsFunc(ps, func(p sso.Provider) bool { return p.ID == w.p.ID }) ||
		!slices.ContainsFunc(ps, func(p sso.Provider) bool { return p.ID == w.older.ID }) {
		t.Fatalf("the pages list %d providers: %v", len(ps), err)
	}
	st, err := w.svc.Start(ctx, sso.Start{Organization: "acme", Provider: w.p.ID.String(), ReturnTo: "/stacks"})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(st.Location)
	q := u.Query()
	r := w.st.reqs[0]
	if u.Host != "ghe.example.com" || u.Path != "/login/oauth/authorize" || q.Get("client_id") != "gh-client" ||
		q.Get("redirect_uri") != "https://iw.test/auth/github/callback" || q.Get("scope") != "read:org user:email" ||
		q.Get("code_challenge_method") != "S256" || !oauth.VerifyPKCE(q.Get("code_challenge"), r.Verifier) ||
		!slices.Equal(r.StateHash, digest(q.Get("state"))) || !slices.Equal(r.BrowserHash, digest(st.Cookie)) ||
		q.Has("nonce") || r.ReturnTo != "/stacks" {
		t.Errorf("start %s stored %+v", st.Location, r)
	}
	in, err := w.svc.GitHubCallback(ctx, sso.Callback{State: q.Get("state"), Code: "c1", Cookie: st.Cookie, IP: "192.0.2.1"})
	if err != nil {
		t.Fatal(err)
	}
	ss := in.Session
	if w.gh.code != "c1" || w.gh.pkce != r.Verifier || w.gh.client.Secret != "client-secret" ||
		w.gh.client.RedirectURI != "https://iw.test/auth/github/callback" || w.gh.token != "gho_token" ||
		w.gh.org != "acme-gh" || w.gh.ep.API != "https://ghe.example.com/api/v3/" {
		t.Errorf("GitHub was asked %+v", w.gh)
	}
	if in.ReturnTo != "/stacks" || ss.Login != "octo" || *ss.IDPSubject != "42" || ss.IDPAdmin ||
		!slices.Equal(ss.OriginalTeams, []string{"acme-gh/ops"}) || ss.IdentityProviderID != w.p.ID ||
		w.st.recs[0].IDToken != "" {
		t.Errorf("signed in %+v", in)
	}
	if _, err := w.svc.GitHubCallback(ctx, sso.Callback{State: q.Get("state"), Code: "c1", Cookie: st.Cookie}); !errors.Is(err, sso.ErrRequest) {
		t.Errorf("a replayed callback: %v", err)
	}

	// An admin of the GitHub organization signs in holding the role.
	w.gh.user.Role = sso.GitHubAdmin
	st, _ = w.svc.Start(ctx, sso.Start{Organization: "acme", Provider: w.p.ID.String()})
	u, _ = url.Parse(st.Location)
	if in, err := w.svc.GitHubCallback(ctx, sso.Callback{State: u.Query().Get("state"), Cookie: st.Cookie}); err != nil || !in.Session.IDPAdmin {
		t.Errorf("an admin: %+v, %v", in.Session, err)
	}
	// An enabling sign-in through a disabled provider records its login.
	w.st.ps[len(w.st.ps)-1].EnabledAt = time.Time{}
	st, err = w.svc.Start(ctx, sso.Start{
		Organization: "acme", Provider: w.p.ID.String(), Purpose: "enable", By: w.principal(kernel.PrincipalUser, w.admin),
	})
	if err != nil {
		t.Fatal(err)
	}
	u, _ = url.Parse(st.Location)
	if _, err := w.svc.GitHubCallback(ctx, sso.Callback{State: u.Query().Get("state"), Cookie: st.Cookie}); err != nil ||
		w.st.recs[len(w.st.recs)-1].Enable == nil {
		t.Errorf("an enable: %v", err)
	}
	for _, purpose := range []string{"reauthenticate", "link"} {
		_, err := w.svc.Start(ctx, sso.Start{
			Organization: "acme", Provider: w.older.ID.String(), Purpose: purpose, Link: kernel.NewULID(),
			By: w.principal(kernel.PrincipalUser, w.admin),
		})
		if !errors.Is(err, sso.ErrNotOffered) {
			t.Errorf("a %s through GitHub: %v", purpose, err)
		}
	}
}

func TestUnitGitHubCallbackRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*gitHubWorld, *sso.Callback)
		want   error
	}{
		"no state":         {change: func(_ *gitHubWorld, in *sso.Callback) { in.State = "" }, want: sso.ErrRequest},
		"another browser":  {change: func(_ *gitHubWorld, in *sso.Callback) { in.Cookie = "other" }, want: sso.ErrRequest},
		"store down":       {change: func(w *gitHubWorld, _ *sso.Callback) { w.st.fail = "ConsumeSignInRequest" }, want: errDown},
		"provider down":    {change: func(w *gitHubWorld, _ *sso.Callback) { w.st.fail = "Provider" }, want: errDown},
		"provider deleted": {change: func(w *gitHubWorld, _ *sso.Callback) { w.st.ps = w.st.ps[:len(w.st.ps)-1] }, want: sso.ErrNotOffered},
		"GitHub's error":   {change: func(_ *gitHubWorld, in *sso.Callback) { in.Error = "access_denied" }, want: sso.ErrProvider},
		"secret down":      {change: func(w *gitHubWorld, _ *sso.Callback) { w.st.fail = "ProviderSecret" }, want: errDown},
		"code refused": {change: func(w *gitHubWorld, _ *sso.Callback) {
			w.gh.exchangeErr = fmt.Errorf("%w: bad_verification_code", sso.ErrToken)
		}, want: sso.ErrToken},
		"GitHub down": {change: func(w *gitHubWorld, _ *sso.Callback) {
			w.gh.userErr = fmt.Errorf("%w: 502", sso.ErrProvider)
		}, want: sso.ErrProvider},
		"not a member": {change: func(w *gitHubWorld, _ *sso.Callback) { w.gh.user.Role = "" }, want: sso.ErrNotMember},
		"disabled since": {change: func(w *gitHubWorld, _ *sso.Callback) {
			w.st.ps[len(w.st.ps)-1].EnabledAt = time.Time{}
		}, want: sso.ErrNotOffered},
	} {
		t.Run(name, func(t *testing.T) {
			w := newGitHubWorld(t)
			st, err := w.svc.Start(context.Background(), sso.Start{Organization: "acme", Provider: w.p.ID.String()})
			if err != nil {
				t.Fatal(err)
			}
			u, _ := url.Parse(st.Location)
			in := sso.Callback{State: u.Query().Get("state"), Code: "c", Cookie: st.Cookie}
			c.change(w, &in)
			if _, err := w.svc.GitHubCallback(context.Background(), in); !errors.Is(err, c.want) {
				t.Errorf("GitHubCallback = %v, want %v", err, c.want)
			}
			if len(w.st.recs) != 0 {
				t.Errorf("a refused callback signed in %+v", w.st.recs)
			}
		})
	}
	// An OIDC request at the GitHub callback, and a GitHub one at the
	// OIDC callback, is no request of that callback.
	ctx := context.Background()
	w := newGitHubWorld(t)
	q, cookie := w.started(t, sso.Start{})
	if _, err := w.svc.GitHubCallback(ctx, sso.Callback{State: q.Get("state"), Cookie: cookie}); !errors.Is(err, sso.ErrRequest) {
		t.Errorf("an OIDC request at the GitHub callback: %v", err)
	}
	st, _ := w.svc.Start(ctx, sso.Start{Organization: "acme", Provider: w.p.ID.String()})
	u, _ := url.Parse(st.Location)
	if _, err := w.svc.Callback(ctx, sso.Callback{State: u.Query().Get("state"), Cookie: st.Cookie}); !errors.Is(err, sso.ErrRequest) {
		t.Errorf("a GitHub request at the OIDC callback: %v", err)
	}
}

// TestUnitGitHubRedirectAndToken checks the operations' sign-in: the
// redirect binds the request to the temporary token, and the token's
// sign-in consumes it once with the state, for the organization alone.
func TestUnitGitHubRedirectAndToken(t *testing.T) {
	ctx := context.Background()
	w := newGitHubWorld(t)
	w.st.sole = true
	rd, err := w.svc.GitHubRedirect(ctx, "")
	if err != nil || !rd.Enabled || rd.TemporaryToken == "" || !rd.Expires.Equal(t0.Add(sso.RequestTTL)) {
		t.Fatalf("GitHubRedirect = %+v, %v", rd, err)
	}
	u, _ := url.Parse(rd.ProviderURL)
	state := u.Query().Get("state")
	if r := w.st.reqs[0]; r.ProviderID != w.p.ID || !slices.Equal(r.BrowserHash, digest(rd.TemporaryToken)) || r.ReturnTo != "/" {
		t.Errorf("the default provider's request: %+v", r)
	}
	for name, in := range map[string]sso.GitHubToken{
		"no state":                {Code: "c", TemporaryToken: rd.TemporaryToken},
		"no temporary token":      {Code: "c", State: state},
		"a wrong temporary token": {Code: "c", State: state, TemporaryToken: "other"},
	} {
		if _, err := w.svc.GitHubTokenSignIn(ctx, in); !errors.Is(err, sso.ErrRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	in, err := w.svc.GitHubTokenSignIn(ctx, sso.GitHubToken{
		Organization: "acme", Code: "c", State: state, TemporaryToken: rd.TemporaryToken, IP: "192.0.2.3",
	})
	if err != nil || in.Session.Login != "octo" || in.Session.IPAddress != "192.0.2.3" {
		t.Fatalf("GitHubTokenSignIn = %+v, %v", in, err)
	}
	if _, err := w.svc.GitHubTokenSignIn(ctx, sso.GitHubToken{Code: "c", State: state, TemporaryToken: rd.TemporaryToken}); !errors.Is(err, sso.ErrRequest) {
		t.Errorf("a replay: %v", err)
	}
	// No browser holds a token's sign-in for an assertion.
	w.st.org.MFAEnforced = true
	rd, err = w.svc.GitHubRedirect(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	u, _ = url.Parse(rd.ProviderURL)
	if _, err := w.svc.GitHubTokenSignIn(ctx, sso.GitHubToken{
		Organization: "acme", Code: "c", State: u.Query().Get("state"), TemporaryToken: rd.TemporaryToken,
	}); !errors.Is(err, sso.ErrMFARequired) {
		t.Errorf("a token's sign-in under MFA enforcement: %v", err)
	}
	w.st.org.MFAEnforced = false
	// A browser's enabling request is no sign-in a client finishes.
	st, err := w.svc.Start(ctx, sso.Start{
		Organization: "acme", Provider: w.p.ID.String(), Purpose: "enable", By: w.principal(kernel.PrincipalUser, w.admin),
	})
	if err != nil {
		t.Fatal(err)
	}
	u, _ = url.Parse(st.Location)
	if _, err := w.svc.GitHubTokenSignIn(ctx, sso.GitHubToken{State: u.Query().Get("state"), TemporaryToken: st.Cookie}); !errors.Is(err, sso.ErrRequest) {
		t.Errorf("an enable through the token: %v", err)
	}

	w.st.sole = false
	if _, err := w.svc.GitHubRedirect(ctx, ""); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("no organization named among several: %v", err)
	}
	if _, err := w.svc.GitHubTokenSignIn(ctx, sso.GitHubToken{Organization: "other"}); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("an unknown organization: %v", err)
	}
	w.st.fail = "SoleOrganization"
	if _, err := w.svc.GitHubRedirect(ctx, ""); !errors.Is(err, errDown) {
		t.Errorf("the store down: %v", err)
	}
	w.st.fail = "Providers"
	if _, err := w.svc.GitHubRedirect(ctx, "acme"); !errors.Is(err, errDown) {
		t.Errorf("the providers down: %v", err)
	}
	w.st.fail = "CreateSignInRequest"
	if _, err := w.svc.GitHubRedirect(ctx, "acme"); !errors.Is(err, errDown) {
		t.Errorf("the requests down: %v", err)
	}
	w.st.fail = ""
	w.feat.refused = []string{"organization"}
	if _, err := w.svc.GitHubRedirect(ctx, "acme"); !isRefusal(err) {
		t.Errorf("a tier without the feature: %v", err)
	}
	if _, err := w.svc.GitHubTokenSignIn(ctx, sso.GitHubToken{Organization: "acme"}); !isRefusal(err) {
		t.Errorf("a tier without the feature at the token: %v", err)
	}
	w.feat.refused = nil
	w.st.ps = w.st.ps[:w.others]
	if rd, err := w.svc.GitHubRedirect(ctx, "acme"); err != nil || rd.Enabled || rd.ProviderURL != "" {
		t.Errorf("no GitHub OAuth provider: %+v, %v", rd, err)
	}
}

func isRefusal(err error) bool {
	_, ok := errors.AsType[*featuresapi.Refusal](err)
	return ok
}

func TestUnitGitHubUserSignIn(t *testing.T) {
	ctx := context.Background()
	w := newGitHubWorld(t)
	in, err := w.svc.GitHubUserSignIn(ctx, "acme", "gho_held", "192.0.2.4")
	if err != nil || in.Session.Login != "octo" || w.gh.token != "gho_held" || in.ReturnTo != "" {
		t.Fatalf("GitHubUserSignIn = %+v, %v", in, err)
	}
	if w.gh.checked.ID != "gh-client" || w.gh.checked.Secret == "" {
		t.Errorf("the check authenticates as %+v", w.gh.checked)
	}
	signed := len(w.st.recs)
	w.gh.checkErr = fmt.Errorf("%w: another App's token", sso.ErrToken)
	if _, err := w.svc.GitHubUserSignIn(ctx, "acme", "gho_elsewhere", ""); !errors.Is(err, sso.ErrToken) {
		t.Errorf("a token of another App: %v", err)
	}
	w.gh.checkErr = fmt.Errorf("%w: 502", sso.ErrProvider)
	if _, err := w.svc.GitHubUserSignIn(ctx, "acme", "gho_held", ""); !errors.Is(err, sso.ErrProvider) {
		t.Errorf("the check failing: %v", err)
	}
	w.gh.checkErr, w.gh.owner = nil, 7
	if _, err := w.svc.GitHubUserSignIn(ctx, "acme", "gho_held", ""); !errors.Is(err, sso.ErrProvider) {
		t.Errorf("a check naming another user: %v", err)
	}
	w.gh.owner = 0
	w.st.fail = "ProviderSecret"
	if _, err := w.svc.GitHubUserSignIn(ctx, "acme", "gho_held", ""); !errors.Is(err, errDown) {
		t.Errorf("the secret unread: %v", err)
	}
	w.st.fail = ""
	if len(w.st.recs) != signed {
		t.Errorf("a refused token signed %d in", len(w.st.recs)-signed)
	}
	if _, err := w.svc.GitHubUserSignIn(ctx, "acme", "", ""); !errors.Is(err, sso.ErrToken) {
		t.Errorf("no token: %v", err)
	}
	w.gh.userErr = fmt.Errorf("%w: 401", sso.ErrToken)
	if _, err := w.svc.GitHubUserSignIn(ctx, "acme", "bad", ""); !errors.Is(err, sso.ErrToken) {
		t.Errorf("a refused token: %v", err)
	}
	if _, err := w.svc.GitHubUserSignIn(ctx, "nope", "t", ""); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("an unknown organization: %v", err)
	}
	w.st.ps = w.st.ps[:w.others]
	if _, err := w.svc.GitHubUserSignIn(ctx, "acme", "t", ""); !errors.Is(err, sso.ErrNotOffered) {
		t.Errorf("no GitHub OAuth provider: %v", err)
	}
	// No features checks none.
	w = newGitHubWorld(t)
	w.svc = sso.NewSignIn(sso.SignInDeps{
		Store: w.st, Party: w.party, GitHub: w.gh, Admins: admins{}, PublicURL: "https://iw.test",
		Idle: time.Hour, MaxAge: time.Hour, Now: func() time.Time { return t0 },
	})
	if _, err := w.svc.GitHubUserSignIn(ctx, "acme", "t", ""); err != nil {
		t.Errorf("no features: %v", err)
	}
}
