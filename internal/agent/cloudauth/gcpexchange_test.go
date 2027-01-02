package cloudauth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/agent/workeridentity"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp/gcpfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
)

// The customer's workload identity pool and the account its providers'
// principals impersonate.
const (
	wifPool  = "projects/123456789012/locations/global/workloadIdentityPools/workers"
	customer = "deploy@customer.iam.gserviceaccount.com"
	platform = "https://www.googleapis.com/auth/cloud-platform"
)

// gcpWorld is Google Cloud's Security Token Service and IAM Credentials,
// whose pool holds a provider of each of the worker's identities, the
// worker's hosts that issue them, and an exchanger over them; app is the
// audience the Azure provider allows.
type gcpWorld struct {
	fake *gcpfake.Fake
	srv  *httptest.Server
	host *identityfake.Fake
	aws  *fixture
	app  string
	x    *GCPExchanger
}

func newGCPWorld(t *testing.T) *gcpWorld {
	t.Helper()
	host, hostURL := sharedHost()
	u, err := url.Parse(hostURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("IDENTITY_ENDPOINT", hostURL+"/azure/msi/token")
	t.Setenv("IDENTITY_HEADER", idHeader)
	t.Setenv("GCE_METADATA_HOST", u.Host)
	for _, k := range []string{
		"AZURE_FEDERATED_TOKEN_FILE", "AZURE_CLIENT_ID", "IDENTITY_SERVER_THUMBPRINT", "MSI_ENDPOINT", "MSI_SECRET",
		"IMDS_ENDPOINT", "AWS_PROFILE", "AWS_ROLE_ARN", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_ENDPOINT_URL",
	} {
		t.Setenv(k, "")
	}
	w := &gcpWorld{fake: gcpfake.New(gcpfake.Options{}), host: host, aws: newFixture(t), app: "api://" + newApp()}
	w.srv = httptest.NewServer(w.fake)
	t.Cleanup(w.srv.Close)
	awsIssuer := w.aws.fake.EnableOutboundFederation("333333333333", w.aws.srv.URL)
	for _, p := range []struct{ id, issuer, audience string }{
		{"aws", awsIssuer, "https://iam.googleapis.com/" + wifPool + "/providers/aws"},
		{"azure", host.Issuer(identityfake.Azure), w.app},
		{"gcp", host.Issuer(identityfake.GCP), "https://iam.googleapis.com/" + wifPool + "/providers/gcp"},
		{"aks", host.Issuer(identityfake.Kubernetes), TokenExchangeAudience},
	} {
		if err := w.fake.AddProvider(gcpfake.Provider{
			Name: wifPool + "/providers/" + p.id, AttributeMapping: map[string]string{"google.subject": "assertion.sub"},
			OIDC: gcpfake.OIDC{IssuerURI: p.issuer, AllowedAudiences: []string{p.audience}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	w.fake.AddServiceAccount(customer, gcpfake.Policy{Bindings: []gcpfake.Binding{{
		Role: "roles/iam.workloadIdentityUser", Members: []string{"principalSet://iam.googleapis.com/" + wifPool + "/*"},
	}}})
	sources := workeridentity.New(nil)
	sources[workeridentity.AWSRole] = workeridentity.NewAWS(func(o *sts.Options) {
		o.BaseEndpoint, o.Credentials, o.RetryMaxAttempts = aws.String(w.aws.srv.URL), static(), 1
	})
	w.x = NewGCPExchanger(sources, w.srv.Client(), GCPEndpoints{STS: w.srv.URL, IAMCredentials: w.srv.URL})
	return w
}

// exchangeOf is the exchange of a pool whose identity comes from p,
// through the provider id.
func (w *gcpWorld) exchangeOf(p wire.RunSpecIdentityProvider, id string) wire.RunSpecGcpExchange {
	x := wire.RunSpecGcpExchange{
		IntegrationId: "01JC0000000000000000000000", Integration: "gcp:infra",
		Audience: "//iam.googleapis.com/" + wifPool + "/providers/" + id, ServiceAccount: customer,
		Scopes: []string{"https://www.googleapis.com/auth/compute"}, LifetimeSeconds: 3600, IdentityProvider: p,
	}
	if p == wire.AZUREMANAGEDIDENTITY {
		x.TokenAudience = &w.app
	}
	return x
}

func TestUnitTheGCPExchangePresentsEachPoolIdentityWithItsAudience(t *testing.T) {
	w := newGCPWorld(t)
	for _, c := range []struct {
		provider wire.RunSpecIdentityProvider
		id       string
		audience string
	}{
		{wire.AWSIAMROLE, "aws", "https://iam.googleapis.com/" + wifPool + "/providers/aws"},
		{wire.AZUREMANAGEDIDENTITY, "azure", w.app},
		{wire.GCPSERVICEACCOUNT, "gcp", "https://iam.googleapis.com/" + wifPool + "/providers/gcp"},
	} {
		w.fake.Reset()
		vars, err := w.x.Exchange(t.Context(), w.exchangeOf(c.provider, c.id))
		if err != nil {
			t.Fatalf("%s: %v", c.provider, err)
		}
		calls := w.fake.Calls()
		if len(calls) != 2 {
			t.Fatalf("%s: calls %+v", c.provider, calls)
		}
		exchange, impersonation := calls[0], calls[1]
		// The Security Token Service found the provider by its audience
		// without a scheme, and the subject token carried it with one.
		if exchange.Action != "token" || exchange.Status != http.StatusOK || !exchange.Verified ||
			exchange.Provider != wifPool+"/providers/"+c.id || !slices.Equal(exchange.Claims.Audiences(), []string{c.audience}) {
			t.Fatalf("%s: the exchange %+v", c.provider, exchange)
		}
		if impersonation.Action != "generateAccessToken" || impersonation.Status != http.StatusOK ||
			impersonation.ServiceAccount != customer || impersonation.Provider != exchange.Provider ||
			!slices.Equal(impersonation.Scopes, []string{"https://www.googleapis.com/auth/compute"}) ||
			impersonation.Lifetime != "3600s" {
			t.Fatalf("%s: the impersonation %+v", c.provider, impersonation)
		}
		if len(vars) != 1 || vars[GCPAccessToken] != impersonation.Token || vars[GCPAccessToken] == exchange.Token {
			t.Fatalf("%s: vars %v", c.provider, vars)
		}
	}
}

// Google Cloud takes the token Entra ID does, so a pool on AKS serves both
// with the one identity it declares.
func TestUnitTheGCPExchangePresentsTheProjectedServiceAccountToken(t *testing.T) {
	w := newGCPWorld(t)
	file := filepath.Join(t.TempDir(), "azure-identity-token")
	project(t, w.host, file)
	t.Setenv("AZURE_FEDERATED_TOKEN_FILE", file)
	x := w.exchangeOf(wire.KUBERNETESSERVICEACCOUNT, "aks")
	audience := TokenExchangeAudience
	x.TokenAudience = &audience
	vars, err := w.x.Exchange(t.Context(), x)
	if err != nil || vars[GCPAccessToken] == "" {
		t.Fatalf("Exchange = %v", err)
	}
	if c := w.fake.Calls()[0]; c.Status != http.StatusOK || !c.Verified || c.Subject != serviceAccount {
		t.Fatalf("the exchange %+v", c)
	}
}

// A Pod the cluster projects no token into is a deployment to correct, so
// the run's failure says so.
func TestUnitAPodWithoutAProjectedTokenSaysWhatItLacks(t *testing.T) {
	w := newGCPWorld(t)
	want := ": the worker's KUBERNETES_SERVICE_ACCOUNT identity answered no token: " + workeridentity.ErrNotProjected.Error() + "."
	if _, err := w.x.Exchange(t.Context(), w.exchangeOf(wire.KUBERNETESSERVICEACCOUNT, "aks")); err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("Google Cloud: %v", err)
	}
	f := newAzureFixture(t)
	if _, err := f.x.Exchange(t.Context(), exchange(wire.KUBERNETESSERVICEACCOUNT)); err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("Azure: %v", err)
	}
}

func TestUnitARefusedExchangeNamesTheIntegrationAndHoldsNoToken(t *testing.T) {
	w := newGCPWorld(t)
	// The provider allows another audience than the pool's token names.
	x := w.exchangeOf(wire.GCPSERVICEACCOUNT, "gcp")
	x.Audience = "//iam.googleapis.com/" + wifPool + "/providers/aws"
	_, err := w.x.Exchange(t.Context(), x)
	var failed *GCPFailed
	if !errors.As(err, &failed) || failed.Stage != StageExchange || failed.Code != "invalid_grant" ||
		failed.Integration != "gcp:infra" || !errors.Is(err, ErrGCPRefused) {
		t.Fatalf("Exchange = %v", err)
	}
	want := "Google Cloud integration gcp:infra could not exchange the worker's identity: " +
		"Google's Security Token Service refused it with 400 invalid_grant: "
	if !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("Error() = %q, want %q", err, want)
	}
	if p := failed.Presented; p == nil || p.Issuer != w.host.Issuer(identityfake.GCP) || p.Audience != p.Asked || p.Audience != "https:"+x.Audience {
		t.Fatalf("the failure describes the refused token as %+v", p)
	}
	for _, c := range w.host.Calls() {
		if c.Token != "" && strings.Contains(err.Error(), c.Token) {
			t.Fatal("the failure holds the identity's token")
		}
	}
	for _, c := range w.fake.Calls() {
		if c.Action == "generateAccessToken" {
			t.Fatalf("a refused exchange impersonated %s", c.ServiceAccount)
		}
	}
	// A pool's identity that answers no token, a service that answers no
	// token or no answer at all fail the exchange too.
	_, err = w.x.Exchange(t.Context(), w.exchangeOf("KUBERNETES", "gcp"))
	if !errors.As(err, &failed) || failed.Stage != StageExchange || !errors.Is(err, workeridentity.ErrProvider) ||
		!strings.HasSuffix(err.Error(), ": the worker's KUBERNETES identity answered no token.") {
		t.Fatalf("no identity = %v", err)
	}
	for _, c := range []struct {
		fault gcpfake.Fault
		want  string
	}{
		{gcpfake.FaultMalformed, "Google's Security Token Service answered 200 without a token."},
		{gcpfake.FaultServerError, "Google's Security Token Service answered 500 without a token."},
	} {
		w.fake.FailNext(c.fault, 1)
		_, err = w.x.Exchange(t.Context(), w.exchangeOf(wire.GCPSERVICEACCOUNT, "gcp"))
		if !errors.As(err, &failed) || failed.Stage != StageExchange || failed.Code != "" || !strings.HasSuffix(err.Error(), ": "+c.want) {
			t.Fatalf("fault %d = %v", c.fault, err)
		}
	}
	gone := NewGCPExchanger(workeridentity.New(nil), nil, GCPEndpoints{STS: "http://127.0.0.1:1", IAMCredentials: w.srv.URL})
	_, err = gone.Exchange(t.Context(), w.exchangeOf(wire.GCPSERVICEACCOUNT, "gcp"))
	if !errors.As(err, &failed) || !strings.HasSuffix(err.Error(), ": Google's Security Token Service gave no answer.") {
		t.Fatalf("no answer = %v", err)
	}
	if d := NewGCPExchanger(nil, nil, GCPEndpoints{}); d.endpoints.STS != DefaultGCPSTS ||
		d.endpoints.IAMCredentials != DefaultGCPIAMCredentials || d.client != http.DefaultClient {
		t.Fatalf("defaults = %+v", d)
	}
}

func TestUnitARefusedImpersonationNamesTheServiceAccount(t *testing.T) {
	w := newGCPWorld(t)
	// The account grants no principal of the pool.
	w.fake.AddServiceAccount(customer, gcpfake.Policy{})
	_, err := w.x.Exchange(t.Context(), w.exchangeOf(wire.GCPSERVICEACCOUNT, "gcp"))
	var failed *GCPFailed
	if !errors.As(err, &failed) || failed.Stage != StageImpersonate || failed.Code != "PERMISSION_DENIED" ||
		failed.ServiceAccount != customer || !errors.Is(err, ErrGCPRefused) {
		t.Fatalf("Exchange = %v", err)
	}
	want := "Google Cloud integration gcp:infra could not impersonate the service account " + customer +
		": IAM Credentials refused it with 403 PERMISSION_DENIED: "
	if !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("Error() = %q, want %q", err, want)
	}
	for _, c := range w.fake.Calls() {
		if c.Token != "" && strings.Contains(err.Error(), c.Token) {
			t.Fatal("the failure holds the federated token")
		}
	}
	x := w.exchangeOf(wire.GCPSERVICEACCOUNT, "gcp")
	x.ServiceAccount = "missing@customer.iam.gserviceaccount.com"
	if _, err := w.x.Exchange(t.Context(), x); !errors.As(err, &failed) || failed.Code != "NOT_FOUND" ||
		!strings.Contains(err.Error(), "the service account missing@customer.iam.gserviceaccount.com: ") {
		t.Fatalf("an unknown account = %v", err)
	}
	// A gateway in front of IAM Credentials answers no token.
	w.fake.AddServiceAccount(customer, gcpfake.Policy{Bindings: []gcpfake.Binding{{
		Role: "roles/iam.workloadIdentityUser", Members: []string{"principalSet://iam.googleapis.com/" + wifPool + "/*"},
	}}})
	srv := httptest.NewServer(http.HandlerFunc(badGateway))
	t.Cleanup(srv.Close)
	x2 := NewGCPExchanger(workeridentity.New(nil), nil, GCPEndpoints{STS: w.srv.URL, IAMCredentials: srv.URL})
	if _, err := x2.Exchange(t.Context(), w.exchangeOf(wire.GCPSERVICEACCOUNT, "gcp")); !errors.As(err, &failed) ||
		failed.Stage != StageImpersonate || !strings.HasSuffix(err.Error(), ": IAM Credentials answered 502 without a token.") {
		t.Fatalf("a bad gateway = %v", err)
	}
	gone := NewGCPExchanger(workeridentity.New(nil), nil, GCPEndpoints{STS: w.srv.URL, IAMCredentials: "http://127.0.0.1:1"})
	if _, err := gone.Exchange(t.Context(), w.exchangeOf(wire.GCPSERVICEACCOUNT, "gcp")); !errors.As(err, &failed) ||
		!strings.HasSuffix(err.Error(), ": IAM Credentials gave no answer.") {
		t.Fatalf("no answer = %v", err)
	}
	bad := NewGCPExchanger(workeridentity.New(nil), nil, GCPEndpoints{STS: w.srv.URL, IAMCredentials: "http://[::1"})
	if _, err := bad.Exchange(t.Context(), w.exchangeOf(wire.GCPSERVICEACCOUNT, "gcp")); !errors.As(err, &failed) ||
		!strings.HasSuffix(err.Error(), ": IAM Credentials gave no answer.") {
		t.Fatalf("an endpoint that is no URL = %v", err)
	}
}

// badGateway answers 502 with an HTML body, as a gateway in front of IAM
// Credentials would.
func badGateway(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusBadGateway)
	_, _ = w.Write([]byte("<html>bad gateway</html>"))
}

// The context of the exchange bounds its calls.
func TestUnitAnExchangeEndsWithItsContext(t *testing.T) {
	w := newGCPWorld(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var failed *GCPFailed
	if _, err := w.x.Exchange(ctx, w.exchangeOf(wire.GCPSERVICEACCOUNT, "gcp")); !errors.As(err, &failed) ||
		failed.Stage != StageExchange {
		t.Fatalf("Exchange = %v", err)
	}
}
