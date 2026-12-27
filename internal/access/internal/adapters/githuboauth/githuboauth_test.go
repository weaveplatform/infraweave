package githuboauth_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/access/internal/adapters/githuboauth"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
)

// server is a GitHub server's OAuth token route and user reads, on chi,
// laid out as GitHub Enterprise Server's; fail answers the path it names
// with a status, or with a body that is not JSON for 0.
type server struct {
	fail   map[string]int
	member int
	teams  int
}

func (s *server) handler(t *testing.T) http.Handler {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if code, ok := s.fail[req.URL.Path]; ok {
				if code == 0 {
					_, _ = w.Write([]byte("<html>"))
					return
				}
				w.WriteHeader(code)
				_, _ = w.Write([]byte(`{"message":"no"}`))
				return
			}
			if !strings.HasPrefix(req.URL.Path, "/login/") && !strings.Contains(req.URL.Path, "/applications/") &&
				req.Header.Get("Authorization") != "Bearer gho_ok" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
				return
			}
			next.ServeHTTP(w, req)
		})
	})
	js := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	r.Post("/login/oauth/access_token", func(w http.ResponseWriter, req *http.Request) {
		if err := req.ParseForm(); err != nil {
			t.Error(err)
		}
		f := req.PostForm
		switch {
		case f.Get("client_secret") != "s3cret":
			js(w, map[string]string{"error": "incorrect_client_credentials"})
		case f.Get("code") != "good" || f.Get("code_verifier") != "verifier":
			js(w, map[string]string{"error": "bad_verification_code"})
		default:
			js(w, map[string]string{"access_token": "gho_ok", "token_type": "bearer"})
		}
	})
	r.Route("/api/v3", func(r chi.Router) {
		// The check of a token knows gho_ok as the App client's for user
		// 42, gho_anon as the App's naming no user, and no other.
		r.Post("/applications/{client}/token", func(w http.ResponseWriter, req *http.Request) {
			id, secret, ok := req.BasicAuth()
			var in struct {
				AccessToken string `json:"access_token"` //nolint:tagliatelle // GitHub's spelling
			}
			switch {
			case !ok || id != chi.URLParam(req, "client") || id != "client" || secret != "s3cret":
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"message":"Bad credentials"}`))
			case json.NewDecoder(req.Body).Decode(&in) != nil || in.AccessToken == "":
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"message":"Validation Failed"}`))
			case in.AccessToken == "gho_ok":
				js(w, map[string]any{"token": in.AccessToken, "user": map[string]any{"id": 42, "login": "octo"}})
			case in.AccessToken == "gho_anon":
				js(w, map[string]any{"token": in.AccessToken})
			default:
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"Not Found"}`))
			}
		})
		r.Get("/user", func(w http.ResponseWriter, _ *http.Request) {
			js(w, map[string]any{"id": 42, "login": "octo", "name": "Octo Cat", "avatar_url": "https://avatars.test/u/42"})
		})
		r.Get("/user/emails", func(w http.ResponseWriter, _ *http.Request) {
			js(w, []map[string]any{
				{"email": "old@example.com", "primary": false, "verified": true},
				{"email": "octo@example.com", "primary": true, "verified": true},
			})
		})
		r.Get("/user/teams", func(w http.ResponseWriter, req *http.Request) {
			s.teams++
			if req.URL.Query().Get("page") == "" {
				w.Header().Set("Link", `<https://`+req.Host+`/api/v3/user/teams?page=2>; rel="next"`)
				js(w, []map[string]any{
					{"slug": "ops", "organization": map[string]string{"login": "Acme-GH"}},
					{"slug": "elsewhere", "organization": map[string]string{"login": "other"}},
				})
				return
			}
			js(w, []map[string]any{{"slug": "dev", "organization": map[string]string{"login": "acme-gh"}}})
		})
		r.Get("/orgs/{org}/memberships/{user}", func(w http.ResponseWriter, req *http.Request) {
			switch {
			case chi.URLParam(req, "user") != "octo" || s.member == http.StatusNotFound:
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"Not Found"}`))
			case s.member == 1:
				js(w, map[string]string{"state": "pending", "role": "member"})
			default:
				js(w, map[string]string{"state": "active", "role": "admin"})
			}
		})
	})
	return r
}

func start(t *testing.T, s *server) (*githuboauth.GitHub, sso.GitHubEndpoints) {
	t.Helper()
	srv := httptest.NewTLSServer(s.handler(t))
	t.Cleanup(srv.Close)
	c := srv.Client()
	c.Timeout = 2 * time.Second
	return githuboauth.New(c), sso.GitHubEndpointsOf(srv.URL)
}

func TestUnitExchange(t *testing.T) {
	g, ep := start(t, &server{})
	ctx := t.Context()
	c := sso.Client{ID: "client", Secret: "s3cret", RedirectURI: "https://iw.test/auth/github/callback"}
	if tok, err := g.Exchange(ctx, ep, c, "good", "verifier"); err != nil || tok != "gho_ok" {
		t.Errorf("Exchange = %q, %v", tok, err)
	}
	if _, err := g.Exchange(ctx, ep, c, "used", "verifier"); !errors.Is(err, sso.ErrToken) {
		t.Errorf("a redeemed code: %v", err)
	}
	c.Secret = "wrong"
	if _, err := g.Exchange(ctx, ep, c, "good", "verifier"); !errors.Is(err, sso.ErrToken) {
		t.Errorf("a wrong secret: %v", err)
	}
	g, ep = start(t, &server{fail: map[string]int{"/login/oauth/access_token": http.StatusBadGateway}})
	if _, err := g.Exchange(ctx, ep, c, "good", "verifier"); !errors.Is(err, sso.ErrProvider) {
		t.Errorf("GitHub down: %v", err)
	}
}

func TestUnitUser(t *testing.T) {
	s := &server{}
	g, ep := start(t, s)
	ctx := t.Context()
	u, err := g.User(ctx, ep, "acme-gh", "gho_ok")
	if err != nil || u.ID != 42 || u.Login != "octo" || u.Name != "Octo Cat" || u.Email != "octo@example.com" ||
		u.AvatarURL != "https://avatars.test/u/42" ||
		!slices.Equal(u.Teams, []string{"ops", "dev"}) || u.Role != "admin" || s.teams != 2 {
		t.Errorf("User = %+v, %v after %d team pages", u, err, s.teams)
	}
	s.member = 1
	if u, err := g.User(ctx, ep, "acme-gh", "gho_ok"); err != nil || u.Role != "" {
		t.Errorf("a pending membership: %+v, %v", u, err)
	}
	s.member = http.StatusNotFound
	if u, err := g.User(ctx, ep, "acme-gh", "gho_ok"); err != nil || u.Role != "" {
		t.Errorf("no membership: %+v, %v", u, err)
	}
	if _, err := g.User(ctx, ep, "acme-gh", "gho_bad"); !errors.Is(err, sso.ErrToken) {
		t.Errorf("a bad token: %v", err)
	}
	if _, err := g.User(ctx, ep, "acme-gh", ""); !errors.Is(err, sso.ErrProvider) {
		t.Errorf("no token: %v", err)
	}
	for path, code := range map[string]int{
		"/api/v3/user":                          http.StatusInternalServerError,
		"/api/v3/user/emails":                   http.StatusBadGateway,
		"/api/v3/user/teams":                    0,
		"/api/v3/orgs/acme-gh/memberships/octo": http.StatusServiceUnavailable,
	} {
		g, ep := start(t, &server{fail: map[string]int{path: code}})
		if _, err := g.User(ctx, ep, "acme-gh", "gho_ok"); !errors.Is(err, sso.ErrProvider) {
			t.Errorf("%s answering %d: %v", path, code, err)
		}
	}
}

// TestUnitCheck checks tokens as the App: its own token answers its
// user; another App's, a personal access token and one GitHub cannot
// check are sso.ErrToken; the App's credentials refused, GitHub failing,
// a body that is not JSON and an answer naming no user are
// sso.ErrProvider.
func TestUnitCheck(t *testing.T) {
	g, ep := start(t, &server{})
	ctx := t.Context()
	app := sso.Client{ID: "client", Secret: "s3cret"}
	if id, err := g.Check(ctx, ep, app, "gho_ok"); err != nil || id != 42 {
		t.Errorf("Check = %d, %v", id, err)
	}
	for name, tok := range map[string]string{"another App's": "gho_other", "a personal access token": "ghp_pat", "none": ""} {
		if _, err := g.Check(ctx, ep, app, tok); !errors.Is(err, sso.ErrToken) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := g.Check(ctx, ep, app, "gho_anon"); !errors.Is(err, sso.ErrProvider) {
		t.Errorf("no user: %v", err)
	}
	if _, err := g.Check(ctx, ep, sso.Client{ID: "client", Secret: "wrong"}, "gho_ok"); !errors.Is(err, sso.ErrProvider) ||
		errors.Is(err, sso.ErrToken) {
		t.Errorf("the App's credentials refused: %v", err)
	}
	if _, err := g.Check(ctx, sso.GitHubEndpoints{API: "://bad/"}, app, "gho_ok"); !errors.Is(err, sso.ErrProvider) {
		t.Errorf("an API URL that does not parse: %v", err)
	}
	for _, code := range []int{http.StatusInternalServerError, http.StatusBadGateway, 0} {
		g, ep := start(t, &server{fail: map[string]int{"/api/v3/applications/client/token": code}})
		if _, err := g.Check(ctx, ep, app, "gho_ok"); !errors.Is(err, sso.ErrProvider) {
			t.Errorf("the check answering %d: %v", code, err)
		}
	}
}

// TestUnitCheckSendsCredentialsToTheAPIAlone checks that a redirect from
// the check does not carry the App's credentials to another origin.
func TestUnitCheckSendsCredentialsToTheAPIAlone(t *testing.T) {
	var leaked bool
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _, leaked = req.BasicAuth()
		w.WriteHeader(http.StatusNotFound)
	}))
	defer other.Close()
	r := chi.NewRouter()
	r.Post("/api/v3/applications/client/token", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, other.URL+"/elsewhere", http.StatusTemporaryRedirect)
	})
	srv := httptest.NewTLSServer(r)
	defer srv.Close()
	c := srv.Client()
	c.Timeout = 2 * time.Second
	g := githuboauth.New(c)
	app := sso.Client{ID: "client", Secret: "s3cret"}
	if _, err := g.Check(t.Context(), sso.GitHubEndpointsOf(srv.URL), app, "gho_ok"); err == nil {
		t.Error("a redirect elsewhere checked the token")
	}
	if leaked {
		t.Error("the App's credentials reached another origin")
	}
}

// TestUnitBounded checks that an answer past MaxBody fails its read, and
// that an answer that never ends fails at the client's timeout.
func TestUnitBounded(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/api/v3/user", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"login":"` + strings.Repeat("x", githuboauth.MaxBody) + `"}`))
	})
	hang := func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-req.Context().Done()
	}
	r.Post("/login/oauth/access_token", hang)
	r.Post("/api/v3/applications/c/token", hang)
	srv := httptest.NewTLSServer(r)
	defer srv.Close()
	c := srv.Client()
	c.Timeout = 200 * time.Millisecond
	g, ep := githuboauth.New(c), sso.GitHubEndpointsOf(srv.URL)
	if _, err := g.User(t.Context(), ep, "acme-gh", "gho_ok"); !errors.Is(err, sso.ErrProvider) {
		t.Errorf("an answer past MaxBody: %v", err)
	}
	if _, err := g.Exchange(t.Context(), ep, sso.Client{ID: "c"}, "code", "v"); !errors.Is(err, sso.ErrProvider) {
		t.Errorf("an answer that never ends: %v", err)
	}
	if _, err := g.Check(t.Context(), ep, sso.Client{ID: "c"}, "gho_ok"); !errors.Is(err, sso.ErrProvider) {
		t.Errorf("a check that never answers: %v", err)
	}
	// A client without a transport sends through the default one.
	if g := githuboauth.New(&http.Client{}); g == nil {
		t.Error("New answered nil")
	}
}
