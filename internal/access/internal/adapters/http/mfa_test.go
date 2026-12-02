package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/descope/virtualwebauthn"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/mfa"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/orgadmin"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/organization"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/session"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// keyBook keeps the security keys and challenges of the ceremonies.
type keyBook struct {
	keys       []mfa.Key
	challenges map[kernel.ULID]mfa.Challenge
	down       bool
}

func newKeyBook() *keyBook { return &keyBook{challenges: map[kernel.ULID]mfa.Challenge{}} }

func (b *keyBook) err() error {
	if b.down {
		return errDown
	}
	return nil
}

func (b *keyBook) Organization(context.Context, kernel.OrganizationID) (organization.Organization, error) {
	return organization.Organization{}, b.err()
}

func (b *keyBook) CreateChallenge(_ context.Context, c mfa.Challenge) error {
	b.challenges[c.ID] = c
	return b.err()
}

func (b *keyBook) ConsumeChallenge(_ context.Context, _ kernel.OrganizationID, id kernel.ULID) (mfa.Challenge, error) {
	c, ok := b.challenges[id]
	if !ok {
		return mfa.Challenge{}, port.ErrNotFound
	}
	delete(b.challenges, id)
	return c, nil
}

func (b *keyBook) MemberKeys(_ context.Context, _ kernel.OrganizationID, m kernel.MemberID) ([]mfa.Key, error) {
	var out []mfa.Key
	for _, k := range b.keys {
		if k.MemberID == m {
			out = append(out, k)
		}
	}
	return out, b.err()
}

func (b *keyBook) Keys(context.Context, kernel.OrganizationID) ([]mfa.Key, error) {
	return slices.Clone(b.keys), b.err()
}

func (b *keyBook) AddKey(_ context.Context, k mfa.Key, _ kernel.OrganizationAuditEntry) error {
	for _, o := range b.keys {
		if string(o.CredentialID) == string(k.CredentialID) {
			return mfa.ErrDuplicate
		}
	}
	b.keys = append(b.keys, k)
	return nil
}

func (b *keyBook) UseKey(_ context.Context, k mfa.Key, was uint32, _ time.Time) error {
	for i := range b.keys {
		if b.keys[i].ID == k.ID && b.keys[i].SignCount == was {
			b.keys[i].SignCount = k.SignCount
			return nil
		}
	}
	return mfa.ErrClone
}

func (b *keyBook) DeleteKeys(context.Context, kernel.OrganizationID, kernel.MemberID, []kernel.ULID, bool, func(mfa.Key) kernel.OrganizationAuditEntry) ([]mfa.Key, error) {
	return nil, nil
}

func (b *keyBook) AssertSession(context.Context, kernel.ULID, time.Time) error { return nil }

func (b *keyBook) SetEnforced(context.Context, kernel.OrganizationID, bool, kernel.ULID, kernel.OrganizationAuditEntry) ([]kernel.ULID, error) {
	return nil, nil
}

// webauthnBrowser is the browser of the ceremonies' virtual authenticator.
var webauthnBrowser = virtualwebauthn.RelyingParty{ID: "infraweave.test", Name: "infraweave", Origin: publicURL}

// ceremony posts body to target from the browser holding cookies, with
// the public URL's Origin.
func (w *world) ceremony(t *testing.T, target, body string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	return w.send(t, http.MethodPost, target, body, func(req *http.Request) {
		req.Header.Set("Origin", publicURL)
		for _, c := range cookies {
			req.AddCookie(c)
		}
	})
}

// begun is a begun ceremony's answer.
func begun(t *testing.T, rec *httptest.ResponseRecorder) (string, string) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("begin: %d %s", rec.Code, rec.Body)
	}
	var s started
	if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	return s.ChallengeID, string(s.Options)
}

// TestUnitMFAHeldSignIn follows a sign-in an organization's MFA
// enforcement holds: the callback sends the browser to the security key
// page with its request's cookie kept, the member registers a first key
// and asserts with it, and the assertion signs it in.
//
// ref: decision 0006 § "Human login"
func TestUnitMFAHeldSignIn(t *testing.T) {
	w := newWorld(t)
	w.sso.org.MFAEnforced = true
	w.sso.member = kernel.NewMemberID()
	res := w.get(t, "/auth/login/acme/"+w.sso.ps[0].ID.String()+"?return_to=%2Fstacks")
	bind := cookieOf(t, res, sso.RequestCookie)
	loc := res.Header.Get("Location")
	state := loc[strings.Index(loc, "state=")+len("state="):]
	if i := strings.IndexByte(state, '&'); i >= 0 {
		state = state[:i]
	}
	res = w.get(t, "/auth/oidc/callback?code=c&state="+state, bind)
	if res.StatusCode != http.StatusFound || res.Header.Get("Location") != "/auth/mfa" {
		t.Fatalf("a held callback: %d %q %s", res.StatusCode, res.Header.Get("Location"), res.Body)
	}
	if kept := cookieOf(t, res, sso.RequestCookie); kept.Value != bind.Value || kept.MaxAge <= 0 ||
		kept.SameSite != http.SameSiteLaxMode || len(res.Header.Values("Set-Cookie")) != 1 {
		t.Errorf("the held callback's cookies: %v", res.Header.Values("Set-Cookie"))
	}

	page := w.get(t, "/auth/mfa", bind)
	csp := page.Header.Get("Content-Security-Policy")
	if page.StatusCode != http.StatusOK || !strings.Contains(page.Body, `data-register="true"`) ||
		!strings.Contains(csp, "script-src 'nonce-") || !strings.Contains(page.Body, "<strong>alice</strong>") {
		t.Fatalf("the security key page: %d %q %s", page.StatusCode, csp, page.Body)
	}

	auth := virtualwebauthn.NewAuthenticator()
	cred := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
	id, opts := begun(t, w.ceremony(t, "/auth/mfa/registration", "", bind))
	o, err := virtualwebauthn.ParseAttestationOptions(opts)
	if err != nil {
		t.Fatal(err)
	}
	attestation := virtualwebauthn.CreateAttestationResponse(webauthnBrowser, auth, cred, *o)
	rec := w.ceremony(t, "/auth/mfa/registration/"+id, `{"name":"YubiKey","credential":`+attestation+`}`, bind)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"YubiKey"`) {
		t.Fatalf("registration: %d %s", rec.Code, rec.Body)
	}
	if rec := w.ceremony(t, "/auth/mfa/registration", "", bind); rec.Code != http.StatusConflict {
		t.Errorf("a held sign-in's second key: %d %s", rec.Code, rec.Body)
	}
	if page := w.get(t, "/auth/mfa", bind); !strings.Contains(page.Body, `data-register="false"`) {
		t.Errorf("the page after a registration: %s", page.Body)
	}

	id, opts = begun(t, w.ceremony(t, "/auth/mfa/assertion", "{}", bind))
	a, err := virtualwebauthn.ParseAssertionOptions(opts)
	if err != nil {
		t.Fatal(err)
	}
	cred.Counter = 1
	rec = w.ceremony(t, "/auth/mfa/assertion/"+id, virtualwebauthn.CreateAssertionResponse(webauthnBrowser, auth, cred, *a), bind)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"returnTo":"/stacks"`) {
		t.Fatalf("assertion: %d %s", rec.Code, rec.Body)
	}
	done := answerOf(rec)
	if sess := cookieOf(t, done, session.CookieName); sess.Value == "" {
		t.Error("no session after the assertion")
	}
	if cookieOf(t, done, sso.RequestCookie).MaxAge >= 0 {
		t.Error("the completion kept the request's cookie")
	}
	if rec := w.ceremony(t, "/auth/mfa/assertion", "", bind); rec.Code != http.StatusUnauthorized {
		t.Errorf("a completed hold's ceremony: %d %s", rec.Code, rec.Body)
	}
}

// TestUnitMFASession checks a member's ceremonies through its session: a
// second key, and an assertion that answers no destination; and the
// refusals of a ceremony's request.
func TestUnitMFASession(t *testing.T) {
	w := newWorld(t)
	_, secret := w.member(w.acct)
	c := &http.Cookie{Name: session.CookieName, Value: secret}
	auth := virtualwebauthn.NewAuthenticator()
	cred := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeRSA)
	if page := w.get(t, "/auth/mfa", c); page.StatusCode != http.StatusOK || !strings.Contains(page.Body, `data-register="true"`) {
		t.Errorf("a session's page: %d", page.StatusCode)
	}
	if rec := w.ceremony(t, "/auth/mfa/assertion", "", c); rec.Code != http.StatusConflict {
		t.Errorf("an assertion without a key: %d %s", rec.Code, rec.Body)
	}
	id, opts := begun(t, w.ceremony(t, "/auth/mfa/registration", "", c))
	o, _ := virtualwebauthn.ParseAttestationOptions(opts)
	attestation := virtualwebauthn.CreateAttestationResponse(webauthnBrowser, auth, cred, *o)
	for name, body := range map[string]string{
		"a blank name":     `{"name":" ","credential":` + attestation + `}`,
		"not a credential": `{"name":"k","credential":{}}`,
	} {
		if rec := w.ceremony(t, "/auth/mfa/registration/"+id, body, c); rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	id, opts = begun(t, w.ceremony(t, "/auth/mfa/registration", "", c))
	o, _ = virtualwebauthn.ParseAttestationOptions(opts)
	attestation = virtualwebauthn.CreateAttestationResponse(webauthnBrowser, auth, cred, *o)
	if rec := w.ceremony(t, "/auth/mfa/registration/"+id, `{"name":"k","credential":`+attestation+`}`, c); rec.Code != http.StatusOK {
		t.Fatalf("registration: %d %s", rec.Code, rec.Body)
	}
	id, opts = begun(t, w.ceremony(t, "/auth/mfa/registration", "", c))
	o, _ = virtualwebauthn.ParseAttestationOptions(opts)
	if rec := w.ceremony(t, "/auth/mfa/registration/"+id,
		`{"name":"again","credential":`+virtualwebauthn.CreateAttestationResponse(webauthnBrowser, auth, cred, *o)+`}`, c); rec.Code != http.StatusConflict {
		t.Errorf("a registered credential: %d %s", rec.Code, rec.Body)
	}
	id, opts = begun(t, w.ceremony(t, "/auth/mfa/assertion", "", c))
	a, _ := virtualwebauthn.ParseAssertionOptions(opts)
	cred.Counter = 7
	rec := w.ceremony(t, "/auth/mfa/assertion/"+id, virtualwebauthn.CreateAssertionResponse(webauthnBrowser, auth, cred, *a), c)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"returnTo":""}` {
		t.Errorf("a session's assertion: %d %s", rec.Code, rec.Body)
	}
	id, opts = begun(t, w.ceremony(t, "/auth/mfa/assertion", "", c))
	a, _ = virtualwebauthn.ParseAssertionOptions(opts)
	if rec := w.ceremony(t, "/auth/mfa/assertion/"+id, virtualwebauthn.CreateAssertionResponse(webauthnBrowser, auth, cred, *a), c); rec.Code != http.StatusForbidden {
		t.Errorf("a counter that did not increase: %d %s", rec.Code, rec.Body)
	}
	if rec := w.ceremony(t, "/auth/mfa/assertion/"+kernel.NewULID().String(), "{}", c); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown challenge: %d %s", rec.Code, rec.Body)
	}

	for name, c := range map[string]struct {
		set  func(*http.Request)
		body string
		want int
	}{
		"no Origin":      {func(r *http.Request) { r.Header.Del("Origin") }, "", http.StatusForbidden},
		"another Origin": {func(r *http.Request) { r.Header.Set("Origin", "https://evil.test") }, "", http.StatusForbidden},
		"a form": {
			func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }, "a=b",
			http.StatusUnsupportedMediaType,
		},
		"no browser": {func(r *http.Request) { r.Header.Del("Cookie") }, "", http.StatusUnauthorized},
		"a stale session": {func(r *http.Request) {
			r.Header.Del("Cookie")
			r.AddCookie(&http.Cookie{Name: session.CookieName, Value: "stale"})
		}, "", http.StatusUnauthorized},
	} {
		rec := w.send(t, http.MethodPost, "/auth/mfa/registration", c.body, func(r *http.Request) {
			r.Header.Set("Origin", publicURL)
			r.AddCookie(&http.Cookie{Name: session.CookieName, Value: secret})
			c.set(r)
		})
		if rec.Code != c.want {
			t.Errorf("%s: %d %s, want %d", name, rec.Code, rec.Body, c.want)
		}
	}
	if rec := w.ceremony(t, "/auth/mfa/registration/x", "", &http.Cookie{Name: session.CookieName, Value: secret}); rec.Code != http.StatusBadRequest {
		t.Errorf("a finish without a body: %d %s", rec.Code, rec.Body)
	}
	if rec := w.ceremony(t, "/auth/mfa/registration/x", `{"x":1}`, &http.Cookie{Name: session.CookieName, Value: secret}); rec.Code != http.StatusBadRequest {
		t.Errorf("a finish that is no registration: %d %s", rec.Code, rec.Body)
	}
	if page := w.get(t, "/auth/mfa"); page.StatusCode != http.StatusBadRequest {
		t.Errorf("a page without a browser's holder: %d", page.StatusCode)
	}
	w.keys.down = true
	if page := w.get(t, "/auth/mfa", &http.Cookie{Name: session.CookieName, Value: secret}); page.StatusCode != http.StatusServiceUnavailable &&
		page.StatusCode != http.StatusInternalServerError {
		t.Errorf("a page with the store down: %d", page.StatusCode)
	}
}

func TestUnitCeremonyFailure(t *testing.T) {
	for err, want := range map[error]int{
		mfa.ErrNoMember:                     http.StatusForbidden,
		mfa.ErrAttestation:                  http.StatusUnprocessableEntity,
		mfa.ErrNoRelyingParty:               http.StatusUnprocessableEntity,
		kernel.ErrUnavailable:               http.StatusServiceUnavailable,
		errors.New("boom"):                  http.StatusInternalServerError,
		sso.ErrDeactivated:                  http.StatusForbidden,
		problem.Forbidden.Error("as it is"): http.StatusForbidden,
	} {
		rec := httptest.NewRecorder()
		ceremonyFailure(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil), err)
		if rec.Code != want {
			t.Errorf("%v: %d, want %d", err, rec.Code, want)
		}
	}
}

func TestUnitMFAError(t *testing.T) {
	for err, want := range map[error]int{
		orgadmin.ErrForbidden: http.StatusForbidden,
		mfa.ErrReauthenticate: http.StatusForbidden,
		mfa.ErrNoMember:       http.StatusForbidden,
		port.ErrNotFound:      http.StatusNotFound,
		mfa.ErrNoSSO:          http.StatusUnprocessableEntity,
		mfa.ErrLastKey:        http.StatusUnprocessableEntity,
		mfa.ErrNoRelyingParty: http.StatusUnprocessableEntity,
	} {
		pe, ok := errors.AsType[*problem.Error](mfaError(err))
		if !ok || pe.Problem.Status != want {
			t.Errorf("%v = %+v", err, pe)
		}
	}
	if err := mfaError(errDown); !errors.Is(err, errDown) {
		t.Errorf("another error = %v", err)
	}
	p := kernel.Principal{MemberID: kernel.NewMemberID()}
	views := keyViews(p, []mfa.Key{{MemberID: p.MemberID, Name: "a", CreatedAt: t0}, {MemberID: kernel.NewMemberID()}})
	if !views[0].CurrentOwner || views[1].CurrentOwner || views[0].CreatedAt != int32(t0.Unix()) {
		t.Errorf("views %+v", views)
	}
}

func TestUnitOrganizationPatch(t *testing.T) {
	u, err := organizationPatch(map[string]any{"name": "Acme", "sessionMaxAge": float64(3600), "sessionIdleTimeout": nil})
	if err != nil || *u.Name != "Acme" || u.SessionMaxAge != (orgadmin.SessionLimit{Set: true, Value: time.Hour}) ||
		u.SessionIdle != (orgadmin.SessionLimit{Set: true}) {
		t.Errorf("a patch = %+v, %v", u, err)
	}
	if u, err := organizationPatch(nil); err != nil || u.Name != nil || u.SessionMaxAge.Set || u.SessionIdle.Set {
		t.Errorf("an empty patch = %+v, %v", u, err)
	}
	for name, v := range map[string]any{"a fraction": 1.5, "zero": float64(0), "negative": float64(-1), "text": "1"} {
		if _, err := organizationPatch(map[string]any{"sessionIdleTimeout": v}); !errors.Is(err, organization.ErrInvalid) {
			t.Errorf("%s = %v", name, err)
		}
	}
}
