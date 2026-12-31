package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/oauth"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/terraformlogin"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// cliCodes is terraformlogin.Store in memory.
type cliCodes struct {
	codes   map[string]terraformlogin.Code
	refusal error
}

func (c *cliCodes) ApproveTerraformLogin(_ context.Context, _ kernel.Principal, code terraformlogin.Code) error {
	if c.refusal != nil {
		return c.refusal
	}
	c.codes[string(code.Hash)] = code
	return nil
}

func (c *cliCodes) RedeemTerraformLoginCode(
	_ context.Context,
	hash []byte,
	grant func(terraformlogin.Code, oauth.Owner) (session.Session, error),
) (session.Session, []kernel.ULID, error) {
	code, ok := c.codes[string(hash)]
	if !ok {
		return session.Session{}, nil, port.ErrNotFound
	}
	delete(c.codes, string(hash))
	ss, err := grant(code, oauth.Owner{Login: "alice"})
	return ss, nil, err
}

func (*cliCodes) ExpireTerraformLoginCodes(context.Context, time.Time) error { return nil }

const (
	cliVerifier  = "dBjftJeZ4CVP-mJ0kXpzBoJiIQ3RFgHXjSb-Fy6wEjc"
	cliChallenge = "HkKUEL2dpOqC0PvjGLrd-Rg2eXa5UfJNP_uJ6V6lsHI"
	cliListener  = "http://localhost:10000/login"
)

func terraformLoginRouter(w *world, codes *cliCodes) http.Handler {
	r := chi.NewRouter()
	NewTerraformLogin(terraformlogin.NewService(terraformlogin.Deps{
		Store: codes, Tokens: w.st, Audience: publicURL, CodeTTL: time.Minute,
		TokenTTL: time.Hour, Now: func() time.Time { return t0 },
	}), w.auth, publicURL).Routes(r)
	return r
}

func cliAuthorize(client string) string {
	return "/terraform-login?" + url.Values{
		"client_id": {client}, "response_type": {"code"}, "redirect_uri": {cliListener},
		"state": {"s1"}, "code_challenge": {cliChallenge}, "code_challenge_method": {"S256"},
	}.Encode()
}

func serve(t *testing.T, h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// cliPage opens target in a browser holding cookie.
func cliPage(t *testing.T, h http.Handler, target, cookie string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: session.CookieName, Value: cookie})
	}
	return serve(t, h, req)
}

// cliAnswer posts the page's form, body, from origin.
func cliAnswer(t *testing.T, h http.Handler, target, cookie, origin, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.AddCookie(&http.Cookie{Name: session.CookieName, Value: cookie})
	return serve(t, h, req)
}

func cliAuthorized(acct kernel.AccountID) string {
	return url.Values{"decision": {"authorize"}, "account": {acct.String()}}.Encode()
}

// TestUnitTerraformLoginEndpoints checks the login's way through: a
// refusal in place before any session is read, a sign-in that returns here
// for a browser with none, a page that issues nothing for a member's, the
// listener with a code once the member authorizes it, and the code's
// redemption.
func TestUnitTerraformLoginEndpoints(t *testing.T) {
	w := newWorld(t)
	codes := &cliCodes{codes: map[string]terraformlogin.Code{}}
	h := terraformLoginRouter(w, codes)
	_, secret := w.member(w.acct, session.Admitted{ID: w.acct, Slug: "home", Name: "Home"})
	get := func(target, cookie string) *httptest.ResponseRecorder { return cliPage(t, h, target, cookie) }

	if rec := get(cliAuthorize("other"), secret); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), `"error":"invalid_request"`) {
		t.Errorf("another client: %d %s", rec.Code, rec.Body)
	}
	for _, cookie := range []string{"", "unknown"} {
		rec := get(cliAuthorize("terraform-cli"), cookie)
		want := "/auth/login?" + url.Values{"return_to": {cliAuthorize("terraform-cli")}}.Encode()
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != want {
			t.Errorf("cookie %q: %d to %s, want the sign-in returning here", cookie, rec.Code, rec.Header().Get("Location"))
		}
	}
	rec := get(cliAuthorize("terraform-cli"), secret)
	if rec.Code != http.StatusOK || rec.Header().Get("Location") != "" || len(codes.codes) != 0 ||
		rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(rec.Body.String(), "<strong>alice</strong>") {
		t.Errorf("a member's session: %d with %d codes, %s", rec.Code, len(codes.codes), rec.Body)
	}
	rec = cliAnswer(t, h, cliAuthorize("terraform-cli"), secret, publicURL, cliAuthorized(w.acct))
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(loc.String(), cliListener+"?") ||
		loc.Query().Get("state") != "s1" || len(codes.codes) != 1 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("an authorized login: %d to %s, %s", rec.Code, loc, rec.Body)
	}
	w.st.down = true
	if rec := get(cliAuthorize("terraform-cli"), secret); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a store it cannot reach: %d %s", rec.Code, rec.Body)
	}
	w.st.down = false

	// The token endpoint redeems the code once, for an answer no cache
	// keeps.
	post := func(form url.Values, body string) *httptest.ResponseRecorder {
		if form != nil {
			body = form.Encode()
		}
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/terraform/token", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return serve(t, h, req)
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "client_id": {"terraform-cli"}, "code": {loc.Query().Get("code")},
		"code_verifier": {cliVerifier}, "redirect_uri": {cliListener},
	}
	rec = post(form, "")
	var tok terraformlogin.Token
	if err := json.Unmarshal(rec.Body.Bytes(), &tok); err != nil || rec.Code != http.StatusOK ||
		tok.TokenType != "bearer" || tok.ExpiresIn != 3600 || tok.AccessToken == "" ||
		rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Pragma") != "no-cache" {
		t.Errorf("redeem: %d %s, %v", rec.Code, rec.Body, err)
	}
	if rec := post(form, ""); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"invalid_grant"`) {
		t.Errorf("redeem again: %d %s", rec.Code, rec.Body)
	}
	if rec := post(nil, "%zz"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"error":"invalid_request"`) {
		t.Errorf("a body that is no form: %d %s", rec.Code, rec.Body)
	}
}

// TestUnitTerraformLoginPageSelectsAnAccount checks which account the page
// selects: the one the browser works in, the only one there is, or none
// for the member to choose. A member no account admits can only cancel.
func TestUnitTerraformLoginPageSelectsAnAccount(t *testing.T) {
	w := newWorld(t)
	h := terraformLoginRouter(w, &cliCodes{codes: map[string]terraformlogin.Code{}})
	home := session.Admitted{ID: w.acct, Slug: "home", Name: "Home & Away"}
	other := session.Admitted{ID: kernel.NewAccountID(), Slug: "other", Name: "Other"}
	radio := func(a session.Admitted, selected string) string {
		return `value="` + a.ID.String() + `" required` + selected + `>`
	}
	for name, tc := range map[string]struct {
		open   kernel.AccountID
		admits []session.Admitted
		want   []string
	}{
		"the open one": {other.ID, []session.Admitted{home, other}, []string{radio(home, ""), radio(other, " checked"), "Home &amp; Away (home)"}},
		"the only one": {kernel.AccountID{}, []session.Admitted{home}, []string{radio(home, " checked")}},
		"none open":    {kernel.AccountID{}, []session.Admitted{home, other}, []string{radio(home, ""), radio(other, "")}},
		"none admits":  {kernel.AccountID{}, nil, []string{"No account admits you"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, secret := w.member(tc.open, tc.admits...)
			page := cliPage(t, h, cliAuthorize("terraform-cli"), secret).Body.String()
			for _, want := range tc.want {
				if !strings.Contains(page, want) {
					t.Errorf("the page lacks %q:\n%s", want, page)
				}
			}
			if got := strings.Contains(page, `value="authorize"`); got != (len(tc.admits) > 0) {
				t.Errorf("the page offers to authorize: %t", got)
			}
			if !strings.Contains(page, `value="cancel"`) {
				t.Error("the page offers no way to cancel")
			}
		})
	}
}

// TestUnitTerraformLoginPageLetsTheFormReachTheListener checks the page's
// policy: a browser applies form-action to the redirect that answers the
// form, and sends the Origin null under the no-referrer policy.
func TestUnitTerraformLoginPageLetsTheFormReachTheListener(t *testing.T) {
	w := newWorld(t)
	h := terraformLoginRouter(w, &cliCodes{codes: map[string]terraformlogin.Code{}})
	_, secret := w.member(w.acct)
	for uri, want := range map[string]string{
		"http://localhost:10000/login": "http://localhost:10000;",
		"http://127.0.0.1:10010/login": "http://127.0.0.1:10010;",
		"http://[::1]:10000/login":     "http:;",
	} {
		target := strings.Replace(cliAuthorize("terraform-cli"), url.QueryEscape(cliListener), url.QueryEscape(uri), 1)
		hd := cliPage(t, h, target, secret).Header()
		if csp := hd.Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self' "+want) ||
			!strings.Contains(csp, "frame-ancestors 'none'") || hd.Get("Referrer-Policy") != "same-origin" {
			t.Errorf("%s: policy %q, referrer policy %q", uri, csp, hd.Get("Referrer-Policy"))
		}
	}
}

// TestUnitTerraformLoginAnswerRefused checks each answer that issues no
// code: a cancelled login, one from another site, one the form does not
// send, and one the account refuses.
func TestUnitTerraformLoginAnswerRefused(t *testing.T) {
	w := newWorld(t)
	codes := &cliCodes{codes: map[string]terraformlogin.Code{}}
	h := terraformLoginRouter(w, codes)
	_, secret := w.member(w.acct)
	authorized := cliAuthorized(w.acct)
	for name, tc := range map[string]struct {
		origin, body string
		refusal      error
		code         int
		says         string
	}{
		"cancelled":         {publicURL, "decision=cancel", nil, http.StatusOK, "Login cancelled"},
		"another site":      {"https://evil.example.com", authorized, nil, http.StatusForbidden, "did not come from the page"},
		"no origin":         {"", authorized, nil, http.StatusForbidden, "did not come from the page"},
		"no form":           {publicURL, "%zz", nil, http.StatusBadRequest, "the body is not a form"},
		"no decision":       {publicURL, "", nil, http.StatusBadRequest, "decision must be"},
		"no account":        {publicURL, "decision=authorize", nil, http.StatusBadRequest, "account must be"},
		"not admitted":      {publicURL, authorized, oauth.ErrNotAdmitted, http.StatusForbidden, "The account does not admit you."},
		"no seat":           {publicURL, authorized, &featuresapi.LimitError{Limit: featuresapi.Seats, Value: 1}, http.StatusForbidden, "no seat left"},
		"a policy's":        {publicURL, authorized, &session.LoginDenied{Message: "Office hours only."}, http.StatusForbidden, "Office hours only."},
		"an unread store's": {publicURL, authorized, errDown, http.StatusServiceUnavailable, ""},
	} {
		t.Run(name, func(t *testing.T) {
			codes.refusal = tc.refusal
			rec := cliAnswer(t, h, cliAuthorize("terraform-cli"), secret, tc.origin, tc.body)
			if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.says) ||
				rec.Header().Get("Location") != "" || len(codes.codes) != 0 {
				t.Errorf("%d to %q with %d codes: %s", rec.Code, rec.Header().Get("Location"), len(codes.codes), rec.Body)
			}
		})
	}
	if rec := cliAnswer(t, h, cliAuthorize("terraform-cli"), "unknown", publicURL, authorized); rec.Code != http.StatusFound ||
		!strings.HasPrefix(rec.Header().Get("Location"), "/auth/login?") {
		t.Errorf("an answer after the session ended: %d to %s, want the sign-in", rec.Code, rec.Header().Get("Location"))
	}
}
