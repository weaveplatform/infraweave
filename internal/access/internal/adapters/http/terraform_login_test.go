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
	codes map[string]terraformlogin.Code
	down  bool
}

func (c *cliCodes) CreateTerraformLoginCode(_ context.Context, code terraformlogin.Code) error {
	if c.down {
		return errDown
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
	}), w.auth).Routes(r)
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

// TestUnitTerraformLoginEndpoints checks the authorization endpoint's
// answers: a refusal in place before any session is read, a sign-in that
// returns here for a browser with none, the listener with a code for a
// member's, and a store it cannot reach.
func TestUnitTerraformLoginEndpoints(t *testing.T) {
	w := newWorld(t)
	codes := &cliCodes{codes: map[string]terraformlogin.Code{}}
	h := terraformLoginRouter(w, codes)
	_, secret := w.member(w.acct)
	get := func(target, cookie string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: session.CookieName, Value: cookie})
		}
		return serve(t, h, req)
	}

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
	loc, _ := url.Parse(rec.Header().Get("Location"))
	if rec.Code != http.StatusFound || !strings.HasPrefix(loc.String(), cliListener+"?") ||
		loc.Query().Get("state") != "s1" || len(codes.codes) != 1 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("a member's session: %d to %s", rec.Code, loc)
	}
	codes.down = true
	if rec := get(cliAuthorize("terraform-cli"), secret); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a store it cannot reach: %d %s", rec.Code, rec.Body)
	}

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

// TestUnitTerraformLoginEntersTheSoleAccount checks a session in no
// account: the one account that admits the member is entered, with the
// browser's new cookie, and a member several admit is refused in place.
func TestUnitTerraformLoginEntersTheSoleAccount(t *testing.T) {
	w := newWorld(t)
	codes := &cliCodes{codes: map[string]terraformlogin.Code{}}
	h := terraformLoginRouter(w, codes)
	get := func(secret string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, cliAuthorize("terraform-cli"), nil)
		req.AddCookie(&http.Cookie{Name: session.CookieName, Value: secret})
		return serve(t, h, req)
	}
	home := session.Admitted{ID: w.acct, Slug: "home", Name: "Home"}
	_, sole := w.member(kernel.AccountID{}, home)
	rec := get(sole)
	if rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), cliListener+"?") ||
		rec.Header().Get("Set-Cookie") == "" {
		t.Errorf("a member one account admits: %d to %s, cookie %q", rec.Code, rec.Header().Get("Location"),
			rec.Header().Get("Set-Cookie"))
	}
	for c := range codes.codes {
		if codes.codes[c].AccountID != w.acct {
			t.Errorf("the code names %s, want the sole account", codes.codes[c].AccountID)
		}
	}
	_, several := w.member(kernel.AccountID{}, home, session.Admitted{ID: kernel.NewAccountID(), Slug: "other"})
	if rec := get(several); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "no account is selected") {
		t.Errorf("a member two accounts admit: %d %s", rec.Code, rec.Body)
	}
}

// TestUnitTerraformLoginEntryRefused checks a sole account the member
// cannot enter: with no seat left the login is refused in place, naming
// the seat, and with the store down it answers 503. Neither issues a
// code or replaces the browser's cookie.
func TestUnitTerraformLoginEntryRefused(t *testing.T) {
	w := newWorld(t)
	codes := &cliCodes{codes: map[string]terraformlogin.Code{}}
	h := terraformLoginRouter(w, codes)
	_, secret := w.member(kernel.AccountID{}, session.Admitted{ID: w.acct, Slug: "home", Name: "Home"})
	for _, c := range []struct {
		name  string
		stage func()
		code  int
		says  string
	}{
		{"no seat left", func() {
			w.st.seatless = &featuresapi.LimitError{Limit: featuresapi.Seats, Scope: featuresapi.ScopeAccount, Value: 1}
		}, http.StatusBadRequest, "the account has no seat left for the member"},
		{"the store down", func() { w.st.seatless, w.st.down = nil, true }, http.StatusServiceUnavailable, ""},
	} {
		c.stage()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, cliAuthorize("terraform-cli"), nil)
		req.AddCookie(&http.Cookie{Name: session.CookieName, Value: secret})
		rec := serve(t, h, req)
		if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.says) ||
			rec.Header().Get("Set-Cookie") != "" || len(codes.codes) != 0 {
			t.Errorf("%s: %d %s, cookie %q, %d codes", c.name, rec.Code, rec.Body, rec.Header().Get("Set-Cookie"), len(codes.codes))
		}
	}
}
