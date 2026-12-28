package onboard

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// The fake's credentials. Each secret holds "s3cret", which no error,
// step, journal record or evidence may carry.
var testSecrets = Secrets{
	OperatorID: "01JABCDEFGHJKMNPQRSTVWXYZ0", OperatorSecret: "operator-s3cret-value",
	BreakGlassPassword: "glass-s3cret-value", BreakGlassHash: "$pbkdf2-sha256$i=600000$c2FsdA$aGFzaA",
	ClientID: "infraweave-lab", ClientSecret: "client-s3cret-value",
	UserEmail: "test-user@example.com", UserPassword: "user-s3cret-value",
}

const (
	testOwner   = "iw-lab-0123456789abcdef0123456789abcdef"
	operatorJWT = "op-jwt"
	// keyJWTPrefix and a minted key's ID are the token its exchange answers.
	keyJWTPrefix    = "key-jwt-"
	sessionName     = "__Host-infraweave_session"
	requestName     = "__Host-infraweave_oidc"
	viewerLogin     = "oidc::test-user"
	otherLogin      = "oidc::other"
	authorizeCode   = "c0de"
	providerRequest = "req1"
	failureSecret   = "s3cret in a problem body"
	runSpaceParent  = AccountSlug
)

type fakeAccount struct {
	id, slug, org string
	claimed       bool
}

type fakeOrg struct {
	id, slug, provider string
	enabled            bool
	member, other      string
	tier               string
	// limits are the organization's granted limit values, by limit.
	limits map[string]int64
}

type fakeKey struct {
	account string
	body    map[string]any
}

type fakeSpace struct {
	account, parent string
	inherit         bool
	entities        int
}

// The routes of the kinds a gherkin feature scenario leaves behind, below
// /api/v1, as the fake's entities key them.
const (
	stacksRoute   = "stacks"
	contextsRoute = "contexts"
	azureRoute    = "azure-integrations"
	awsRoute      = "aws-integrations"
	vcsRoute      = "vcs-integrations"
	poolsRoute    = "worker-pools"
)

// vcsRoutes are the routes that delete a VCS integration, by provider.
var vcsRoutes = map[string]string{
	"GITHUB": "github-enterprise-integrations", "GITLAB": "gitlab-integrations", "BITBUCKET_CLOUD": "bitbucket-cloud-integrations",
	"BITBUCKET_DATACENTER": "bitbucket-datacenter-integrations", "AZURE_DEVOPS": "azure-dev-ops-repo-integrations",
}

// fakeEntity is a member of a kind that keeps its space from being
// deleted, provider a VCS integration's; refuse, when set, answers its
// deletion.
type fakeEntity struct {
	account, name, space, provider string
	refuse                         int
}

type session struct {
	org, kind, account string
}

type pending struct{ org, purpose string }

type seen struct {
	host, method, path, origin, idempotency string
}

// fake is the platform and its identity provider over TLS, checking what
// the server and Dex check: the operator token, the Origin of every
// cookie write, the session each step needs, the provider's password form
// and the state that returns through the callback.
type fake struct {
	t        *testing.T
	mu       sync.Mutex
	platform *httptest.Server
	provider *httptest.Server

	orgs     map[string]*fakeOrg
	accounts map[string]*fakeAccount // by slug, which is unique across the installation
	keys     map[string]*fakeKey
	spaces   map[string]*fakeSpace  // by account/slug
	entities map[string]*fakeEntity // by route/id
	sessions map[string]*session
	pending  map[string]pending
	seq      int

	requests []seen
	// fail answers each "METHOD path" it holds with that status.
	fail map[string]int
	// accountID, when set, is what /id answers instead of the account's.
	accountID string
	// noForm answers the provider's login page without a form.
	noForm bool
	// callback, when set, is where the provider returns instead of the
	// platform's callback.
	callback  string
	authorize url.Values
	// preclaimed creates each organization's first account claimed.
	preclaimed bool
	// billing is the platform's billing switch.
	billing bool
}

func newFake(t *testing.T) *fake {
	t.Helper()
	f := &fake{
		t: t, orgs: map[string]*fakeOrg{}, accounts: map[string]*fakeAccount{}, keys: map[string]*fakeKey{},
		spaces: map[string]*fakeSpace{}, entities: map[string]*fakeEntity{}, sessions: map[string]*session{}, pending: map[string]pending{},
		fail: map[string]int{},
	}
	f.platform = tlsServer(t, f.platformRoutes())
	f.provider = tlsServer(t, f.providerRoutes())
	return f
}

// tlsServer serves h over TLS, without logging the handshakes a client
// that refuses its certificate fails.
func tlsServer(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	s := httptest.NewUnstartedServer(h)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

// config is a Config that trusts the fake.
func (f *fake) config() Config {
	pool := x509.NewCertPool()
	pool.AddCert(f.platform.Certificate())
	pool.AddCert(f.provider.Certificate())
	instant := clock{now: time.Now, sleep: func(ctx context.Context, _ time.Duration) error { return ctx.Err() }}
	return Config{Platform: Platform{PublicURL: f.platform.URL, Issuer: f.provider.URL}, Secrets: testSecrets, RootCAs: pool, clock: instant}
}

func (f *fake) next(prefix string) string {
	f.seq++
	return prefix + strconv.Itoa(f.seq)
}

// ulidOf is a ULID unique to prefix and n; prefix is in the ULID alphabet.
func ulidOf(prefix string, n int) string {
	return fmt.Sprintf("01J%s%0*d", prefix, 23-len(prefix), n)
}

func (f *fake) answer(w http.ResponseWriter, status int, body any) {
	if body != nil {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}

func (f *fake) problem(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"detail": failureSecret + " " + testSecrets.OperatorSecret})
}

func (f *fake) setSession(w http.ResponseWriter, s *session) {
	id := f.next("session")
	f.sessions[id] = s
	http.SetCookie(w, &http.Cookie{Name: sessionName, Value: id, Path: "/", Secure: true})
}

func (f *fake) session(r *http.Request) *session {
	if id, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "+keyJWTPrefix); ok {
		if k := f.keys[id]; k != nil {
			return &session{kind: "account", account: k.account}
		}
	}
	c, err := r.Cookie(sessionName)
	if err != nil {
		return nil
	}
	return f.sessions[c.Value]
}

// middleware records each request and answers the injected failures.
func (f *fake) middleware(host string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.requests = append(f.requests, seen{
				host: host, method: r.Method, path: r.URL.Path, origin: r.Header.Get("Origin"),
				idempotency: r.Header.Get("Idempotency-Key"),
			})
			if status, ok := f.fail[r.Method+" "+r.URL.Path]; ok {
				f.problem(w, status)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func decodeBody(r *http.Request, out any) bool {
	return json.NewDecoder(r.Body).Decode(out) == nil
}

func (f *fake) writeOrigin(r *http.Request) bool { return r.Header.Get("Origin") == f.platform.URL }

func (f *fake) operator(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer "+operatorJWT
}

func (f *fake) platformRoutes() http.Handler {
	r := chi.NewRouter()
	r.Use(f.middleware("platform"))
	r.Get("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		f.answer(w, http.StatusOK, map[string]string{"issuer": f.platform.URL})
	})
	r.Post("/api/v1/auth/token", f.token)
	r.Route("/operator/v1/organizations", func(r chi.Router) {
		r.Post("/", f.organizationCreate)
		r.Get("/{org}", f.organizationRead)
		r.Delete("/{org}", f.organizationDelete)
		r.Put("/{org}/tier", f.tierSet)
		r.Put("/{org}/grants/limits/{limit}", f.limitGrant)
		r.Delete("/{org}/grants/limits/{limit}", f.limitRevoke)
	})
	r.Put("/operator/v1/billing", f.billingSet)
	r.Post("/admin-login/{org}", f.breakGlass)
	r.Get("/auth/login/{org}/{provider}", f.signInStart)
	r.Get("/auth/oidc/callback", f.signInCallback)
	r.Route("/api/v1", func(r chi.Router) {
		r.Post("/oidc", f.oidcCreate)
		r.Get("/organization/identity-providers", f.providers)
		r.Get("/viewer", f.viewer)
		r.Get("/organization/members", f.members)
		r.Post("/organization/accounts", f.accountCreate)
		r.Post("/organization/accounts/{account}/claim", f.claim)
		r.Get("/auth/accounts", f.authAccounts)
		r.Post("/auth/session/account", f.accountSession)
		r.Get("/id", f.id)
		r.Get("/spaces", f.spaceList)
		r.Post("/spaces", f.spaceCreate)
		r.Get("/spaces/{space}", f.spaceRead)
		r.Delete("/spaces/{space}", f.spaceDelete)
		r.Post("/api-keys", f.keyCreate)
		r.Get("/api-keys/{key}", f.keyRead)
		r.Delete("/api-keys/{key}", f.keyDelete)
		for _, k := range leftoverKinds {
			route := k.collection
			if k.whole != nil {
				r.Post("/"+route+"/search", f.entitySearch(route))
			} else {
				r.Get("/"+route, f.entityList(route))
			}
			r.Get("/"+route+"/{id}", f.entityRead(route))
			r.Delete("/"+route+"/{id}", f.entityDelete(route))
		}
		for _, route := range vcsRoutes {
			r.Delete("/"+route+"/{id}", f.entityDelete(vcsRoute))
		}
	})
	return r
}

func (f *fake) token(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	if !decodeBody(r, &body) {
		f.answer(w, http.StatusUnauthorized, map[string]string{"code": "unauthorized"})
		return
	}
	if k := f.keys[body["id"]]; k != nil && body["secret"] == "iwk_key-s3cret-"+body["id"] {
		f.answer(w, http.StatusOK, map[string]string{"jwt": keyJWTPrefix + body["id"]})
		return
	}
	if body["id"] != testSecrets.OperatorID || body["secret"] != testSecrets.OperatorSecret {
		f.answer(w, http.StatusUnauthorized, map[string]string{"code": "unauthorized"})
		return
	}
	f.answer(w, http.StatusOK, map[string]string{"jwt": operatorJWT})
}

func (f *fake) organizationCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Slug, Name string
		Account    struct{ Slug, Name string }
		BreakGlass struct {
			Login        string `json:"login"`
			PasswordHash string `json:"passwordHash"`
		} `json:"breakGlass"`
	}
	if !f.operator(r) {
		f.answer(w, http.StatusUnauthorized, nil)
		return
	}
	if !decodeBody(r, &body) || body.BreakGlass.Login != BreakGlassLogin || body.BreakGlass.PasswordHash != testSecrets.BreakGlassHash {
		f.answer(w, http.StatusUnprocessableEntity, nil)
		return
	}
	if f.orgs[body.Slug] != nil || f.accounts[body.Account.Slug] != nil {
		f.answer(w, http.StatusConflict, nil)
		return
	}
	f.seq++
	org := &fakeOrg{id: ulidOf("GRG", f.seq), slug: body.Slug, member: ulidOf("MEMBER", f.seq), other: ulidOf("THR", f.seq)}
	f.orgs[body.Slug] = org
	f.addAccount(org, body.Account.Slug, f.preclaimed)
	f.answer(w, http.StatusCreated, map[string]any{"id": org.id, "slug": org.slug, "name": body.Name, "createdAt": 1, "accounts": []any{}})
}

// operatorWrite is the organization an operator write names, or nil
// after answering why it is refused.
func (f *fake) operatorWrite(w http.ResponseWriter, r *http.Request) *fakeOrg {
	org := f.orgs[chi.URLParam(r, "org")]
	switch {
	case !f.operator(r) || !f.writeOrigin(r):
		f.answer(w, http.StatusUnauthorized, nil)
		return nil
	case org == nil:
		f.answer(w, http.StatusNotFound, map[string]string{"code": "not-found"})
		return nil
	}
	return org
}

func (f *fake) tierSet(w http.ResponseWriter, r *http.Request) {
	org := f.operatorWrite(w, r)
	if org == nil {
		return
	}
	var body struct {
		Tier string `json:"tier"`
	}
	if !decodeBody(r, &body) || (body.Tier != EntitledTier && body.Tier != BusinessTier) {
		f.answer(w, http.StatusUnprocessableEntity, nil)
		return
	}
	org.tier = body.Tier
	f.answer(w, http.StatusOK, map[string]any{"organization": org.slug, "tier": org.tier})
}

func (f *fake) billingSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled *bool `json:"enabled"`
	}
	if !f.operator(r) || !f.writeOrigin(r) {
		f.answer(w, http.StatusUnauthorized, nil)
		return
	}
	if !decodeBody(r, &body) || body.Enabled == nil {
		f.answer(w, http.StatusUnprocessableEntity, nil)
		return
	}
	f.billing = *body.Enabled
	f.answer(w, http.StatusOK, map[string]any{"enabled": f.billing})
}

func (f *fake) limitGrant(w http.ResponseWriter, r *http.Request) {
	org := f.operatorWrite(w, r)
	if org == nil {
		return
	}
	var body struct {
		Value *int64 `json:"value"`
	}
	if !decodeBody(r, &body) || body.Value == nil || chi.URLParam(r, "limit") != PrivateWorkersLimit {
		f.answer(w, http.StatusUnprocessableEntity, nil)
		return
	}
	if org.limits == nil {
		org.limits = map[string]int64{}
	}
	org.limits[chi.URLParam(r, "limit")] = *body.Value
	f.answer(w, http.StatusOK, map[string]any{"organization": org.slug, "tier": org.tier})
}

func (f *fake) limitRevoke(w http.ResponseWriter, r *http.Request) {
	org := f.operatorWrite(w, r)
	if org == nil {
		return
	}
	delete(org.limits, chi.URLParam(r, "limit"))
	f.answer(w, http.StatusOK, map[string]any{"organization": org.slug, "tier": org.tier})
}

// operatorCalls are the tier, billing and limit requests the platform
// received, as "METHOD path", in order.
func (f *fake) operatorCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var calls []string
	for _, req := range f.requests {
		if req.host == "platform" && req.method != http.MethodGet &&
			(strings.HasSuffix(req.path, "/tier") || req.path == "/operator/v1/billing" || strings.Contains(req.path, "/grants/")) {
			calls = append(calls, req.method+" "+req.path)
		}
	}
	return calls
}

func (f *fake) addAccount(org *fakeOrg, slug string, claimed bool) *fakeAccount {
	f.seq++
	a := &fakeAccount{id: ulidOf("ACC", f.seq), slug: slug, org: org.slug, claimed: claimed}
	f.accounts[slug] = a
	f.spaces[a.id+"/"+slug] = &fakeSpace{account: a.id}
	return a
}

func (f *fake) organizationRead(w http.ResponseWriter, r *http.Request) {
	org := f.orgs[chi.URLParam(r, "org")]
	switch {
	case !f.operator(r):
		f.answer(w, http.StatusUnauthorized, nil)
	case org == nil:
		f.answer(w, http.StatusNotFound, map[string]string{"code": "not-found"})
	default:
		f.answer(w, http.StatusOK, map[string]any{"id": org.id, "slug": org.slug})
	}
}

func (f *fake) organizationDelete(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "org")
	switch {
	case !f.operator(r) || !f.writeOrigin(r):
		f.answer(w, http.StatusUnauthorized, nil)
	case f.orgs[slug] == nil:
		f.answer(w, http.StatusNotFound, map[string]string{"code": "not-found"})
	default:
		delete(f.orgs, slug)
		for s, a := range f.accounts {
			if a.org == slug {
				delete(f.accounts, s)
				for id, k := range f.keys {
					if k.account == a.id {
						delete(f.keys, id)
					}
				}
				for id, e := range f.entities {
					if e.account == a.id {
						delete(f.entities, id)
					}
				}
			}
		}
		f.answer(w, http.StatusOK, map[string]string{"slug": slug})
	}
}

func (f *fake) breakGlass(w http.ResponseWriter, r *http.Request) {
	org := f.orgs[chi.URLParam(r, "org")]
	if org == nil || !f.writeOrigin(r) || r.ParseForm() != nil || r.PostForm.Get("login") != BreakGlassLogin ||
		r.PostForm.Get("password") != testSecrets.BreakGlassPassword {
		f.answer(w, http.StatusForbidden, nil)
		return
	}
	f.setSession(w, &session{org: org.slug, kind: "glass"})
	w.Header().Set("Location", "/")
	w.WriteHeader(http.StatusSeeOther)
}

func (f *fake) oidcCreate(w http.ResponseWriter, r *http.Request) {
	s := f.session(r)
	var body map[string]string
	if s == nil || s.kind != "glass" || !f.writeOrigin(r) || r.Header.Get("Idempotency-Key") == "" || !decodeBody(r, &body) ||
		body["identityProviderHost"] != f.provider.URL || body["clientId"] != testSecrets.ClientID ||
		body["clientCredentials"] != testSecrets.ClientSecret {
		f.answer(w, http.StatusForbidden, nil)
		return
	}
	f.seq++
	f.orgs[s.org].provider = ulidOf("PRV", f.seq)
	f.answer(w, http.StatusCreated, map[string]string{"identityProviderHost": f.provider.URL})
}

func (f *fake) providers(w http.ResponseWriter, r *http.Request) {
	s := f.session(r)
	if s == nil {
		f.answer(w, http.StatusUnauthorized, nil)
		return
	}
	items := []map[string]any{{"id": "01JSAML000000000000000000A", "kind": "SAML"}}
	if p := f.orgs[s.org].provider; p != "" {
		items = append(items, map[string]any{"id": p, "kind": "OIDC"})
	}
	f.answer(w, http.StatusOK, map[string]any{"items": items})
}

func (f *fake) signInStart(w http.ResponseWriter, r *http.Request) {
	org := f.orgs[chi.URLParam(r, "org")]
	purpose := r.URL.Query().Get("purpose")
	s := f.session(r)
	switch {
	case org == nil || org.provider != chi.URLParam(r, "provider"):
		f.answer(w, http.StatusNotFound, nil)
		return
	case purpose == "enable" && (s == nil || s.kind != "glass" || s.org != org.slug):
		f.answer(w, http.StatusForbidden, nil)
		return
	case purpose == "" && !org.enabled:
		f.answer(w, http.StatusForbidden, nil)
		return
	}
	state := f.next("st4te")
	f.pending[state] = pending{org: org.slug, purpose: purpose}
	redirect := f.callback
	if redirect == "" {
		redirect = f.platform.URL + "/auth/oidc/callback"
	}
	query := url.Values{
		"client_id": {testSecrets.ClientID}, "state": {state}, "redirect_uri": {redirect},
		"code_challenge": {"challenge"}, "code_challenge_method": {"S256"},
	}
	http.SetCookie(w, &http.Cookie{Name: requestName, Value: state, Path: "/", Secure: true})
	w.Header().Set("Location", f.provider.URL+"/auth?"+query.Encode())
	w.WriteHeader(http.StatusFound)
}

func (f *fake) signInCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c, err := r.Cookie(requestName)
	p, ok := f.pending[q.Get("state")]
	if err != nil || !ok || q.Get("code") != authorizeCode || c.Value != q.Get("state") {
		f.answer(w, http.StatusBadRequest, map[string]string{"code": "invalid-state"})
		return
	}
	delete(f.pending, q.Get("state"))
	if p.purpose == "enable" {
		f.orgs[p.org].enabled = true
	}
	f.setSession(w, &session{org: p.org, kind: "user"})
	w.Header().Set("Location", "/")
	w.WriteHeader(http.StatusSeeOther)
}

// user answers the session of a signed-in user, in an account or not.
func (f *fake) user(w http.ResponseWriter, r *http.Request) *session {
	s := f.session(r)
	if s == nil || (s.kind != "user" && s.kind != "account") || f.orgs[s.org] == nil {
		f.answer(w, http.StatusUnauthorized, nil)
		return nil
	}
	return s
}

// write answers the session of a signed-in user whose write carries the
// platform's Origin and an idempotency key.
func (f *fake) write(w http.ResponseWriter, r *http.Request, kind string) *session {
	s := f.session(r)
	if s == nil || s.kind != kind || !f.writeOrigin(r) || (r.Method == http.MethodPost && r.Header.Get("Idempotency-Key") == "") ||
		f.orgs[s.org] == nil {
		f.answer(w, http.StatusForbidden, nil)
		return nil
	}
	return s
}

func (f *fake) viewer(w http.ResponseWriter, r *http.Request) {
	if f.user(w, r) != nil {
		f.answer(w, http.StatusOK, map[string]string{"id": viewerLogin})
	}
}

func (f *fake) members(w http.ResponseWriter, r *http.Request) {
	s := f.session(r)
	if s == nil || s.kind != "user" {
		f.answer(w, http.StatusForbidden, nil)
		return
	}
	org := f.orgs[s.org]
	if r.URL.Query().Get("cursor") != "next" {
		f.answer(w, http.StatusOK, map[string]any{
			"items": []map[string]any{{"id": org.other, "login": otherLogin, "status": "ACTIVE"}}, "nextCursor": "next",
		})
		return
	}
	f.answer(w, http.StatusOK, map[string]any{"items": []map[string]any{{"id": org.member, "login": viewerLogin, "status": "ACTIVE"}}})
}

func (f *fake) claim(w http.ResponseWriter, r *http.Request) {
	s := f.write(w, r, "user")
	if s == nil {
		return
	}
	var body map[string]string
	a := f.accounts[chi.URLParam(r, "account")]
	switch {
	case !decodeBody(r, &body) || body["admin"] != f.orgs[s.org].member:
		f.answer(w, http.StatusForbidden, nil)
	case a == nil || a.org != s.org:
		f.answer(w, http.StatusNotFound, nil)
	case a.claimed:
		f.answer(w, http.StatusConflict, nil)
	default:
		a.claimed = true
		f.answer(w, http.StatusOK, map[string]any{"id": a.id, "slug": a.slug, "claimed": true})
	}
}

func (f *fake) accountCreate(w http.ResponseWriter, r *http.Request) {
	s := f.write(w, r, "user")
	if s == nil {
		return
	}
	var body map[string]string
	switch {
	case !decodeBody(r, &body) || body["admin"] != f.orgs[s.org].member:
		f.answer(w, http.StatusUnprocessableEntity, nil)
	case f.accounts[body["slug"]] != nil:
		f.answer(w, http.StatusConflict, nil)
	default:
		a := f.addAccount(f.orgs[s.org], body["slug"], true)
		f.answer(w, http.StatusCreated, map[string]any{"id": a.id, "slug": a.slug, "claimed": true})
	}
}

func (f *fake) authAccounts(w http.ResponseWriter, r *http.Request) {
	s := f.user(w, r)
	if s == nil {
		return
	}
	list := []map[string]string{}
	for _, a := range f.accounts {
		if a.org == s.org && a.claimed {
			list = append(list, map[string]string{"id": a.id, "slug": a.slug, "name": a.slug})
		}
	}
	f.answer(w, http.StatusOK, list)
}

func (f *fake) accountSession(w http.ResponseWriter, r *http.Request) {
	s := f.session(r)
	if s == nil || (s.kind != "user" && s.kind != "account") || !f.writeOrigin(r) {
		f.answer(w, http.StatusForbidden, nil)
		return
	}
	var body map[string]string
	if !decodeBody(r, &body) {
		f.answer(w, http.StatusUnprocessableEntity, nil)
		return
	}
	for _, a := range f.accounts {
		if a.id == body["account"] && a.org == s.org && a.claimed {
			f.setSession(w, &session{org: s.org, kind: "account", account: a.id})
			f.answer(w, http.StatusOK, map[string]string{"id": f.orgs[s.org].member})
			return
		}
	}
	f.answer(w, http.StatusForbidden, nil)
}

// inAccount answers the account session's account.
func (f *fake) inAccount(w http.ResponseWriter, r *http.Request) string {
	s := f.session(r)
	if s == nil || s.kind != "account" {
		f.answer(w, http.StatusForbidden, nil)
		return ""
	}
	// A search reads: it needs no idempotency key, and the Origin only with a
	// cookie.
	if strings.HasSuffix(r.URL.Path, "/search") && (r.Header.Get("Authorization") != "" || f.writeOrigin(r)) {
		return s.account
	}
	if r.Method != http.MethodGet && f.write(w, r, "account") == nil {
		return ""
	}
	return s.account
}

func (f *fake) id(w http.ResponseWriter, r *http.Request) {
	account := f.inAccount(w, r)
	if account == "" {
		return
	}
	if f.accountID != "" {
		account = f.accountID
	}
	f.answer(w, http.StatusOK, account)
}

func (f *fake) spaceList(w http.ResponseWriter, r *http.Request) {
	account := f.inAccount(w, r)
	if account == "" {
		return
	}
	items := []map[string]any{}
	for key, s := range f.spaces {
		if s.account != account {
			continue
		}
		item := map[string]any{"id": strings.TrimPrefix(key, account+"/"), "name": strings.TrimPrefix(key, account+"/")}
		if s.parent != "" {
			item["parentSpace"] = s.parent
		}
		items = append(items, item)
	}
	f.answer(w, http.StatusOK, map[string]any{"items": items})
}

func (f *fake) spaceCreate(w http.ResponseWriter, r *http.Request) {
	account := f.inAccount(w, r)
	if account == "" {
		return
	}
	var body struct {
		Name            string `json:"name"`
		ParentSpace     string `json:"parentSpace"`
		InheritEntities bool   `json:"inheritEntities"`
	}
	if !decodeBody(r, &body) || f.spaces[account+"/"+body.ParentSpace] == nil {
		f.answer(w, http.StatusUnprocessableEntity, nil)
		return
	}
	f.spaces[account+"/"+body.Name] = &fakeSpace{account: account, parent: body.ParentSpace, inherit: body.InheritEntities}
	f.answer(w, http.StatusCreated, map[string]any{"id": body.Name, "parentSpace": body.ParentSpace, "inheritEntities": body.InheritEntities})
}

func (f *fake) spaceRead(w http.ResponseWriter, r *http.Request) {
	account := f.inAccount(w, r)
	if account == "" {
		return
	}
	if f.spaces[account+"/"+chi.URLParam(r, "space")] == nil {
		f.answer(w, http.StatusNotFound, map[string]string{"code": "not-found"})
		return
	}
	f.answer(w, http.StatusOK, map[string]string{"id": chi.URLParam(r, "space")})
}

func (f *fake) spaceDelete(w http.ResponseWriter, r *http.Request) {
	account := f.inAccount(w, r)
	if account == "" {
		return
	}
	key := account + "/" + chi.URLParam(r, "space")
	switch s := f.spaces[key]; {
	case s == nil:
		f.answer(w, http.StatusNotFound, map[string]string{"code": "not-found"})
	case s.entities > 0 || f.parents(account, chi.URLParam(r, "space")):
		f.answer(w, http.StatusConflict, map[string]string{"code": "invalid-state"})
	case f.holds(account, chi.URLParam(r, "space")):
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": http.StatusUnprocessableEntity, "detail": spaceHeld})
	default:
		delete(f.spaces, key)
		f.answer(w, http.StatusOK, map[string]string{"id": chi.URLParam(r, "space")})
	}
}

// spaceHeld is the detail of the platform's refusal to delete a space
// that still holds a member of any kind.
const spaceHeld = "space still holds stacks, policies or worker pools"

// parents reports whether a space of account lies directly under space.
func (f *fake) parents(account, space string) bool {
	for _, s := range f.spaces {
		if s.account == account && s.parent == space {
			return true
		}
	}
	return false
}

// holds reports whether an entity of account sits in space.
func (f *fake) holds(account, space string) bool {
	for _, e := range f.entities {
		if e.account == account && e.space == space {
			return true
		}
	}
	return false
}

// addEntity puts a stack or integration named name into the account slug,
// in space, and returns its ID.
func (f *fake) addEntity(route, slug, name, space string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	id := ulidOf("NT", f.seq)
	f.entities[route+"/"+id] = &fakeEntity{account: f.accounts[slug].id, name: name, space: space}
	return id
}

// entityList answers the account's entities of route a page of one at a
// time, in ID order, so every listing follows a cursor.
func (f *fake) entityList(route string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		account := f.inAccount(w, r)
		if account == "" {
			return
		}
		var ids []string
		for key, e := range f.entities {
			if id, ok := strings.CutPrefix(key, route+"/"); ok && e.account == account {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		from, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
		page := map[string]any{"items": []map[string]any{}}
		if from < len(ids) {
			e := f.entities[route+"/"+ids[from]]
			item := map[string]any{"id": ids[from], "name": e.name, "space": e.space}
			if route == vcsRoute {
				item["space"], item["provider"] = map[string]string{"id": e.space}, e.provider
			}
			page["items"] = []map[string]any{item}
		}
		if from+1 < len(ids) {
			page["nextCursor"] = strconv.Itoa(from + 1)
		}
		f.answer(w, http.StatusOK, page)
	}
}

// entitySearch answers the IDs of the account's entities of route a page of
// one at a time, as entityList does the whole entities.
func (f *fake) entitySearch(route string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			After string `json:"after"`
		}
		account := f.inAccount(w, r)
		if account == "" || !decodeBody(r, &in) {
			return
		}
		var ids []string
		for key, e := range f.entities {
			if id, ok := strings.CutPrefix(key, route+"/"); ok && e.account == account && id > in.After {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		edges, info := []map[string]any{}, map[string]any{"endCursor": "", "hasNextPage": len(ids) > 1}
		if len(ids) > 0 {
			edges, info["endCursor"] = append(edges, map[string]any{"node": map[string]string{"id": ids[0]}}), ids[0]
		}
		f.answer(w, http.StatusOK, map[string]any{"edges": edges, "pageInfo": info})
	}
}

// entity answers the account's entity of route the request names, or nil
// after answering 404.
func (f *fake) entity(w http.ResponseWriter, r *http.Request, route, account string) *fakeEntity {
	e := f.entities[route+"/"+chi.URLParam(r, "id")]
	if e == nil || e.account != account {
		f.answer(w, http.StatusNotFound, map[string]string{"code": "not-found"})
		return nil
	}
	return e
}

func (f *fake) entityRead(route string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		account := f.inAccount(w, r)
		if account == "" {
			return
		}
		if e := f.entity(w, r, route, account); e != nil {
			f.answer(w, http.StatusOK, map[string]string{"id": chi.URLParam(r, "id"), "name": e.name, "space": e.space})
		}
	}
}

func (f *fake) entityDelete(route string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		account := f.inAccount(w, r)
		if account == "" {
			return
		}
		switch e := f.entity(w, r, route, account); {
		case e == nil:
		case e.refuse != 0:
			f.answer(w, e.refuse, map[string]string{"code": "invalid-state"})
		default:
			delete(f.entities, route+"/"+chi.URLParam(r, "id"))
			f.answer(w, http.StatusOK, map[string]string{"id": chi.URLParam(r, "id"), "name": e.name})
		}
	}
}

func (f *fake) keyCreate(w http.ResponseWriter, r *http.Request) {
	account := f.inAccount(w, r)
	if account == "" {
		return
	}
	var body map[string]any
	if !decodeBody(r, &body) {
		f.answer(w, http.StatusUnprocessableEntity, nil)
		return
	}
	f.seq++
	id := ulidOf("KEY", f.seq)
	f.keys[id] = &fakeKey{account: account, body: body}
	f.answer(w, http.StatusCreated, map[string]any{"id": id, "secret": "iwk_key-s3cret-" + id})
}

func (f *fake) keyRead(w http.ResponseWriter, r *http.Request) {
	account := f.inAccount(w, r)
	if account == "" {
		return
	}
	if k := f.keys[chi.URLParam(r, "key")]; k == nil || k.account != account {
		f.answer(w, http.StatusNotFound, map[string]string{"code": "not-found"})
		return
	}
	f.answer(w, http.StatusOK, map[string]string{"id": chi.URLParam(r, "key")})
}

func (f *fake) keyDelete(w http.ResponseWriter, r *http.Request) {
	account := f.inAccount(w, r)
	if account == "" {
		return
	}
	id := chi.URLParam(r, "key")
	if k := f.keys[id]; k == nil || k.account != account {
		f.answer(w, http.StatusNotFound, map[string]string{"code": "not-found"})
		return
	}
	delete(f.keys, id)
	f.answer(w, http.StatusOK, map[string]string{"id": id})
}

func (f *fake) providerRoutes() http.Handler {
	r := chi.NewRouter()
	r.Use(f.middleware("provider"))
	r.Get("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		f.answer(w, http.StatusOK, map[string]string{"issuer": f.provider.URL})
	})
	r.Get("/auth", func(w http.ResponseWriter, r *http.Request) {
		f.authorize = r.URL.Query()
		w.Header().Set("Location", "/auth/local/login?back=&state="+providerRequest)
		w.WriteHeader(http.StatusFound)
	})
	r.Get("/auth/local/login", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if f.noForm {
			_, _ = w.Write([]byte("<html>no form</html>"))
			return
		}
		_, _ = w.Write([]byte(`<html><form method="post" action="/auth/local/login?back=&amp;state=` + providerRequest + `">` +
			`<input name="login"/><input type="password" name="password"/><input type="hidden" name="req" value="` +
			providerRequest + `"></form><form action="/elsewhere"><input name="other"></form></html>`))
	})
	r.Post("/auth/local/login", func(w http.ResponseWriter, r *http.Request) {
		if r.ParseForm() != nil || r.PostForm.Get("login") != testSecrets.UserEmail ||
			r.PostForm.Get("password") != testSecrets.UserPassword || r.PostForm.Get("req") != providerRequest ||
			r.URL.Query().Get("state") != providerRequest {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>Invalid Email Address and password</html>"))
			return
		}
		w.Header().Set("Location", "/approval?req="+providerRequest)
		w.WriteHeader(http.StatusSeeOther)
	})
	r.Get("/approval", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", f.authorize.Get("redirect_uri")+"?code="+authorizeCode+"&state="+f.authorize.Get("state"))
		w.WriteHeader(http.StatusSeeOther)
	})
	return r
}
