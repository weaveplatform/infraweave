package cloud

import (
	"errors"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp/gcpfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
)

// The operator's tenant, its application and another installation's,
// and the integration project, in the principals' tests.
const (
	principalsTenant  = "11111111-2222-3333-4444-555555555555"
	operatorApp       = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	anotherOperator   = "ffffffff-bbbb-cccc-dddd-eeeeeeeeeeee"
	operatorSecret    = "s3cret" //nolint:gosec // a test's credential
	integrationProj   = "infraweave-integrations"
	anotherInstallsPr = "another-installation"
)

// entra serves the fake Entra ID and Graph and answers cloud.azure for
// the operator application, whose secret the environment holds.
func entra(t *testing.T) (*entrafake.Fake, azure.Settings) {
	t.Helper()
	fake := entrafake.New()
	fake.AddSecret(principalsTenant, operatorApp, operatorSecret)
	srv := fake.Start()
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, srv.CA, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AZURE_TOKEN_CREDENTIALS", "EnvironmentCredential")
	t.Setenv("AZURE_TENANT_ID", principalsTenant)
	t.Setenv("AZURE_CLIENT_ID", operatorApp)
	t.Setenv("AZURE_CLIENT_SECRET", operatorSecret)
	return fake, azure.Settings{
		TenantID: principalsTenant, ClientID: operatorApp, AuthorityHost: srv.URL + "/", GraphEndpoint: srv.URL, CAFile: ca,
	}
}

// gcpIAM serves the fake IAM for the installation's project and another
// installation's, as the host's default service account, whose metadata
// server the environment names, and answers cloud.gcp for the project.
func gcpIAM(t *testing.T) (*gcpfake.Fake, gcp.Settings) {
	t.Helper()
	host := identityfake.New("00000000-0000-0000-0000-000000000001", "header", "1")
	hostSrv := host.Start()
	t.Cleanup(hostSrv.Close)
	u, err := url.Parse(hostSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GCE_METADATA_HOST", u.Host)
	fake := gcpfake.New(gcpfake.Options{Project: integrationProj, Token: host.AccessToken()})
	fake.AddProject(anotherInstallsPr)
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	return fake, gcp.Settings{Project: integrationProj, IAMEndpoint: srv.URL, IAMCredentialsEndpoint: srv.URL + "/", STSEndpoint: srv.URL}
}

func principalsOf(t *testing.T, s Settings) cloudapi.Principals {
	t.Helper()
	p, err := Principals(PrincipalsDeps{Settings: s, Graph: azure.Options{Backoff: time.Millisecond, Deadline: 5 * time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUnitPrincipalsListsOnlyTheOperatorApplicationsOwnedApplications(t *testing.T) {
	fake, s := entra(t)
	want := make([]cloudapi.Principal, 0, 3)
	for _, name := range []string{"infraweave-acme-01", "infraweave-acme-02", "infraweave-dev-03"} {
		a := fake.AddOwned(operatorApp, name)
		want = append(want, cloudapi.Principal{Kind: cloudapi.PrincipalEntraApplication, ID: a.ID, Name: name})
	}
	theirs := fake.AddOwned(anotherOperator, "infraweave-globex-04")
	p := principalsOf(t, Settings{Azure: s})

	got, err := p.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}
	if err := p.Delete(t.Context(), want[0]); err != nil {
		t.Fatal(err)
	}
	if err := p.Delete(t.Context(), want[0]); err != nil {
		t.Errorf("an application already gone = %v", err)
	}
	left := make([]string, 0, 3)
	for _, a := range fake.Applications() {
		left = append(left, a.ID)
	}
	if !slices.Equal(left, []string{want[1].ID, want[2].ID, theirs.ID}) {
		t.Errorf("Entra holds %v", left)
	}

	fake.RetryAfter(3600)
	fake.FailNext(entrafake.FaultUnavailable, 1<<30)
	if _, err := p.List(t.Context()); err == nil {
		t.Error("a listing Graph refuses succeeded")
	}
	if err := p.Delete(t.Context(), want[1]); err == nil {
		t.Error("a delete Graph refuses succeeded")
	}
}

func TestUnitPrincipalsListsOnlyIntegrationAccountsOfTheProject(t *testing.T) {
	fake, s := gcpIAM(t)
	want := make([]cloudapi.Principal, 0, 3)
	for _, id := range []string{"iw-01jc0000000000000000000001", "iw-01jc0000000000000000000002", "iw-01jc0000000000000000000003"} {
		a := fake.AddCreated(integrationProj, id)
		want = append(want, cloudapi.Principal{Kind: cloudapi.PrincipalGCPServiceAccount, ID: a.Email, Name: a.Email})
	}
	fake.AddCreated(integrationProj, "terraform-deployer")
	fake.AddCreated(anotherInstallsPr, "iw-01jc0000000000000000000004")
	p := principalsOf(t, Settings{GCP: s})

	got, err := p.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}
	if err := p.Delete(t.Context(), want[0]); err != nil {
		t.Fatal(err)
	}
	if err := p.Delete(t.Context(), want[0]); err != nil {
		t.Errorf("an account already gone = %v", err)
	}
	if got, err := p.List(t.Context()); err != nil || len(got) != 2 {
		t.Errorf("after the delete listed %v, %v", got, err)
	}
	if len(fake.Created()) != 4 {
		t.Errorf("Google Cloud holds %v", fake.Created())
	}

	fake.FailNext(gcpfake.FaultDenied, 4)
	if _, err := p.List(t.Context()); err == nil {
		t.Error("a listing Google Cloud refuses succeeded")
	}
	if err := p.Delete(t.Context(), want[1]); err == nil {
		t.Error("a delete Google Cloud refuses succeeded")
	}
}

func TestUnitPrincipalsOfNoCloudListNothingAndDeleteNothing(t *testing.T) {
	p := principalsOf(t, Settings{})
	if got, err := p.List(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("listed %v, %v", got, err)
	}
	for _, kind := range []string{cloudapi.PrincipalEntraApplication, cloudapi.PrincipalGCPServiceAccount, "aws-role"} {
		if err := p.Delete(t.Context(), cloudapi.Principal{Kind: kind, ID: "x"}); !errors.Is(err, ErrPrincipalKind) {
			t.Errorf("%s = %v", kind, err)
		}
	}
	if _, err := Principals(PrincipalsDeps{Settings: Settings{GCP: gcp.Settings{
		Project: integrationProj, CAFile: filepath.Join(t.TempDir(), "absent.pem"),
	}}}); !errors.Is(err, ErrConfig) {
		t.Errorf("a cloud.gcp that builds no client = %v", err)
	}
}

func TestUnitAzureSignsInAsPlatformOnlyForAnApplicationUnderThePlatformIdentity(t *testing.T) {
	for _, c := range []struct {
		name string
		s    azure.Settings
		want bool
	}{
		{"the platform identity", azure.Settings{TenantID: "t", ClientID: "c", Identity: azure.IdentityPlatform}, true},
		{"the default chain", azure.Settings{TenantID: "t", ClientID: "c"}, false},
		{"an identity without an application", azure.Settings{Identity: azure.IdentityPlatform}, false},
	} {
		if got := (Settings{Azure: c.s}).AzureSignsInAsPlatform(); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
