package cloudauth

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/agent/workeridentity"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
)

// The customer's tenant, the integration's application in it, and the
// worker's identities: a managed identity's object ID and a service
// account's unique ID.
const (
	azTenant       = "9a9b9c9d-0000-1111-2222-333344445555"
	azClient       = "5a5b5c5d-6666-7777-8888-999900001111"
	objectID       = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	uniqueID       = "123456789012345678901"
	serviceAccount = "system:serviceaccount:iw-workers:workers-worker-controller"
	idHeader       = "identity-header"
	federated      = "infraweave-worker"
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

// project writes a new projected token of the Pod's service account to
// file, as the kubelet does, and answers it.
func project(t *testing.T, host *identityfake.Fake, file string) string {
	t.Helper()
	tok := host.Project(serviceAccount)
	if err := os.WriteFile(file, []byte(tok), 0o600); err != nil {
		t.Fatal(err)
	}
	return tok
}

// A worker on AKS presents its cluster's token itself, in one exchange
// with no managed identity, and the token the file holds at each phase.
func TestUnitAzureExchangeWithAKubernetesServiceAccount(t *testing.T) {
	h, _ := sharedHost()
	file := filepath.Join(t.TempDir(), "azure-identity-token")
	project(t, h, file)
	f := newAzureFixture(t, trusts(h, identityfake.Kubernetes))
	t.Setenv("AZURE_FEDERATED_TOKEN_FILE", file)
	for _, phase := range []string{"plan", "apply"} {
		f.entra.Reset()
		tok := project(t, h, file)
		f.host.Reset()
		vars, err := f.x.Exchange(t.Context(), exchange(wire.KUBERNETESSERVICEACCOUNT))
		if err != nil || len(vars) != 1 || vars[OIDCToken] != tok {
			t.Fatalf("%s: %v", phase, err)
		}
		calls := f.entra.Calls()
		if n := len(calls) - 1; n < 0 || calls[n].Credential != federated+"-"+identityfake.Kubernetes || !calls[n].Verified ||
			calls[n].Client != azClient || calls[n].Status != http.StatusOK {
			t.Fatalf("%s: Entra calls %+v", phase, calls)
		}
		if asked := f.host.Calls(); len(asked) != 0 {
			t.Fatalf("%s: the worker asked its host for %+v", phase, asked)
		}
	}
}

func TestUnitAzureExchangeRefused(t *testing.T) {
	h, _ := sharedHost()
	other := trusts(h, identityfake.Azure)
	other.Subject = "ffffffff-0000-0000-0000-000000000000"
	f := newAzureFixture(t, other)
	waits := f.patient(func(int) error { return nil })
	_, err := f.x.Exchange(t.Context(), exchange(wire.AZUREMANAGEDIDENTITY))
	if want := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}; !slices.Equal(*waits, want) {
		t.Errorf("a lasting refusal took the waits %v, want %v", *waits, want)
	}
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

// patient makes f's exchanger count its waits, calling step before each
// returns, in place of waiting.
func (f *azureFixture) patient(step func(n int) error) *[]time.Duration {
	var waits []time.Duration
	f.x.wait = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return step(len(waits))
	}
	return &waits
}

// Entra ID may not hold a federated credential just added on the replica
// that answers, which it says as it says that no credential matches.
func TestUnitAzureExchangeWaitsForACredentialJustAdded(t *testing.T) {
	h, _ := sharedHost()
	other := trusts(h, identityfake.Azure)
	other.Subject = "ffffffff-0000-0000-0000-000000000000"
	f := newAzureFixture(t, other)
	waits := f.patient(func(n int) error {
		if n == 2 {
			f.entra.AddFederatedCredentials(azTenant, azClient, trusts(h, identityfake.Azure))
		}
		return nil
	})
	vars, err := f.x.Exchange(t.Context(), exchange(wire.AZUREMANAGEDIDENTITY))
	if err != nil || !f.issued(identityfake.Azure, vars[OIDCToken]) {
		t.Fatalf("Exchange = %v", err)
	}
	if !slices.Equal(*waits, azureRetryWaits[:2]) {
		t.Errorf("waits = %v", *waits)
	}
}

// A run whose context or preparing deadline ends while its exchange waits
// fails at once, still with what Entra ID said.
func TestUnitAzureExchangeStopsWaitingWithItsRun(t *testing.T) {
	h, _ := sharedHost()
	other := trusts(h, identityfake.Azure)
	other.Subject = "ffffffff-0000-0000-0000-000000000000"
	f := newAzureFixture(t, other)
	refusedAs := func(name string, err error) {
		t.Helper()
		if failed, ok := errors.AsType[*AzureFailed](err); !ok || failed.Code != "AADSTS700213" {
			t.Errorf("%s: Exchange = %v", name, err)
		}
	}
	waits := f.patient(func(int) error { return context.Canceled })
	_, err := f.x.Exchange(t.Context(), exchange(wire.AZUREMANAGEDIDENTITY))
	refusedAs("a wait cut short", err)
	if len(*waits) != 1 {
		t.Errorf("a wait cut short: %d waits", len(*waits))
	}
	// The context ends between a wait and the sign-in after it.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.patient(func(int) error { cancel(); return nil })
	_, err = f.x.Exchange(ctx, exchange(wire.AZUREMANAGEDIDENTITY))
	refusedAs("a sign-in cut short", err)
	// The wait itself ends with its context.
	f.x.wait = pause
	short, stop := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer stop()
	_, err = f.x.Exchange(short, exchange(wire.AZUREMANAGEDIDENTITY))
	refusedAs("a deadline", err)
	if err := pause(t.Context(), time.Millisecond); err != nil {
		t.Error(err)
	}
}

func TestUnitOnlyRefusalsReplicationExplainsAreRetried(t *testing.T) {
	for code, want := range map[string]bool{
		"AADSTS70021": true, "AADSTS700211": true, "AADSTS700213": true, "AADSTS70025": true, "AADSTS7000229": true,
		// The credential of the issuer and subject is there, for another audience.
		"AADSTS700212": false,
		"AADSTS700016": false, "AADSTS700024": false, "AADSTS700231": false, "AADSTS50166": false, "": false,
	} {
		if got := replicating(&AzureFailed{Code: code}); got != want {
			t.Errorf("%q: retried %t, want %t", code, got, want)
		}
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

// Entra ID refuses a managed identity whose token itself came from a
// federated credential, as on AKS. The failure keeps Entra's message and
// names the identity such a pool declares; another provider's does not.
func TestUnitAManagedIdentityFromAKSPointsAtTheServiceAccount(t *testing.T) {
	const said = "AADSTS700231: Token obtained using a federated identity credential may not be used as a federated identity credential"
	body := `{"error":"invalid_client","error_description":"` + said + `. Trace ID: t","error_codes":[700231]}`
	got := refused(exchange(wire.AZUREMANAGEDIDENTITY), failure(t, http.StatusUnauthorized, body))
	want := " The workers of a pool on AKS hold no managed identity Entra ID accepts here: " +
		"declare the pool's identity as KUBERNETES_SERVICE_ACCOUNT, with the cluster's OIDC issuer and the service account's subject."
	if got.Code != "AADSTS700231" || !strings.HasPrefix(got.Reason, "Entra ID refused it: "+said) || !strings.HasSuffix(got.Reason, want) {
		t.Fatalf("managed identity: %q %q", got.Code, got.Reason)
	}
	other := refused(exchange(wire.KUBERNETESSERVICEACCOUNT), failure(t, http.StatusUnauthorized, body))
	if other.Code != "AADSTS700231" || strings.Contains(other.Reason, "declare the pool") {
		t.Fatalf("service account: %q", other.Reason)
	}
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
