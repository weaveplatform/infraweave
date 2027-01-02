package azure

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
)

// The server's service account's unique ID, which the operator's
// application's federated credential names, and another one.
const (
	serverSA = "100000000000000000001"
	otherSA  = "100000000000000000002"
)

// gcpHosted is start's Entra and Graph with the operator's application
// trusting serverSA's Google ID tokens for api://AzureADTokenExchange in
// place of a secret, and the server's host, whose service account is sa,
// with no Azure credential in the environment.
func gcpHosted(t *testing.T, sa string) (*fixture, *identityfake.Fake) {
	t.Helper()
	host := identityfake.New("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "header", sa)
	hostSrv := host.Start()
	t.Cleanup(hostSrv.Close)
	u, err := url.Parse(hostSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GCE_METADATA_HOST", u.Host)
	for _, k := range []string{"AZURE_TOKEN_CREDENTIALS", "AZURE_TENANT_ID", "AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET"} {
		t.Setenv(k, "")
	}
	fake := entrafake.New()
	fake.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	fake.AddFederatedCredentials(tenant, client, entrafake.FederatedCredential{
		Name: "server", Issuer: host.Issuer(identityfake.GCP), Subject: serverSA,
		Audiences: []string{"api://AzureADTokenExchange"},
	})
	srv := fake.Start()
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, srv.CA, 0o600); err != nil {
		t.Fatal(err)
	}
	return &fixture{fake: fake, srv: srv, set: Settings{
		TenantID: tenant, ClientID: client, AuthorityHost: srv.URL + "/", GraphEndpoint: srv.URL, CAFile: ca,
		Identity: IdentityGCP,
	}}, host
}

func TestUnitGCPIdentity(t *testing.T) {
	f, host := gcpHosted(t, serverSA)
	app, err := f.client().CreateApplication(t.Context(), "infraweave-acme-01")
	if err != nil {
		t.Fatal(err)
	}
	if apps := f.fake.Applications(); len(apps) != 1 || apps[0].AppID != app.AppID || apps[0].Owner != client {
		t.Fatalf("applications %+v", apps)
	}
	var signIn []entrafake.Call
	for _, c := range f.fake.Calls() {
		if strings.HasSuffix(c.Path, "/token") {
			signIn = append(signIn, c)
		}
	}
	if len(signIn) != 1 || signIn[0].Grant != entrafake.GrantAssertion || !signIn[0].Verified ||
		signIn[0].Credential != "server" || signIn[0].Claims.String("sub") != serverSA {
		t.Fatalf("sign-ins %+v", signIn)
	}
	if ids := host.Calls(); len(ids) != 1 || ids[0].Audience != "api://AzureADTokenExchange" {
		t.Fatalf("metadata calls %+v", ids)
	}
}

func TestUnitGCPIdentityRefused(t *testing.T) {
	f, host := gcpHosted(t, otherSA)
	_, err := Applications{C: f.client()}.Create(t.Context(), "infraweave-acme-01")
	var g *integration.GraphFailure
	if !errors.As(err, &g) || !g.SignIn || g.Code != "AADSTS700213" || g.Status != http.StatusUnauthorized {
		t.Fatalf("another service account = %#v", err)
	}
	if tok := host.Calls()[0].Token; tok == "" || strings.Contains(err.Error(), tok) {
		t.Fatal("the error holds the token, or none was issued")
	}
	if !errors.Is(err, ErrSignIn) || !strings.Contains(err.Error(), "No matching federated identity record found") {
		t.Fatalf("error = %v", err)
	}
	if len(f.fake.Applications()) != 0 || len(f.graphCalls()) != 0 {
		t.Fatal("a refused sign-in reached Graph")
	}
}

func TestUnitSettingsIdentity(t *testing.T) {
	t.Setenv("AZURE_CLIENT_ID", "")
	ok := Settings{TenantID: tenant, ClientID: client, Identity: IdentityGCP}
	if err := ok.Validate(func(string) string { return "" }); err != nil {
		t.Fatal(err)
	}
	if (Settings{Identity: IdentityGCP}).Configured() {
		t.Fatal("an identity alone names an application")
	}
	for _, s := range []Settings{{Identity: "managed"}, {TenantID: tenant, ClientID: client, Identity: "GCP"}} {
		if err := s.Validate(func(string) string { return "" }); !errors.Is(err, ErrSettings) {
			t.Errorf("%+v: %v", s, err)
		}
	}
	// Entra's error_codes come first, and an answer without a code has none.
	for body, want := range map[string]string{
		`{"error_codes":[700213],"error_description":"AADSTS1: x"}`: "AADSTS700213",
		`{"error_codes":[],"error_description":"AADSTS700212: x"}`:  "AADSTS700212",
		`not json`: "",
	} {
		resp := &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(body))}
		if code, _ := signInRefusal(resp); code != want {
			t.Errorf("%s: code = %q", body, code)
		}
	}
}
