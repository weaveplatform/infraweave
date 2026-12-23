package identityfake

import (
	"crypto/ecdsa"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	jose "github.com/go-jose/go-jose/v4"

	"github.com/weaveplatform/infraweave/internal/cloud/internal/federationtest"
)

// The platforms whose identity the fake serves, each the path its issuer
// lives under.
const (
	Azure      = "azure"
	GCP        = "gcp"
	Kubernetes = "kubernetes"
)

// ProjectedAudience is the audience the cluster projects a service
// account's token for, the one the Azure workload identity webhook asks.
const ProjectedAudience = "api://AzureADTokenExchange" //nolint:gosec // an audience, not a credential

// AzureTenant is the tenant of the managed identity, whose v2.0 issuer,
// https://login.microsoftonline.com/{tenant}/v2.0 in Entra ID, the
// fake's Azure issuer mirrors under its own URL.
const AzureTenant = "72f988bf-0000-4000-8000-2d7cd011db47"

// AzureClientID is the client ID of the managed identity, which its v2.0
// tokens carry as azp, the application that asked for the token.
const AzureClientID = "7a1c0de0-0000-4000-8000-0000c11e0001"

// issuerPath is platform's issuer under the fake's URL: Entra ID's v2.0
// form for Azure, gcp for Google Cloud, and kubernetes with a trailing
// slash for a cluster, as AKS writes its OIDC issuer.
func issuerPath(platform string) string {
	if platform == Azure {
		return "/azure/" + AzureTenant + "/v2.0"
	}
	if platform == Kubernetes {
		return "/" + Kubernetes + "/"
	}
	return "/" + platform
}

// tokenLifetime is how long an issued token is valid.
const tokenLifetime = time.Hour

// Call is a request for a token: the platform, the audience asked for,
// the answer's status and the token issued, empty unless it answered 200.
type Call struct {
	Platform string
	Audience string
	Status   int
	Token    string
}

// Fake is the identity endpoints of one host. Its zero value is not
// usable; New returns one.
type Fake struct {
	router chi.Router
	key    *ecdsa.PrivateKey

	// access is the access token the metadata server issues the default
	// service account.
	access string

	mu       sync.Mutex
	url      string
	header   string
	subjects map[string]string
	fail     map[string]int
	calls    []Call
	// inflight counts the requests still being answered, whose calls are
	// recorded after their answers are written; idle is signalled when it
	// reaches zero, so Calls and Reset never see a call land after them.
	inflight int
	idle     *sync.Cond
}

// New returns a fake whose managed identity is the object ID azure,
// whose token endpoint asks for the header header, and whose service
// account is the unique ID gcp.
func New(azure, header, gcp string) *Fake {
	f := &Fake{
		key: federationtest.NewKey(), header: header, access: "ya29.metadata-" + strings.ToLower(rand.Text()),
		subjects: map[string]string{Azure: azure, GCP: gcp}, fail: map[string]int{},
	}
	f.idle = sync.NewCond(&f.mu)
	r := chi.NewRouter()
	r.Use(f.track)
	for _, p := range []string{Azure, GCP, Kubernetes} {
		base := strings.TrimSuffix(issuerPath(p), "/")
		r.Get(base+"/.well-known/openid-configuration", f.discovery(p))
		r.Get(base+"/jwks", f.jwks)
	}
	r.Get("/azure/msi/token", f.managed)
	r.Get("/computeMetadata/v1/instance/service-accounts/default/identity", f.metadata)
	r.Get("/computeMetadata/v1/instance/service-accounts/default/token", f.accessToken)
	f.router = r
	return f
}

// Start serves the fake on a loopback port, which its issuers name; the
// caller closes the server.
func (f *Fake) Start() *httptest.Server {
	srv := httptest.NewServer(f)
	f.mu.Lock()
	f.url = srv.URL
	f.mu.Unlock()
	return srv
}

// ServeHTTP answers a request to an identity endpoint.
func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) { f.router.ServeHTTP(w, r) }

// Issuer is platform's issuer, the iss of its tokens.
func (f *Fake) Issuer(platform string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.url + issuerPath(platform)
}

// Subject is platform's identity, the sub of its tokens.
func (f *Fake) Subject(platform string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.subjects[platform]
}

// FailNext answers platform's next n token requests 500.
func (f *Fake) FailNext(platform string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[platform] = n
}

// Calls returns a copy of every token request answered since New or
// Reset, in arrival order.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settle()
	return slices.Clone(f.calls)
}

// Reset forgets the recorded calls and pending failures.
func (f *Fake) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settle()
	f.calls = nil
	clear(f.fail)
}

// track counts a request in flight until its handler, which records its
// call last, returns.
func (f *Fake) track(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.inflight++
		f.mu.Unlock()
		defer func() {
			f.mu.Lock()
			f.inflight--
			if f.inflight == 0 {
				f.idle.Broadcast()
			}
			f.mu.Unlock()
		}()
		next.ServeHTTP(w, r)
	})
}

// settle waits, holding f.mu, until no request is in flight.
func (f *Fake) settle() {
	for f.inflight > 0 {
		f.idle.Wait()
	}
}

func (f *Fake) discovery(platform string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		iss := f.Issuer(platform)
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer": iss, "jwks_uri": strings.TrimSuffix(iss, "/") + "/jwks", "response_types_supported": []string{"id_token"},
			"subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": []string{"ES256"},
		})
	}
}

func (f *Fake) jwks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
		Key: f.key.Public(), KeyID: "issuer", Algorithm: "ES256", Use: "sig",
	}}})
}

// Project issues a token of the Kubernetes service account subject,
// system:serviceaccount:<namespace>:<name>, for ProjectedAudience, as the
// cluster projects one into a Pod, and records it as a call. The caller
// writes it to the file the Pod mounts.
func (f *Fake) Project(subject string) string {
	f.mu.Lock()
	f.subjects[Kubernetes] = subject
	f.mu.Unlock()
	c := Call{Platform: Kubernetes, Audience: ProjectedAudience, Status: http.StatusOK}
	c.Token = f.sign(Kubernetes, time.Now(), "", map[string]any{
		"aud": []string{ProjectedAudience}, "jti": strings.ToLower(rand.Text()),
	})
	f.record(&c)
	return c.Token
}

// managed answers a managed identity token request as App Service does.
func (f *Fake) managed(w http.ResponseWriter, r *http.Request) {
	c := Call{Platform: Azure, Audience: r.URL.Query().Get("resource")}
	defer f.record(&c)
	switch {
	case r.Header.Get("X-IDENTITY-HEADER") != f.header || f.header == "":
		c.Status = writeJSON(w, http.StatusUnauthorized, map[string]any{
			"statusCode": http.StatusUnauthorized, "message": "No X-IDENTITY-HEADER, or the wrong one.",
		})
		return
	case r.URL.Query().Get("api-version") != "2019-08-01" || c.Audience == "":
		c.Status = writeJSON(w, http.StatusBadRequest, map[string]any{
			"statusCode": http.StatusBadRequest, "message": "api-version 2019-08-01 and a resource are required.",
		})
		return
	case f.failing(Azure):
		c.Status = writeJSON(w, http.StatusInternalServerError, map[string]any{
			"statusCode": http.StatusInternalServerError, "message": "The managed identity is unavailable.",
		})
		return
	}
	now := time.Now()
	sub := f.Subject(Azure)
	c.Token = f.sign(Azure, now, c.Audience, map[string]any{
		"oid": sub, "tid": AzureTenant, "azp": AzureClientID, "ver": "2.0",
	})
	c.Status = writeJSON(w, http.StatusOK, map[string]any{
		"access_token": c.Token, "expires_on": strconv.FormatInt(now.Add(tokenLifetime).Unix(), 10),
		"resource": c.Audience, "token_type": "Bearer", "client_id": r.URL.Query().Get("client_id"),
	})
}

// metadata answers an ID token request as Google's metadata server does.
func (f *Fake) metadata(w http.ResponseWriter, r *http.Request) {
	c := Call{Platform: GCP, Audience: r.URL.Query().Get("audience")}
	defer f.record(&c)
	w.Header().Set("Metadata-Flavor", "Google")
	switch {
	case r.Header.Get("Metadata-Flavor") != "Google":
		c.Status = http.StatusForbidden
		http.Error(w, "Missing Metadata-Flavor:Google header.", c.Status)
		return
	case c.Audience == "":
		c.Status = http.StatusBadRequest
		http.Error(w, "non-empty audience parameter required", c.Status)
		return
	case f.failing(GCP):
		c.Status = http.StatusInternalServerError
		http.Error(w, "The metadata server is unavailable.", c.Status)
		return
	}
	c.Token = f.sign(GCP, time.Now(), c.Audience, map[string]any{
		"azp": f.Subject(GCP), "email": "workers@example.iam.gserviceaccount.com", "email_verified": true,
	})
	w.Header().Set("Content-Type", "text/plain")
	c.Status = http.StatusOK
	_, _ = w.Write([]byte(c.Token)) // the client gone mid-answer is its own failure
}

// AccessToken is the access token the metadata server issues the
// default service account, the same for every request.
func (f *Fake) AccessToken() string { return f.access }

// accessToken answers an access token request as Google's metadata
// server does, recording the scopes asked for as the call's audience.
func (f *Fake) accessToken(w http.ResponseWriter, r *http.Request) {
	c := Call{Platform: GCP, Audience: r.URL.Query().Get("scopes")}
	defer f.record(&c)
	w.Header().Set("Metadata-Flavor", "Google")
	switch {
	case r.Header.Get("Metadata-Flavor") != "Google":
		c.Status = http.StatusForbidden
		http.Error(w, "Missing Metadata-Flavor:Google header.", c.Status)
		return
	case f.failing(GCP):
		c.Status = http.StatusInternalServerError
		http.Error(w, "The metadata server is unavailable.", c.Status)
		return
	}
	c.Token = f.access
	c.Status = writeJSON(w, http.StatusOK, map[string]any{
		"access_token": c.Token, "expires_in": int(tokenLifetime.Seconds()), "token_type": "Bearer",
	})
}

// failing takes one of platform's pending failures, reporting whether
// there was one.
func (f *Fake) failing(platform string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail[platform] == 0 {
		return false
	}
	f.fail[platform]--
	return true
}

// sign is a token of platform's identity for audience, issued at now,
// with extra's claims.
func (f *Fake) sign(platform string, now time.Time, audience string, extra map[string]any) string {
	claims := map[string]any{
		"iss": f.Issuer(platform), "sub": f.Subject(platform), "aud": audience,
		"iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(tokenLifetime).Unix(),
	}
	for k, v := range extra {
		claims[k] = v
	}
	return federationtest.SignWith(f.key, claims)
}

func (f *Fake) record(c *Call) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, *c)
}

func writeJSON(w http.ResponseWriter, status int, v any) int {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // the client gone mid-answer is its own failure
	return status
}
