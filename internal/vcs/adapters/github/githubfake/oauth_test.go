package githubfake_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/vcs/adapters/github/githubfake"
)

func serve(t *testing.T, h http.Handler, method, target, auth string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequestWithContext(t.Context(), method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// TestUnitOAuthWebFlow signs a user in through the authorize and token
// routes in both layouts, and reads the user, its e-mails, teams,
// organizations and membership with the token.
func TestUnitOAuthWebFlow(t *testing.T) {
	f := githubfake.New()
	f.AddOAuthApp("client", "s3cret")
	id := f.AddUser("octo", "Octo Cat", "octo@example.com", true)
	f.SetMembership("acme-gh", "octo", "admin", "active")
	f.AddTeam("acme-gh", "ops", "octo")
	f.AddTeam("acme-gh", "dev", "someone")
	verifier := "a-verifier-of-enough-length-for-pkce-0123456789"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	for prefix, h := range map[string]http.Handler{"/api/v3": f.Handler(), "": f.PublicHandler()} {
		authorize := "/login/oauth/authorize?" + url.Values{
			"client_id": {"client"}, "redirect_uri": {"https://iw.test/cb?x=1"}, "state": {"st"},
			"code_challenge": {challenge}, "code_challenge_method": {"S256"},
		}.Encode()
		f.SignInNext("")
		if w := serve(t, h, http.MethodGet, authorize, "", nil); w.Code != http.StatusBadRequest {
			t.Errorf("authorize with no user signed in: %d", w.Code)
		}
		f.SignInNext("octo")
		w := serve(t, h, http.MethodGet, authorize, "", nil)
		loc, _ := url.Parse(w.Header().Get("Location"))
		code := loc.Query().Get("code")
		if w.Code != http.StatusFound || loc.Host != "iw.test" || loc.Query().Get("state") != "st" ||
			loc.Query().Get("x") != "1" || code == "" {
			t.Fatalf("authorize: %d %s", w.Code, loc)
		}
		redeem := url.Values{
			"client_id": {"client"}, "client_secret": {"s3cret"}, "code": {code},
			"code_verifier": {verifier}, "redirect_uri": {"https://iw.test/cb?x=1"},
		}
		wrong := url.Values{}
		for k, v := range redeem {
			wrong[k] = v
		}
		wrong.Set("client_secret", "wrong")
		w = serve(t, h, http.MethodPost, "/login/oauth/access_token", "", wrong)
		if !strings.Contains(w.Body.String(), "incorrect_client_credentials") {
			t.Errorf("a wrong secret: %s", w.Body)
		}
		w = serve(t, h, http.MethodPost, "/login/oauth/access_token", "", redeem)
		var tok map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &tok); err != nil || !strings.HasPrefix(tok["access_token"], "gho_") {
			t.Fatalf("redeem: %s", w.Body)
		}
		w = serve(t, h, http.MethodPost, "/login/oauth/access_token", "", redeem)
		if !strings.Contains(w.Body.String(), "bad_verification_code") {
			t.Errorf("a redeemed code: %s", w.Body)
		}
		bearer := "Bearer " + tok["access_token"]
		if w := check(t, h, prefix, "client", "s3cret", tok["access_token"]); w.Code != http.StatusOK ||
			!strings.Contains(w.Body.String(), fmt.Sprintf(`"id":%d,"login":"octo"`, id)) {
			t.Errorf("the check of the App's own token: %d %s", w.Code, w.Body)
		}
		var user map[string]any
		w = serve(t, h, http.MethodGet, prefix+"/user", bearer, nil)
		if json.Unmarshal(w.Body.Bytes(), &user) != nil || user["login"] != "octo" || user["id"] != float64(id) {
			t.Errorf("/user: %s", w.Body)
		}
		for path, want := range map[string]string{
			"/user/emails":                   `"email":"octo@example.com","primary":true`,
			"/user/teams":                    `"slug":"ops"`,
			"/user/orgs":                     `"login":"acme-gh"`,
			"/orgs/acme-gh/memberships/octo": `"role":"admin"`,
		} {
			if w := serve(t, h, http.MethodGet, prefix+path, bearer, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
				t.Errorf("%s: %d %s", path, w.Code, w.Body)
			}
		}
		if w := serve(t, h, http.MethodGet, prefix+"/user/teams", bearer, nil); strings.Contains(w.Body.String(), `"dev"`) {
			t.Errorf("a team the user is not in: %s", w.Body)
		}
		if w := serve(t, h, http.MethodGet, prefix+"/orgs/other/memberships/octo", bearer, nil); w.Code != http.StatusNotFound {
			t.Errorf("no membership: %d", w.Code)
		}
		if w := serve(t, h, http.MethodGet, prefix+"/user", "token nope", nil); w.Code != http.StatusUnauthorized {
			t.Errorf("an unknown token: %d", w.Code)
		}
	}
	// A token held already, a form answer, and a removed membership.
	held := f.UserToken("octo", "client")
	f.SetMembership("acme-gh", "octo", "", "")
	h := f.PublicHandler()
	if w := serve(t, h, http.MethodGet, "/orgs/acme-gh/memberships/octo", "token "+held, nil); w.Code != http.StatusNotFound {
		t.Errorf("a removed membership: %d", w.Code)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/login/oauth/access_token", strings.NewReader("code=x&client_id=client&client_secret=s3cret"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Body.String() != "error=bad_verification_code" {
		t.Errorf("a form answer: %s", w.Body)
	}
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/login/oauth/access_token", strings.NewReader("%zz"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), "invalid_request") {
		t.Errorf("a body that is not a form: %s", w.Body)
	}
	f.AddUser("quiet", "", "", false)
	if w := serve(t, h, http.MethodGet, "/user/emails", "token "+f.UserToken("quiet", "client"), nil); strings.Contains(w.Body.String(), `"primary":true`) {
		t.Errorf("a user with no e-mail: %s", w.Body)
	}
}

// TestUnitFailNext checks that FailNext answers the next request on its
// path alone, with a server error, a body that is not JSON, or a body
// that does not arrive before the request ends.
func TestUnitFailNext(t *testing.T) {
	f := githubfake.New()
	f.AddUser("octo", "", "", false)
	tok := "token " + f.UserToken("octo", "client")
	h := f.Handler()
	f.FailNext("/user/emails", githubfake.ServerError)
	f.FailNext("/user", githubfake.Malformed)
	if w := serve(t, h, http.MethodGet, "/api/v3/user", tok, nil); w.Code != http.StatusOK || json.Valid(w.Body.Bytes()) {
		t.Errorf("a malformed body: %d %s", w.Code, w.Body)
	}
	if w := serve(t, h, http.MethodGet, "/api/v3/user", tok, nil); !json.Valid(w.Body.Bytes()) {
		t.Errorf("the next request: %s", w.Body)
	}
	if w := serve(t, h, http.MethodGet, "/api/v3/user/emails", tok, nil); w.Code < http.StatusInternalServerError {
		t.Errorf("a server error: %d", w.Code)
	}
	f.FailNext("/user", githubfake.SlowBody)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v3/user", nil)
	req.Header.Set("Authorization", tok)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Body.Len() != 0 {
		t.Errorf("a slow body: %d %s", w.Code, w.Body)
	}
}

// check posts token to the check route of the App client, authenticated
// with secret, under prefix.
func check(t *testing.T, h http.Handler, prefix, client, secret, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, prefix+"/applications/"+client+"/token",
		strings.NewReader(fmt.Sprintf(`{"access_token":%q}`, token)))
	if client != "" {
		req.SetBasicAuth(client, secret)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// TestUnitCheckToken checks tokens as an OAuth App in both layouts: its
// own token answers the user, another App's, one of no App and an
// unknown one 404, a body naming no token 422, and credentials that are
// not the App's 401; FailNext fails one check with a server error or no
// answer at all.
func TestUnitCheckToken(t *testing.T) {
	f := githubfake.New()
	f.AddOAuthApp("client", "s3cret")
	f.AddOAuthApp("other", "0ther")
	id := f.AddUser("octo", "", "", false)
	own, elsewhere, personal := f.UserToken("octo", "client"), f.UserToken("octo", "other"), f.UserToken("octo", "")
	if !strings.HasPrefix(personal, "ghp_") {
		t.Errorf("a personal access token: %s", personal)
	}
	for prefix, h := range map[string]http.Handler{"/api/v3": f.Handler(), "": f.PublicHandler()} {
		if w := check(t, h, prefix, "client", "s3cret", own); w.Code != http.StatusOK ||
			!strings.Contains(w.Body.String(), fmt.Sprintf(`"id":%d`, id)) ||
			!strings.Contains(w.Body.String(), `"client_id":"client"`) {
			t.Errorf("%s: the App's own token: %d %s", prefix, w.Code, w.Body)
		}
		if w := check(t, h, prefix, "other", "0ther", elsewhere); w.Code != http.StatusOK {
			t.Errorf("%s: the other App's own token: %d %s", prefix, w.Code, w.Body)
		}
		for name, tok := range map[string]string{"another App's": elsewhere, "no App's": personal, "an unknown": "gho_unknown"} {
			if w := check(t, h, prefix, "client", "s3cret", tok); w.Code != http.StatusNotFound {
				t.Errorf("%s: %s token: %d %s", prefix, name, w.Code, w.Body)
			}
		}
		if w := check(t, h, prefix, "client", "s3cret", ""); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: no token: %d", prefix, w.Code)
		}
		for name, c := range map[string][2]string{
			"a wrong secret": {"client", "wrong"}, "an unknown App": {"nobody", "s3cret"}, "another App's credentials": {"other", "0ther"},
		} {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, prefix+"/applications/client/token",
				strings.NewReader(fmt.Sprintf(`{"access_token":%q}`, own)))
			req.SetBasicAuth(c[0], c[1])
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("%s: %s: %d", prefix, name, w.Code)
			}
		}
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, prefix+"/applications/client/token",
			strings.NewReader(fmt.Sprintf(`{"access_token":%q}`, own)))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s: no credentials: %d", prefix, w.Code)
		}
	}
	h := f.Handler()
	f.FailNext("/applications", githubfake.ServerError)
	if w := check(t, h, "/api/v3", "client", "s3cret", own); w.Code < http.StatusInternalServerError {
		t.Errorf("a server error: %d", w.Code)
	}
	if w := check(t, h, "/api/v3", "client", "s3cret", own); w.Code != http.StatusOK {
		t.Errorf("the check after it: %d", w.Code)
	}
	f.FailNext("/applications", githubfake.Hang)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v3/applications/client/token",
		strings.NewReader(fmt.Sprintf(`{"access_token":%q}`, own)))
	req.SetBasicAuth("client", "s3cret")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Body.Len() != 0 {
		t.Errorf("a check with no answer: %d %s", w.Code, w.Body)
	}
}
