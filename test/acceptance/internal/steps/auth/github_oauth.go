package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/vcs/adapters/github/githubfake"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// gitHubSignInSteps sign the scenario's browser and clients in to the
// accountAdmin organization through its GitHub OAuth provider, whose GitHub is
// githubfake: at github.com, which the servers reach through a proxy
// that tunnels github.com and api.github.com to the fake, or at a GitHub
// Enterprise Server's base URL, the fake's own. The servers trust either
// through auth.oidc_api_keys.ca_file, which the sign-in's client reads.
type gitHubSignInSteps struct {
	w *harness.World

	fake  *githubfake.Fake
	srv   *githubfake.Server
	proxy *harness.GitHubProxy
	// web is the fake's handler the browser's authorization request
	// reaches, in the layout the provider's base URL names.
	web http.Handler
	id  string
	// start is the last start's answer; callback the URL GitHub sent
	// the browser back to.
	start    harness.Response
	callback *url.URL
}

// gitHubOrganization is the GitHub organization the provider admits the
// members of, and gitHubClientID the client ID of the provider's OAuth
// App.
const (
	gitHubOrganization = "acme-gh"
	gitHubClientID     = "infraweave-github"
)

func (g *gitHubSignInSteps) register(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^two infraweave servers, A and B, on one database, signing in through GitHub at (github\.com|GitHub Enterprise Server)$`,
		g.servers)
	sc.Step(`^the GitHub user "([\w-]+)" is (an admin|a member|a pending member|no member) of the GitHub organization(?: in the teams "([^"]*)")?$`,
		g.user)
	harness.ProcessOnly(sc, `^the accountAdmin organization's GitHub provider is disabled$`, g.disable)
	harness.ProcessOnly(sc, `^the browser starts signing in through GitHub at ([AB])$`, g.startAt)
	harness.ProcessOnly(sc, `^GitHub signs "([\w-]+)" in and sends the browser back to ([AB])$`, g.backTo)
	sc.Step(`^the browser brings the GitHub callback to ([AB]) again$`, g.again)
	harness.ProcessOnly(sc, `^(the browser|a client) asks for GitHub's sign-in through ([AB])$`, g.redirect)
	harness.ProcessOnly(sc, `^GitHub's sign-in is (offered|not offered)$`, g.offered)
	harness.ProcessOnly(sc, `^GitHub signs "([\w-]+)" in at the provider URL$`, g.authorize)
	sc.Step(`^the GitHub user "([\w-]+)" holds a token(?: (another OAuth App|no OAuth App) issued)? kept as "(\w+)"$`, g.token)
	sc.Step(`^GitHub answers its next "([^"]+)" with (a server error|a body that is not JSON)$`, g.fail)
	harness.ProcessOnly(sc, `^the browser's session is "([\w-]+)"'s through GitHub with the teams "([^"]*)"(, as an organization admin)?$`,
		g.sessionIs)
	harness.ProcessOnly(sc, `^the session the last answer names is "([\w-]+)"'s through GitHub$`, g.answeredSession)
	harness.ProcessOnly(sc, `^no session was signed in through GitHub$`, g.noSession)
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if g.proxy != nil {
			g.proxy.Close()
		}
		if g.srv != nil {
			g.srv.Close()
		}
		return ctx, nil
	})
}

// servers starts the fake GitHub, and the proxy for github.com's layout,
// and the scenario's two servers trusting it, with the operator key, then
// seeds the tenants and the accountAdmin organization's enabled default GitHub
// OAuth provider for gitHubOrganization, its secret sealed as the API
// seals it and its enabling admin root, whom GitHub has no user of. The scenario's IDs gain {org}, the accountAdmin organization's slug.
func (g *gitHubSignInSteps) servers(ctx context.Context, layout string) error {
	w := g.w
	g.fake = githubfake.New()
	g.srv = g.fake.Start()
	ca, base := g.srv.CA, g.srv.URL
	g.web = g.fake.Handler()
	if layout == "github.com" {
		var err error
		if g.proxy, err = harness.NewGitHubProxy(g.fake.PublicHandler()); err != nil {
			return err //nolint:wrapcheck // names itself
		}
		ca, base, g.web = g.proxy.CA, "https://github.com", g.fake.PublicHandler()
		w.Setenv("HTTPS_PROXY", g.proxy.URL)
		w.Setenv("HTTP_PROXY", g.proxy.URL)
		w.Setenv("NO_PROXY", "127.0.0.1,localhost,::1")
	}
	file := filepath.Join(w.Dir, "github-ca.pem")
	if err := os.WriteFile(file, ca, 0o600); err != nil {
		return fmt.Errorf("github ca: %w", err)
	}
	auth := harness.OperatorAuth()
	auth["oidc_api_keys"] = map[string]any{"ca_file": file}
	w.Settings["auth"] = auth
	// Each sign-in spends three expensive requests; a scenario's sign-ins
	// outspend the default budget.
	rateLimit := map[string]any{"expensive": map[string]any{"rate": 1e-6, "burst": 200}}
	for range 2 {
		if err := w.Start(ctx, rateLimit); err != nil {
			return err //nolint:wrapcheck // names itself
		}
	}
	db, err := w.Querier(ctx)
	if err != nil {
		return err
	}
	for _, t := range []harness.Tenant{harness.AccountAdmin, harness.OtherAccount} {
		if err := t.Seed(ctx, db); err != nil {
			return err //nolint:wrapcheck // names the query
		}
	}
	return g.provider(ctx, base)
}

func (g *gitHubSignInSteps) provider(ctx context.Context, base string) error {
	g.id = kernel.NewULID().String()
	g.fake.AddOAuthApp(gitHubClientID, "secret-github")
	keys, pool, err := g.w.Keyring(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	sealed, err := keys.SealColumn(ctx, crypt.Column{
		Table: "identity_providers", Name: "secret_sealed", Key: []string{"id"},
	}, []string{harness.UUIDOf(g.id)}, []byte("secret-github"))
	if err != nil {
		return fmt.Errorf("seal: %w", err)
	}
	settings, err := json.Marshal(map[string]any{
		"baseUrl": base, "clientId": gitHubClientID, "organization": gitHubOrganization,
	})
	if err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	if _, err := g.w.Query(ctx, fmt.Sprintf(`INSERT INTO identity_providers (organization_id, id,
			kind, name, settings, secret_sealed, is_default, enabled_at, admin_login)
		VALUES ('%s', '%s', 'GITHUB_OAUTH', 'GitHub', %s, '\x%s', true, now(), 'root')`,
		harness.UUIDOf(harness.AccountAdmin.Org), harness.UUIDOf(g.id),
		harness.Literal(string(settings)), hex.EncodeToString(sealed))); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	g.w.IDs["org"] = harness.AccountAdmin.OrgSlug
	g.w.IDs["github"] = g.id
	return nil
}

// user registers login at GitHub, its primary e-mail verified, with its
// membership of gitHubOrganization and the teams there.
func (g *gitHubSignInSteps) user(login, membership, teams string) error {
	if g.fake == nil {
		return fmt.Errorf("%w: no GitHub in this scenario", harness.ErrStep)
	}
	g.fake.AddUser(login, "", login+"@example.com", true)
	switch membership {
	case "an admin":
		g.fake.SetMembership(gitHubOrganization, login, "admin", "active")
	case "a member":
		g.fake.SetMembership(gitHubOrganization, login, "member", "active")
	case "a pending member":
		g.fake.SetMembership(gitHubOrganization, login, "member", "pending")
	}
	if teams != "" {
		for slug := range strings.SplitSeq(teams, ",") {
			g.fake.AddTeam(gitHubOrganization, strings.TrimSpace(slug), login)
		}
	}
	return nil
}

func (g *gitHubSignInSteps) disable(ctx context.Context) error {
	_, err := g.w.Query(ctx, fmt.Sprintf(`UPDATE identity_providers SET enabled_at = NULL, admin_login = NULL
		WHERE id = '%s'`,
		harness.UUIDOf(g.id)))
	return err //nolint:wrapcheck // names the query
}

// browse sends GET path through replica in the browser's jar and records
// the answer.
func (g *gitHubSignInSteps) browse(ctx context.Context, replica, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.w.Base(replica)+path, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	resp, err := g.w.Jar.Do(req)
	if err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	g.w.Sent = append(g.w.Sent, harness.Response{Status: resp.StatusCode, Header: resp.Header, Body: body})
	return nil
}

func (g *gitHubSignInSteps) startAt(ctx context.Context, replica string) error {
	if err := g.browse(ctx, replica, "/auth/login/"+harness.AccountAdmin.OrgSlug+"/"+g.id); err != nil {
		return err
	}
	g.start = g.w.Last()
	return nil
}

// signIn plays the browser at GitHub's authorization page at loc, signed
// in to GitHub as login, and answers where GitHub sends it back.
func (g *gitHubSignInSteps) signIn(ctx context.Context, login, loc string) (*url.URL, error) {
	u, err := url.Parse(loc)
	if err != nil || u.Path != "/login/oauth/authorize" {
		return nil, fmt.Errorf("%w: the browser was sent to %q", harness.ErrStep, loc)
	}
	g.fake.SignInNext(login)
	rec := httptest.NewRecorder()
	g.web.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, u.RequestURI(), nil))
	back, err := url.Parse(rec.Header().Get("Location"))
	if rec.Code != http.StatusFound || err != nil ||
		!strings.HasPrefix(back.String(), harness.PublicURL+"/auth/github/callback?") {
		return nil, fmt.Errorf("%w: GitHub answered %d to %q: %s", harness.ErrStep, rec.Code,
			rec.Header().Get("Location"), rec.Body)
	}
	return back, nil
}

func (g *gitHubSignInSteps) backTo(ctx context.Context, login, replica string) error {
	if g.start.Status != http.StatusFound {
		return fmt.Errorf("%w: the start answered %d: %s", harness.ErrStep, g.start.Status, g.start.Body)
	}
	back, err := g.signIn(ctx, login, g.start.Header.Get("Location"))
	if err != nil {
		return err
	}
	g.callback = back
	return g.browse(ctx, replica, back.RequestURI())
}

func (g *gitHubSignInSteps) again(ctx context.Context, replica string) error {
	if g.callback == nil {
		return fmt.Errorf("%w: no callback yet", harness.ErrStep)
	}
	return g.browse(ctx, replica, g.callback.RequestURI())
}

// redirect sends oauthRedirect for the accountAdmin organization, through the
// browser or from a client holding no cookie, and keeps the answer's
// temporary token as {temporaryToken} and its state as {state}.
func (g *gitHubSignInSteps) redirect(ctx context.Context, who, replica string) error {
	path := "/api/v1/auth/github/redirect?organization=" + harness.AccountAdmin.OrgSlug
	var (
		r   harness.Response
		err error
	)
	if who == "the browser" {
		r, err = g.w.BrowserDo(ctx, replica, http.MethodPost, path, harness.PublicURL, nil)
	} else {
		r, err = g.w.Do(ctx, replica, "", http.MethodPost, path, nil)
	}
	if err != nil && r.Status == 0 {
		return err //nolint:wrapcheck // names itself
	}
	var out struct {
		Enabled        bool   `json:"enabled"`
		ProviderURL    string `json:"providerUrl"`
		TemporaryToken string `json:"temporaryToken"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &out) != nil {
		return nil
	}
	if u, err := url.Parse(out.ProviderURL); err == nil && out.Enabled {
		g.w.IDs["state"] = u.Query().Get("state")
		g.w.IDs["providerUrl"] = out.ProviderURL
	}
	g.w.IDs["temporaryToken"] = out.TemporaryToken
	return nil
}

// offered checks the last oauthRedirect's answer: an authorization URL at
// the provider's GitHub with a temporary token, or enabled false and no
// more.
func (g *gitHubSignInSteps) offered(state string) error {
	r := g.w.Last()
	var out map[string]any
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &out) != nil {
		return fmt.Errorf("%w: answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	if state == "not offered" {
		if out["enabled"] != false || out["providerUrl"] != "" || out["temporaryToken"] != "" {
			return fmt.Errorf("%w: answered %s", harness.ErrStep, r.Body)
		}
		return nil
	}
	u, err := url.Parse(fmt.Sprint(out["providerUrl"]))
	q := u.Query()
	if out["enabled"] != true || err != nil || u.Path != "/login/oauth/authorize" ||
		q.Get("client_id") != gitHubClientID || q.Get("scope") != "read:org user:email" ||
		q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || out["temporaryToken"] == "" {
		return fmt.Errorf("%w: answered %s", harness.ErrStep, r.Body)
	}
	return nil
}

// authorize signs login in at the last oauthRedirect's provider URL and
// keeps the code GitHub sends back as {code}.
func (g *gitHubSignInSteps) authorize(ctx context.Context, login string) error {
	back, err := g.signIn(ctx, login, g.w.IDs["providerUrl"])
	if err != nil {
		return err
	}
	g.w.IDs["code"] = back.Query().Get("code")
	return nil
}

// token mints a token acting as login and keeps it as {key}: one the
// provider's OAuth App issued, unless issuer names another App or none,
// as a personal access token is.
func (g *gitHubSignInSteps) token(login, issuer, key string) error {
	if g.fake == nil {
		return fmt.Errorf("%w: no GitHub in this scenario", harness.ErrStep)
	}
	client := gitHubClientID
	switch issuer {
	case "another OAuth App":
		client = "another-oauth-app"
	case "no OAuth App":
		client = ""
	}
	g.w.IDs[key] = g.fake.UserToken(login, client)
	return nil
}

func (g *gitHubSignInSteps) fail(path, fault string) error {
	f := githubfake.ServerError
	if fault == "a body that is not JSON" {
		f = githubfake.Malformed
	}
	g.fake.FailNext(path, f)
	return nil
}

// sessionIs checks the session the browser's cookie names: the login,
// signed in through the provider with the GitHub ID as its subject and
// its original teams, a live browser session of actor kind user in no
// account, holding organization-admin when admin names it.
func (g *gitHubSignInSteps) sessionIs(ctx context.Context, login, teams, admin string) error {
	value, ok := g.w.Jar.Session()
	if !ok {
		return fmt.Errorf("%w: the browser holds no session", harness.ErrStep)
	}
	h := sha256.Sum256([]byte(value))
	var got, provider, original, subject string
	var idpAdmin bool
	if err := g.w.Row(ctx, `SELECT login, identity_provider_id::text, array_to_string(original_teams, ','),
			idp_subject, idp_admin
		FROM sessions WHERE secret_hash = $1 AND channel = 'WEB' AND actor_kind = 'user'
		AND account_id IS NULL AND original_teams_known AND original_member AND revoked_at IS NULL`,
		[]any{h[:]}, &got, &provider, &original, &subject, &idpAdmin); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if got != login || provider != harness.UUIDOf(g.id) || original != teams || subject == "" ||
		strings.Trim(subject, "0123456789") != "" || idpAdmin != (admin != "") {
		return fmt.Errorf("%w: the session is %s's (subject %s, admin %t) through %s with teams %q",
			harness.ErrStep, got, subject, idpAdmin, provider, original)
	}
	return nil
}

// answeredSession checks that oauthToken's answer is the ID of login's
// live session through the provider.
func (g *gitHubSignInSteps) answeredSession(ctx context.Context, login string) error {
	r := g.w.Last()
	var id string
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &id) != nil {
		return fmt.Errorf("%w: answered %d %s", harness.ErrStep, r.Status, r.Body)
	}
	n, err := g.w.Number(ctx, fmt.Sprintf(`SELECT count(*) FROM sessions WHERE id = '%s'
		AND login = %s AND identity_provider_id = '%s' AND revoked_at IS NULL`,
		harness.UUIDOf(id), harness.Literal(login), harness.UUIDOf(g.id)))
	if err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if n != 1 {
		return fmt.Errorf("%w: no live session %s of %s", harness.ErrStep, id, login)
	}
	return nil
}

func (g *gitHubSignInSteps) noSession(ctx context.Context) error {
	n, err := g.w.Number(ctx, fmt.Sprintf(`SELECT count(*) FROM sessions WHERE identity_provider_id = '%s'`,
		harness.UUIDOf(g.id)))
	if err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if n != 0 {
		return fmt.Errorf("%w: %d sessions were signed in through GitHub", harness.ErrStep, n)
	}
	return nil
}
