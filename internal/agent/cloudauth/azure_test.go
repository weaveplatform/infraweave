package cloudauth

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/agent/workeridentity"
	"github.com/weaveplatform/infraweave/internal/cloud/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/identityfake"
)

// The customer's tenant, the integration's application in it, and the
// worker's identities: a managed identity's object ID and a service
// account's unique ID.
const (
	azTenant  = "9a9b9c9d-0000-1111-2222-333344445555"
	azClient  = "5a5b5c5d-6666-7777-8888-999900001111"
	objectID  = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	uniqueID  = "123456789012345678901"
	idHeader  = "identity-header"
	federated = "infraweave-worker"
)

// azureFixture is Entra ID, whose application azClient trusts the
// worker's managed identity and service account through federated
// credentials, and the worker's host, whose identity endpoints the
// worker's sources reach.
type azureFixture struct {
	entra *entrafake.Fake
	host  *identityfake.Fake
	x     *Exchanger
}

// The worker's host is one for the package's tests: MSAL caches a
// managed identity's tokens across credentials for the process, so a
// token the first test's host issued is what later tests present, and its
// issuer must still answer.
var (
	hostOnce sync.Once
	host     *identityfake.Fake
	hostURL  string
)

func sharedHost() (*identityfake.Fake, string) {
	hostOnce.Do(func() {
		host = identityfake.New(objectID, idHeader, uniqueID)
		hostURL = host.Start().URL
	})
	host.Reset()
	return host, hostURL
}

func newAzureFixture(t *testing.T, trusted ...entrafake.FederatedCredential) *azureFixture {
	t.Helper()
	host, hostURL := sharedHost()
	entra := entrafake.New()
	entra.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	entra.AddFederatedCredentials(azTenant, azClient, trusted...)
	srv := entra.Start()
	t.Cleanup(srv.Close)
	u, err := url.Parse(hostURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AZURE_AUTHORITY_HOST", srv.URL)
	t.Setenv("IDENTITY_ENDPOINT", hostURL+"/azure/msi/token")
	t.Setenv("IDENTITY_HEADER", idHeader)
	t.Setenv("GCE_METADATA_HOST", u.Host)
	for _, k := range []string{
		"AZURE_FEDERATED_TOKEN_FILE", "AZURE_CLIENT_ID", "IDENTITY_SERVER_THUMBPRINT",
		"MSI_ENDPOINT", "MSI_SECRET", "IMDS_ENDPOINT",
	} {
		t.Setenv(k, "")
	}
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: srv.Pool(), MinVersion: tls.VersionTLS12},
	}}
	return &azureFixture{entra: entra, host: host, x: NewExchanger(workeridentity.New(client), client)}
}

// issued reports whether tok is a token of the host's platform identity
// for TokenExchangeAudience. MSAL keeps a managed identity's token across
// the package's tests, so the token is read rather than found among the
// host's calls.
func (f *azureFixture) issued(platform, tok string) bool {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Iss string `json:"iss"`
		Sub string `json:"sub"`
		Aud string `json:"aud"`
	}
	if err != nil || json.Unmarshal(payload, &claims) != nil {
		return false
	}
	return claims.Iss == f.host.Issuer(platform) && claims.Sub == f.host.Subject(platform) &&
		claims.Aud == TokenExchangeAudience
}

func trusts(host *identityfake.Fake, platform string) entrafake.FederatedCredential {
	return entrafake.FederatedCredential{
		Name: federated + "-" + platform, Issuer: host.Issuer(platform), Subject: host.Subject(platform),
		Audiences: []string{TokenExchangeAudience},
	}
}

func exchange(provider wire.RunSpecIdentityProvider) wire.RunSpecAzureExchange {
	return wire.RunSpecAzureExchange{
		IntegrationId: "01INTEGRATION", Integration: "Deploy", TenantId: azTenant, ClientId: azClient,
		IdentityProvider: provider,
	}
}

func TestUnitAzureExchange(t *testing.T) {
	h, _ := sharedHost()
	f := newAzureFixture(t, trusts(h, identityfake.Azure), trusts(h, identityfake.GCP))
	for _, c := range []struct {
		provider wire.RunSpecIdentityProvider
		platform string
	}{
		{wire.AZUREMANAGEDIDENTITY, identityfake.Azure},
		{wire.GCPSERVICEACCOUNT, identityfake.GCP},
	} {
		f.entra.Reset()
		f.host.Reset()
		vars, err := f.x.Exchange(t.Context(), exchange(c.provider))
		if err != nil {
			t.Fatalf("%s: %v", c.provider, err)
		}
		if len(vars) != 1 || !f.issued(c.platform, vars[OIDCToken]) {
			t.Fatalf("%s: vars %v, issued %+v", c.provider, vars, f.host.Calls())
		}
		var matched bool
		for _, call := range f.entra.Calls() {
			if call.Grant == entrafake.GrantAssertion && call.Status == http.StatusOK && call.Verified &&
				call.Client == azClient && call.Tenant == azTenant && call.Credential == federated+"-"+c.platform {
				matched = true
			}
		}
		if !matched {
			t.Fatalf("%s: Entra calls %+v", c.provider, f.entra.Calls())
		}
	}
}

func TestUnitAzureExchangeRefused(t *testing.T) {
	h, _ := sharedHost()
	other := trusts(h, identityfake.Azure)
	other.Subject = "ffffffff-0000-0000-0000-000000000000"
	f := newAzureFixture(t, other)
	_, err := f.x.Exchange(t.Context(), exchange(wire.AZUREMANAGEDIDENTITY))
	var failed *AzureFailed
	if !errors.As(err, &failed) || failed.Code != "AADSTS700213" || failed.Integration != "Deploy" {
		t.Fatalf("Exchange = %v", err)
	}
	want := "Azure integration Deploy could not exchange the worker's identity: Entra ID refused it: AADSTS700213: "
	if !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("Error() = %q, want %q", err, want)
	}
	for _, c := range f.host.Calls() {
		if c.Token != "" && strings.Contains(err.Error(), c.Token) {
			t.Fatalf("the failure holds the token: %+v", c)
		}
	}
	if !errors.Is(err, failed.Err) || failed.Unwrap() == nil {
		t.Fatal("the failure unwraps to nothing")
	}
}

func TestUnitAzureExchangeWithoutIdentity(t *testing.T) {
	f := newAzureFixture(t)
	_, err := f.x.Exchange(t.Context(), exchange("AWS_ROLE"))
	if !errors.Is(err, workeridentity.ErrProvider) ||
		!strings.HasSuffix(err.Error(), ": the worker's AWS_ROLE identity answered no token.") {
		t.Fatalf("Exchange = %v", err)
	}
	x := exchange(wire.AZUREMANAGEDIDENTITY)
	x.TenantId = "not a tenant!"
	_, err = f.x.Exchange(t.Context(), x)
	if err == nil || !strings.HasSuffix(err.Error(), ": the tenant or application ID cannot be used with Entra ID.") {
		t.Fatalf("Exchange = %v", err)
	}
}

// failure is azidentity's error for Entra answering status with body,
// or for no answer when status is 0; the response's body closes with the
// test.
func failure(t *testing.T, status int, body string) error {
	t.Helper()
	if status == 0 {
		return &azidentity.AuthenticationFailedError{}
	}
	r := &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewBufferString(body)), Header: http.Header{}}
	t.Cleanup(func() { _ = r.Body.Close() })
	return &azidentity.AuthenticationFailedError{RawResponse: r}
}

func TestUnitAzureRefusals(t *testing.T) {
	x := exchange(wire.AZUREMANAGEDIDENTITY)
	if f := refused(x, errors.New("dial tcp: refused")); f.Code != "" || f.Reason != "Entra ID gave no answer." {
		t.Errorf("no answer: %q %q", f.Code, f.Reason)
	}
	for _, c := range []struct {
		name       string
		status     int
		body       string
		code, want string
	}{
		{"no response", 0, "", "", "Entra ID gave no answer."},
		{
			"codes", 400,
			`{"error":"unauthorized_client","error_description":"AADSTS700016: no such application","error_codes":[700016]}`,
			"AADSTS700016", "Entra ID refused it: AADSTS700016: no such application.",
		},
		{
			"description", 401,
			`{"error":"invalid_client","error_description":"AADSTS700024: Client assertion is not within its valid time range.","error_codes":[]}`,
			"AADSTS700024", "Entra ID refused it: AADSTS700024: Client assertion is not within its valid time range.",
		},
		{"no code", 400, `{"error":"invalid_request"}`, "", "Entra ID refused it with 400."},
		{"not JSON", 502, `<html>bad gateway</html>`, "", "Entra ID answered 502 without an error."},
	} {
		f := refused(x, failure(t, c.status, c.body))
		if f.Code != c.code || f.Reason != c.want {
			t.Errorf("%s: %q %q, want %q %q", c.name, f.Code, f.Reason, c.code, c.want)
		}
	}
}
