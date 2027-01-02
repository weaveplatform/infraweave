package azure

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
)

// The object IDs of the server's managed identity, which the operator's
// application's federated credential names, and of another one.
const (
	serverMI = "5b5b5b5b-0000-4000-8000-000000000001"
	otherMI  = "5b5b5b5b-0000-4000-8000-000000000002"
)

// azureHosted is federated's Entra and Graph with the operator's
// application trusting the tenant's v2.0 issuer of the server's Azure
// host and the object ID trusted, and that host, an App Service managed
// identity endpoint whose identity is serverMI. AZURE_CLIENT_ID names
// the managed identity by a client ID of its own, as a user-assigned
// identity's is, and no other Azure credential is in the environment.
// azidentity caches a managed identity's tokens by identity and resource
// across the credentials of one process, so each fixture's identity has
// a client ID no other test asked for.
func azureHosted(t *testing.T, trusted string) (*fixture, *identityfake.Fake) {
	t.Helper()
	host := identityfake.New(serverMI, "header", "1")
	hostSrv := host.Start()
	t.Cleanup(hostSrv.Close)
	f := federated(t, IdentityAzure, entrafake.FederatedCredential{
		Name: "server", Issuer: host.Issuer(identityfake.Azure), Subject: trusted,
		Audiences: []string{hostidentity.EntraAudience},
	})
	for _, k := range []string{"AZURE_FEDERATED_TOKEN_FILE", "AZURE_AUTHORITY_HOST", "MSI_ENDPOINT", "MSI_SECRET"} {
		t.Setenv(k, "")
	}
	t.Setenv("IDENTITY_ENDPOINT", hostSrv.URL+"/azure/msi/token")
	t.Setenv("IDENTITY_HEADER", "header")
	t.Setenv("AZURE_CLIENT_ID", freshGUID())
	return f, host
}

// freshGUID is a GUID no earlier test used.
func freshGUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func TestUnitAnAzureHostSignsInAsTheOperatorApplicationWithItsManagedIdentity(t *testing.T) {
	f, host := azureHosted(t, serverMI)
	if err := f.set.Validate(os.Getenv); err != nil {
		t.Fatalf("AZURE_CLIENT_ID naming the managed identity is refused: %v", err)
	}
	c := New(f.set, Options{Backoff: time.Millisecond, Deadline: 5 * time.Second})
	app, err := c.CreateApplication(t.Context(), "infraweave-acme-01")
	if err != nil {
		t.Fatal(err)
	}
	signIn := f.signIns()
	if len(signIn) != 1 || signIn[0].Grant != entrafake.GrantAssertion || !signIn[0].Verified ||
		signIn[0].Credential != "server" || signIn[0].Client != client || signIn[0].Claims.String("sub") != serverMI {
		t.Fatalf("sign-ins %+v", signIn)
	}
	apps := f.fake.Applications()
	if len(apps) != 1 || apps[0].AppID != app.AppID || apps[0].Owner != client {
		t.Fatalf("Graph holds %+v, want the application owned by the operator's application", apps)
	}
	if ids := host.Calls(); len(ids) != 1 || ids[0].Platform != identityfake.Azure || ids[0].Audience != hostidentity.EntraAudience {
		t.Fatalf("managed identity calls = %+v", ids)
	}
	if err := c.DeleteApplication(t.Context(), app.ObjectID); err != nil {
		t.Fatal(err)
	}
	if apps := f.fake.Applications(); len(apps) != 0 {
		t.Fatalf("the application survived its delete: %+v", apps)
	}
	for _, s := range f.signIns() {
		if s.Grant != entrafake.GrantAssertion {
			t.Fatalf("a sign-in read a client secret: %+v", s)
		}
	}
	// With no source given, the host's own managed identity is asked.
	if c := New(f.set, Options{}); c.host == nil {
		t.Fatal("no Azure source")
	}
}

func TestUnitAnAzureHostWhoseIdentityIsNotTrustedIsRefusedWithTheEntraCode(t *testing.T) {
	f, host := azureHosted(t, otherMI)
	_, err := Applications{C: New(f.set, Options{Backoff: time.Millisecond})}.Create(t.Context(), "infraweave-acme-01")
	var g *integration.GraphFailure
	if !errors.As(err, &g) || !g.SignIn || g.Code != "AADSTS700213" {
		t.Fatalf("Create = %#v", err)
	}
	if calls := host.Calls(); len(calls) == 0 || calls[0].Token == "" || strings.Contains(err.Error(), calls[0].Token) {
		t.Fatal("the error holds the managed identity's token, or none was issued")
	}
	if len(f.fake.Applications()) != 0 || len(f.graphCalls()) != 0 {
		t.Fatal("a refused sign-in reached Graph")
	}
}

func TestUnitAZUREClientIDMayNameTheManagedIdentityOnlyWithIdentityAzure(t *testing.T) {
	managed := func(string) string { return otherMI }
	if err := (Settings{TenantID: tenant, ClientID: client, Identity: IdentityAzure}).Validate(managed); err != nil {
		t.Errorf("%s: %v", IdentityAzure, err)
	}
	for _, id := range []string{"", IdentityDefault, IdentityGCP, IdentityAWS, IdentityPlatform} {
		err := (Settings{TenantID: tenant, ClientID: client, Identity: id}).Validate(managed)
		if !errors.Is(err, ErrSettings) || !strings.Contains(err.Error(), "AZURE_CLIENT_ID") {
			t.Errorf("identity %q: AZURE_CLIENT_ID naming another identity = %v", id, err)
		}
	}
	if err := (Settings{Identity: "Azure"}).Validate(managed); !errors.Is(err, ErrSettings) ||
		!strings.Contains(err.Error(), "none of default, gcp, aws, azure and platform") {
		t.Errorf("an unknown identity = %v", err)
	}
}
