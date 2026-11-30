package http

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// gitHubServer is sso.GitHub answering user, or err for every call.
type gitHubServer struct {
	user sso.GitHubUser
	err  error
}

func (g *gitHubServer) Exchange(context.Context, sso.GitHubEndpoints, sso.Client, string, string) (string, error) {
	return "gho_token", g.err
}

func (g *gitHubServer) User(context.Context, sso.GitHubEndpoints, string, string) (sso.GitHubUser, error) {
	return g.user, g.err
}

func (g *gitHubServer) Check(context.Context, sso.GitHubEndpoints, sso.Client, string) (int64, error) {
	return g.user.ID, g.err
}

// addGitHub gives the organization an enabled GitHub OAuth provider.
func (w *world) addGitHub() sso.Provider {
	p := sso.Provider{
		OrganizationID: w.sso.org.ID, ID: kernel.NewULID(), Kind: sso.GitHubOAuth, Name: "GitHub",
		Settings:  sso.Settings{BaseURL: "https://github.com", ClientID: "gh", Organization: "acme-gh"},
		EnabledAt: t0, Default: true,
	}
	w.sso.ps = append(w.sso.ps, p)
	return p
}

// TestUnitGitHubSignInOperations runs oauthRedirect, oauthToken and
// oauthUser: the redirect binds the request to its temporary token and
// sets it as the request's cookie, the token answers the session's ID and
// sets its cookie, and the user answers the User in the new session.
func TestUnitGitHubSignInOperations(t *testing.T) {
	w := newWorld(t)
	if out := decode[api.OAuthRedirect](t, w.do(t, http.MethodPost, "/auth/github/redirect?organization=acme", "", "")); out.Enabled {
		t.Errorf("no GitHub OAuth provider: %+v", out)
	}
	w.addGitHub()
	w.sso.sole = true
	if out := decode[api.OAuthRedirect](t, w.do(t, http.MethodPost, "/auth/github/redirect", "", "")); !out.Enabled {
		t.Errorf("the sole organization's provider: %+v", out)
	}
	rec := w.do(t, http.MethodPost, "/auth/github/redirect?organization=acme", "", "")
	rd := decode[api.OAuthRedirect](t, rec)
	bind := cookieOf(t, answerOf(rec), sso.RequestCookie)
	loc, err := url.Parse(rd.ProviderUrl)
	if !rd.Enabled || err != nil || loc.Host != "github.com" || bind.Value != rd.TemporaryToken || !bind.HttpOnly {
		t.Fatalf("redirect %+v, cookie %+v", rd, bind)
	}
	state := loc.Query().Get("state")
	body := fmt.Sprintf(`{"code":"c","state":%q,"temporaryToken":%q}`, state, rd.TemporaryToken)
	rec = w.do(t, http.MethodPost, "/auth/github/token?organization=acme", "", body)
	id := decode[string](t, rec)
	sess := cookieOf(t, answerOf(rec), session.CookieName)
	sid, _ := kernel.ParseULID(id)
	if ss, ok := w.st.sessions[sid]; !ok || !ss.IDPAdmin || ss.Login != "octo" || sess.Value == "" {
		t.Errorf("token answered %q, session %+v", id, ss)
	}
	if rec := w.browse(t, http.MethodGet, "/viewer", sess.Value, "", ""); rec.Code != http.StatusOK {
		t.Errorf("the new session's viewer: %d %s", rec.Code, rec.Body)
	}
	if rec := w.do(t, http.MethodPost, "/auth/github/token?organization=acme", "", body); rec.Code != http.StatusUnauthorized ||
		!strings.Contains(rec.Body.String(), "unauthenticated") {
		t.Errorf("a replay: %d %s", rec.Code, rec.Body)
	}

	rec = w.do(t, http.MethodPost, "/auth/github/user?organization=acme", "", `{"token":"gho_held"}`)
	u := decode[api.User](t, rec)
	if rec.Code != http.StatusOK || u.Id != "octo" || cookieOf(t, answerOf(rec), session.CookieName).Value == "" {
		t.Errorf("user: %d %+v", rec.Code, u)
	}
	for err, want := range map[error]int{
		fmt.Errorf("%w: 401", sso.ErrToken):    http.StatusUnauthorized,
		fmt.Errorf("%w: 502", sso.ErrProvider): http.StatusBadGateway,
	} {
		w.gh.err = err
		if rec := w.do(t, http.MethodPost, "/auth/github/user?organization=acme", "", `{"token":"t"}`); rec.Code != want {
			t.Errorf("GitHub answering %v: %d %s", err, rec.Code, rec.Body)
		}
	}
	w.gh.err, w.gh.user.Role = nil, ""
	if rec := w.do(t, http.MethodPost, "/auth/github/user?organization=acme", "", `{"token":"t"}`); rec.Code != http.StatusForbidden {
		t.Errorf("a user outside the organization: %d %s", rec.Code, rec.Body)
	}
	if rec := w.do(t, http.MethodPost, "/auth/github/redirect?organization=other", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown organization: %d %s", rec.Code, rec.Body)
	}
	w.sso.signErr = &featuresapi.LimitError{Limit: "seats"}
	w.gh.user.Role = sso.GitHubMember
	if rec := w.do(t, http.MethodPost, "/auth/github/user?organization=acme", "", `{"token":"t"}`); rec.Code != http.StatusForbidden ||
		!strings.Contains(rec.Body.String(), "limit-reached") {
		t.Errorf("seats full: %d %s", rec.Code, rec.Body)
	}
	w.sso.signErr = nil
	w.st.down = true
	if rec := w.do(t, http.MethodPost, "/auth/github/user?organization=acme", "", `{"token":"t"}`); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("the sessions down: %d %s", rec.Code, rec.Body)
	}
}

// TestUnitGitHubCallback signs in through the pages and the GitHub
// callback, and refuses a user outside the GitHub organization with a
// page.
func TestUnitGitHubCallback(t *testing.T) {
	w := newWorld(t)
	p := w.addGitHub()
	start := func() (*http.Cookie, string) {
		res := w.get(t, "/auth/login/acme/"+p.ID.String()+"?return_to=%2Fstacks")
		loc, err := url.Parse(res.Header.Get("Location"))
		if res.StatusCode != http.StatusFound || err != nil || loc.Path != "/login/oauth/authorize" {
			t.Fatalf("start: %d %q", res.StatusCode, res.Header.Get("Location"))
		}
		return cookieOf(t, res, sso.RequestCookie), loc.Query().Get("state")
	}
	bind, state := start()
	res := w.get(t, "/auth/github/callback?code=c&state="+state, bind)
	if res.StatusCode != http.StatusFound || res.Header.Get("Location") != "/stacks" ||
		cookieOf(t, res, session.CookieName).Value == "" || cookieOf(t, res, sso.RequestCookie).MaxAge >= 0 {
		t.Fatalf("callback: %d %q %s", res.StatusCode, res.Header.Get("Location"), res.Body)
	}
	w.gh.user.Role = ""
	bind, state = start()
	res = w.get(t, "/auth/github/callback?code=c&state="+state, bind)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(res.Body, `<code id="code">forbidden</code>`) {
		t.Errorf("a user outside the organization: %d %s", res.StatusCode, res.Body)
	}
	w.st.down = true
	if res := w.get(t, "/auth/github/callback?state=s", &http.Cookie{Name: session.CookieName, Value: "x"}); res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("sessions down at the callback: %d", res.StatusCode)
	}
}

func TestUnitGitHubProblem(t *testing.T) {
	for err, want := range map[error]string{
		sso.ErrRequest:     "unauthenticated",
		sso.ErrNotMember:   "forbidden",
		sso.ErrDeactivated: "forbidden",
		sso.ErrNotOffered:  "not-found",
		port.ErrNotFound:   "not-found",
		sso.ErrProvider:    "upstream-error",
		&featuresapi.Refusal{Feature: "organization"}: "feature-not-in-tier",
		&featuresapi.LimitError{Limit: "seats"}:       "limit-reached",
	} {
		var pe *problem.Error
		if !errors.As(githubProblem(err), &pe) || !strings.HasSuffix(pe.Problem.Type, ":"+want) {
			t.Errorf("githubProblem(%v) = %v, want %s", err, githubProblem(err), want)
		}
	}
	if err := githubProblem(errDown); !errors.Is(err, errDown) {
		t.Errorf("an unreachable store: %v", err)
	}
}
