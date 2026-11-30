package entrafake_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/internal/federationtest"
)

const jwtBearer = "urn:ietf:params:oauth:client-assertion-type:jwt-bearer"

// federatedFixture is the fake with the application "deploy", whose
// federated credentials each admit one run type and scope of the stack
// infra, for acme's audience.
func federatedFixture(t *testing.T) (*fixture, *federationtest.Issuer) {
	t.Helper()
	f := start(t)
	is := federationtest.NewIssuer()
	t.Cleanup(is.Close)
	f.fake.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	f.fake.AddSecret(tenant, "deploy", "kept")
	f.fake.AddFederatedCredentials(tenant, "deploy",
		entrafake.FederatedCredential{Name: "tracked-read", Issuer: is.URL, Subject: "stack:infra:TRACKED:read", Audiences: []string{"infraweave.test/acme"}},
		entrafake.FederatedCredential{Name: "tracked-write", Issuer: is.URL, Subject: "stack:infra:TRACKED:write", Audiences: []string{"infraweave.test/acme"}},
	)
	f.fake.AddFederatedCredentials(tenant, "deploy",
		entrafake.FederatedCredential{Name: "dev-read", Issuer: is.URL, Subject: "stack:infra:TRACKED:read", Audiences: []string{"infraweave.test/acme-dev"}})
	return f, is
}

func assertionGrant(assertion string) url.Values {
	return url.Values{
		"grant_type": {"client_credentials"}, "client_id": {"deploy"}, "scope": {"https://management.azure.com/.default"},
		"client_assertion_type": {jwtBearer}, "client_assertion": {assertion},
	}
}

func TestUnitFederatedCredentials(t *testing.T) {
	f, is := federatedFixture(t)
	for _, c := range []struct {
		sub, aud, want string
	}{
		{"stack:infra:TRACKED:read", "infraweave.test/acme", "tracked-read"},
		{"stack:infra:TRACKED:write", "infraweave.test/acme", "tracked-write"},
		{"stack:infra:TRACKED:read", "infraweave.test/acme-dev", "dev-read"},
	} {
		f.fake.Reset()
		status, body := f.token(t, assertionGrant(is.Sign(is.Token(map[string]any{"sub": c.sub, "aud": c.aud, "runId": "01RUN"}))))
		if status != http.StatusOK || body["access_token"] == "" {
			t.Fatalf("%s %s: %d %v", c.sub, c.aud, status, body)
		}
		calls := f.fake.Calls()
		if len(calls) != 1 || calls[0].Credential != c.want || !calls[0].Verified || calls[0].Client != "deploy" ||
			calls[0].Grant != entrafake.GrantAssertion || calls[0].Claims.String("runId") != "01RUN" {
			t.Fatalf("calls = %+v", calls)
		}
	}
	// The client's secret still authenticates it.
	if status, _ := f.token(t, url.Values{"grant_type": {"client_credentials"}, "client_id": {"deploy"}, "client_secret": {"kept"}}); status != http.StatusOK {
		t.Fatalf("the secret: %d", status)
	}
}

func TestUnitFederatedRefusals(t *testing.T) {
	f, is := federatedFixture(t)
	other := federationtest.NewIssuer()
	t.Cleanup(other.Close)
	good := map[string]any{"sub": "stack:infra:TRACKED:read", "aud": "infraweave.test/acme"}
	with := func(k string, v any) map[string]any {
		out := map[string]any{"runId": "01RUN"}
		for key, val := range good {
			out[key] = val
		}
		out[k] = v
		return out
	}
	for _, c := range []struct {
		name, assertion, aadsts string
		verified                bool
	}{
		{"another subject", is.Sign(is.Token(with("sub", "stack:infra:PROPOSED:read"))), "AADSTS700213", true},
		{"another audience", is.Sign(is.Token(with("aud", "infraweave.test/other"))), "AADSTS700212", true},
		{"another issuer", other.Sign(other.Token(with("sub", "stack:infra:TRACKED:read"))), "AADSTS700211", false},
		{"expired", is.Sign(is.Token(with("exp", time.Now().Add(-time.Minute).Unix()))), "AADSTS700024", false},
		{"another key", federationtest.SignWith(federationtest.NewKey(), is.Token(with("sub", "stack:infra:TRACKED:read"))), "AADSTS700027", false},
		{"not a JWT", "opaque", "AADSTS50027", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f.fake.Reset()
			status, body := f.token(t, assertionGrant(c.assertion))
			desc, _ := body["error_description"].(string)
			if status != http.StatusUnauthorized || body["error"] != "invalid_client" || !strings.HasPrefix(desc, c.aadsts) {
				t.Fatalf("%d %v", status, body)
			}
			if strings.Contains(desc, c.assertion) {
				t.Fatal("the answer holds the assertion")
			}
			calls := f.fake.Calls()
			if len(calls) != 1 || calls[0].Verified != c.verified || calls[0].Credential != "" || calls[0].Error != desc {
				t.Fatalf("calls = %+v", calls)
			}
			if c.assertion != "opaque" && calls[0].Claims.String("runId") != "01RUN" {
				t.Fatalf("the refusal is not attributed: %+v", calls[0])
			}
		})
	}
}

func TestUnitFederatedClockAndIssuer(t *testing.T) {
	f, is := federatedFixture(t)
	tok := is.Sign(is.Token(map[string]any{"sub": "stack:infra:TRACKED:read", "aud": "infraweave.test/acme"}))
	f.fake.SetClock(func() time.Time { return time.Now().Add(2 * time.Hour) })
	if _, body := f.token(t, assertionGrant(tok)); !strings.HasPrefix(body["error_description"].(string), "AADSTS700024") {
		t.Fatalf("two hours on: %v", body)
	}
	f.fake.SetClock(time.Now)
	f.fake.AddFederatedCredentials(tenant, "gone", entrafake.FederatedCredential{
		Name: "gone", Issuer: "http://127.0.0.1:1", Subject: "s", Audiences: []string{"a"},
	})
	form := assertionGrant(federationtest.SignWith(federationtest.NewKey(), map[string]any{"iss": "http://127.0.0.1:1", "sub": "s", "aud": "a"}))
	form.Set("client_id", "gone")
	if _, body := f.token(t, form); !strings.HasPrefix(body["error_description"].(string), "AADSTS50166") {
		t.Fatalf("an undiscoverable issuer: %v", body)
	}
}

func TestUnitTokenFaults(t *testing.T) {
	f := start(t)
	f.fake.AddSecret(tenant, "app", "secret")
	f.fake.RetryAfter(7)
	grant := url.Values{"grant_type": {"client_credentials"}, "client_id": {"app"}, "client_secret": {"secret"}}
	for _, c := range []struct {
		fault  entrafake.Fault
		status int
		error  string
	}{
		{entrafake.FaultServerError, http.StatusInternalServerError, "server_error"},
		{entrafake.FaultCommitted, http.StatusInternalServerError, "server_error"},
		{entrafake.FaultUnavailable, http.StatusServiceUnavailable, "temporarily_unavailable"},
		{entrafake.FaultThrottle, http.StatusTooManyRequests, "temporarily_unavailable"},
		{entrafake.FaultMalformed, http.StatusOK, ""},
	} {
		f.fake.FailTokens(c.fault, 1)
		status, body := f.token(t, grant)
		if status != c.status || (c.error != "" && body["error"] != c.error) || (c.error == "" && body != nil) {
			t.Errorf("fault %d: %d %v", c.fault, status, body)
		}
	}
	if status, _ := f.token(t, grant); status != http.StatusOK {
		t.Fatalf("after the faults: %d", status)
	}
	f.fake.FailTokens(entrafake.FaultTimeout, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.srv.URL+"/"+tenant+"/oauth2/v2.0/token", strings.NewReader(grant.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if resp, err := f.http.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatal("a timeout answered")
	}
	f.fake.FailTokens(entrafake.FaultThrottle, 3)
	f.fake.Reset()
	if status, _ := f.token(t, grant); status != http.StatusOK {
		t.Fatalf("Reset kept the token faults: %d", status)
	}
}

func TestUnitGraphMalformedAndTimeout(t *testing.T) {
	f := start(t)
	f.fake.AddSecret(tenant, "app", "secret")
	_, tok := f.token(t, url.Values{"grant_type": {"client_credentials"}, "client_id": {"app"}, "client_secret": {"secret"}})
	token, _ := tok["access_token"].(string)
	f.fake.FailNext(entrafake.FaultMalformed, 1)
	if status, body := f.do(t, http.MethodGet, "/v1.0/applications/x", token, ""); status != http.StatusOK || body != nil {
		t.Errorf("malformed: %d %v", status, body)
	}
	f.fake.FailNext(entrafake.FaultTimeout, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.srv.URL+"/v1.0/applications/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if resp, err := f.http.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatal("a timeout answered")
	}
}
