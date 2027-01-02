package gcpfake_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/federationtest"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp/gcpfake"
)

const (
	providerName = "projects/123456789012/locations/global/workloadIdentityPools/infraweave/providers/acme"
	pool         = "//iam.googleapis.com/projects/123456789012/locations/global/workloadIdentityPools/infraweave"
	account      = "deploy@acme-prod.iam.gserviceaccount.com"
)

type fixture struct {
	fake   *gcpfake.Fake
	issuer *federationtest.Issuer
	url    string
}

func setup(t *testing.T, condition string) *fixture {
	t.Helper()
	is := federationtest.NewIssuer()
	t.Cleanup(is.Close)
	f := gcpfake.New(gcpfake.Options{})
	f.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	err := f.AddProvider(gcpfake.Provider{
		Name: providerName,
		AttributeMapping: map[string]string{
			"google.subject": "assertion.sub", "attribute.spacePath": "assertion.spacePath",
			"attribute.caller": "assertion.callerId", "attribute.scope": "assertion.scope",
		},
		AttributeCondition: condition,
		OIDC:               gcpfake.OIDC{IssuerURI: is.URL, AllowedAudiences: []string{"infraweave.test/acme"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.AddServiceAccount(account, gcpfake.Policy{Bindings: []gcpfake.Binding{
		{Role: "roles/iam.serviceAccountTokenCreator", Members: []string{pool + "/*"}},
		{Role: "roles/iam.workloadIdentityUser", Members: []string{
			"principalSet:" + pool + "/attribute.caller/infra",
			"principal:" + pool + "/subject/release",
		}},
	}})
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &fixture{fake: f, issuer: is, url: srv.URL}
}

func (x *fixture) token(claims map[string]any) string {
	base := map[string]any{
		"sub": "space:legacy:stack:infra", "aud": "infraweave.test/acme", "spacePath": "/acme/legacy",
		"callerId": "infra", "scope": "write", "runId": "01RUN",
	}
	for k, v := range claims {
		base[k] = v
	}
	return x.issuer.Sign(x.issuer.Token(base))
}

// credentials are Google's external account credentials over the token
// in a file, as a run's credential configuration names them, asking for
// scopes, or for cloud-platform without any.
func (x *fixture) credentials(t *testing.T, token string, scopes ...string) oauth2.TokenSource {
	t.Helper()
	file := filepath.Join(t.TempDir(), "infraweave.oidc")
	if err := os.WriteFile(file, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal(map[string]any{
		"type": "external_account", "audience": "//iam.googleapis.com/" + providerName,
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt", "token_url": x.url + "/v1/token",
		"service_account_impersonation_url": x.url + "/v1/projects/-/serviceAccounts/" + account + ":generateAccessToken",
		"credential_source":                 map[string]any{"file": file},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(scopes) == 0 {
		scopes = []string{"https://www.googleapis.com/auth/cloud-platform"}
	}
	creds, err := google.CredentialsFromJSONWithType(t.Context(), config, google.ExternalAccount, scopes...)
	if err != nil {
		t.Fatal(err)
	}
	return creds.TokenSource
}

func TestUnitExchangeAndImpersonate(t *testing.T) {
	x := setup(t, "attribute.spacePath.startsWith('/acme/legacy') && attribute.scope == 'write'")
	tok, err := x.credentials(t, x.token(nil)).Token()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tok.AccessToken, "ya29.sa-") {
		t.Fatalf("token = %s", tok.AccessToken)
	}
	calls := x.fake.Calls()
	if len(calls) != 2 || calls[0].Action != "token" || calls[1].Action != "generateAccessToken" {
		t.Fatalf("calls = %+v", calls)
	}
	for _, c := range calls {
		if c.Status != http.StatusOK || !c.Verified || c.Provider != providerName || c.Subject != "space:legacy:stack:infra" ||
			c.Attributes["spacePath"] != "/acme/legacy" || c.Claims.String("runId") != "01RUN" {
			t.Fatalf("call = %+v", c)
		}
	}
	if calls[1].ServiceAccount != account {
		t.Fatalf("impersonated %s", calls[1].ServiceAccount)
	}
	// A descendant space starts with the space's path, and the principal
	// binding admits a subject whatever its attributes.
	if _, err := x.credentials(t, x.token(map[string]any{"spacePath": "/acme/legacy/team-01"})).Token(); err != nil {
		t.Fatal(err)
	}
	if _, err := x.credentials(t, x.token(map[string]any{"sub": "release", "callerId": "release"})).Token(); err != nil {
		t.Fatal(err)
	}
}

func TestUnitExchangeRefused(t *testing.T) {
	x := setup(t, "attribute.spacePath.startsWith('/acme/legacy') && attribute.scope == 'write'")
	other := federationtest.NewIssuer()
	t.Cleanup(other.Close)
	for _, c := range []struct {
		name, token, want string
		verified          bool
	}{
		{"another space", x.token(map[string]any{"spacePath": "/acme/elsewhere"}), "rejected by the attribute condition", true},
		{"a read scope", x.token(map[string]any{"scope": "read"}), "rejected by the attribute condition", true},
		{"another audience", x.token(map[string]any{"aud": "infraweave.test/acme-dev"}), "does not match the expected audience", true},
		{"an expired token", x.token(map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}), "has expired", false},
		{"a long subject", x.token(map[string]any{"sub": strings.Repeat("s", 128)}), "exceeds the 127 bytes limit", true},
		{"an unmapped claim", x.token(map[string]any{"scope": nil}), "attribute.scope is not a non-empty string", true},
		{"another issuer", other.Sign(other.Token(map[string]any{"sub": "s"})), "does not match the expected ones", false},
		{"another key", federationtest.SignWith(federationtest.NewKey(), x.issuer.Token(map[string]any{"sub": "s"})), "Invalid JWT signature", false},
		{"not a JWT", "opaque", "not a valid JWT", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			x.fake.Reset()
			_, err := x.credentials(t, c.token).Token()
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), c.token) {
				t.Fatalf("Token = %v", err)
			}
			calls := x.fake.Calls()
			if len(calls) != 1 || calls[0].Status != http.StatusBadRequest || calls[0].Verified != c.verified ||
				!strings.Contains(calls[0].Error, c.want) {
				t.Fatalf("calls = %+v", calls)
			}
		})
	}
	// 127 bytes is the most google.subject holds.
	if _, err := x.credentials(t, x.token(map[string]any{"sub": strings.Repeat("s", 127)})).Token(); err != nil {
		t.Fatal(err)
	}
}

func TestUnitImpersonationRefused(t *testing.T) {
	x := setup(t, "")
	if _, err := x.credentials(t, x.token(map[string]any{"callerId": "other"})).Token(); err == nil ||
		!strings.Contains(err.Error(), "PERMISSION_DENIED") {
		t.Fatalf("an unbound caller = %v", err)
	}
	post := func(path, bearer string) int {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, x.url+path, strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+bearer)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if s := post("/v1/projects/-/serviceAccounts/"+account+":generateAccessToken", "forged"); s != http.StatusUnauthorized {
		t.Fatalf("a forged token: %d", s)
	}
	sts := exchange(t, x, url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:token-exchange"}, "audience": {"//iam.googleapis.com/" + providerName},
		"subject_token_type": {"urn:ietf:params:oauth:token-type:id_token"}, "subject_token": {x.token(nil)},
	})
	bearer, _ := sts["access_token"].(string)
	if s := post("/v1/projects/-/serviceAccounts/ghost@x.iam.gserviceaccount.com:generateAccessToken", bearer); s != http.StatusNotFound {
		t.Fatalf("an unknown account: %d", s)
	}
}

// exchange posts a token exchange as JSON and answers the answer's body.
func exchange(t *testing.T, x *fixture, in url.Values) map[string]any {
	t.Helper()
	body := map[string]string{}
	for k := range in {
		body[k] = in.Get(k)
	}
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, x.url+"/v1/token", strings.NewReader(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // a test's read
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	out["status"] = resp.StatusCode
	return out
}

func TestUnitExchangeRequests(t *testing.T) {
	x := setup(t, "")
	good := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:token-exchange"}, "audience": {"//iam.googleapis.com/" + providerName},
		"subject_token_type": {"urn:ietf:params:oauth:token-type:jwt"}, "subject_token": {x.token(nil)},
	}
	with := func(k, v string) url.Values {
		out := url.Values{}
		for key := range good {
			out.Set(key, good.Get(key))
		}
		out.Set(k, v)
		return out
	}
	for _, c := range []struct {
		in    url.Values
		error string
	}{
		{good, ""},
		{with("grant_type", "client_credentials"), "unsupported_grant_type"},
		{with("subject_token_type", "urn:ietf:params:oauth:token-type:saml2"), "invalid_request"},
		{with("audience", "//iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/p/providers/none"), "invalid_target"},
	} {
		out := exchange(t, x, c.in)
		if out["error"] != nilIfEmpty(c.error) {
			t.Errorf("%v: %v", c.in.Get(c.error), out)
		}
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, x.url+"/v1/token", strings.NewReader(`{`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a body that is not JSON: %d", resp.StatusCode)
	}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func TestUnitClock(t *testing.T) {
	x := setup(t, "")
	tok := x.token(nil)
	x.fake.SetClock(func() time.Time { return time.Now().Add(2 * time.Hour) })
	if _, err := x.credentials(t, tok).Token(); err == nil || !strings.Contains(err.Error(), "has expired") {
		t.Fatalf("two hours on = %v", err)
	}
}

func TestUnitUndiscoverableIssuer(t *testing.T) {
	f := gcpfake.New(gcpfake.Options{})
	if err := f.AddProvider(gcpfake.Provider{
		Name: providerName, AttributeMapping: map[string]string{"google.subject": "assertion.sub"},
		OIDC: gcpfake.OIDC{IssuerURI: "http://127.0.0.1:1", AllowedAudiences: []string{"a"}},
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	x := &fixture{fake: f, url: srv.URL}
	raw := federationtest.SignWith(federationtest.NewKey(), map[string]any{"iss": "http://127.0.0.1:1", "sub": "s"})
	if _, err := x.credentials(t, raw).Token(); err == nil || !strings.Contains(err.Error(), "could not be retrieved") {
		t.Fatalf("Token = %v", err)
	}
}

func TestUnitProviderRefused(t *testing.T) {
	f := gcpfake.New(gcpfake.Options{})
	sub := map[string]string{"google.subject": "assertion.sub"}
	for _, p := range []gcpfake.Provider{
		{Name: "projects/1/providers/x", AttributeMapping: sub},
		{Name: providerName, AttributeMapping: map[string]string{"attribute.a": "assertion.a"}},
		{Name: providerName, AttributeMapping: map[string]string{"google.subject": "assertion.sub", "other.a": "assertion.a"}},
		{Name: providerName, AttributeMapping: map[string]string{"google.subject": "assertion.sub +"}},
		{Name: providerName, AttributeMapping: sub, AttributeCondition: "attribute.a ==="},
	} {
		if err := f.AddProvider(p); !errors.Is(err, gcpfake.ErrProvider) {
			t.Errorf("AddProvider(%+v) = %v", p, err)
		}
	}
}

func TestUnitFaults(t *testing.T) {
	x := setup(t, "")
	for _, c := range []struct {
		fault gcpfake.Fault
		want  string
	}{
		{gcpfake.FaultServerError, "500"},
		{gcpfake.FaultThrottle, "429"},
		{gcpfake.FaultMalformed, "oauth2"},
	} {
		x.fake.FailNext(c.fault, 1)
		if _, err := x.credentials(t, x.token(nil)).Token(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("fault %d: %v", c.fault, err)
		}
	}
	x.fake.FailNext(gcpfake.FaultTimeout, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, x.url+"/v1/token", strings.NewReader("grant_type=x"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if resp, err := http.DefaultClient.Do(req); !errors.Is(err, context.DeadlineExceeded) {
		if resp != nil {
			_ = resp.Body.Close()
		}
		t.Fatalf("a timeout answered: %v", err)
	}
	x.fake.Reset()
	if calls := x.fake.Calls(); len(calls) != 0 {
		t.Fatalf("Reset kept %d calls", len(calls))
	}
}
