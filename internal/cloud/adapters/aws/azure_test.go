package aws_test

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
)

// The server's managed identity and another identity's object ID.
const (
	serverMI = "aaaaaaaa-bbbb-cccc-dddd-000000000001"
	otherMI  = "aaaaaaaa-bbbb-cccc-dddd-000000000002"
)

// newApp is a fresh Entra application client ID. azidentity caches a
// managed identity's tokens by resource across the credentials of one
// process, so each test asks for an audience of its own.
func newApp() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b) // crypto/rand does not fail
	return fmt.Sprintf("11111111-2222-3333-4444-%x", b)
}

// entraTrust is the documented trust policy of the server's own role
// for a managed identity: the IAM OIDC provider of its tenant's v2.0
// issuer, at host, with its sub the identity's object ID and its aud the
// application's client ID, app.
// ref: decision 0020 § "Hosting across AWS and Azure"
func entraTrust(provider, host, objectID, app string) []byte {
	return []byte(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
	  "Principal":{"Federated":"` + provider + `"},"Action":"sts:AssumeRoleWithWebIdentity",
	  "Condition":{"StringEquals":{"` + host + `:sub":"` + objectID + `","` + host + `:aud":"` + identityfake.AzureClientID + `","` + host + `:oaud":"` + app + `"}}}]}`)
}

// azureHosted serves the server's Azure host, whose managed identity is
// mi, and an STS whose account holds an OIDC provider of its issuer
// listing the identity's client ID, with the installation's role trusting
// serverMI for a fresh application and the customer's role trusting the installation's
// role. The server asks for that application, or for another one when
// otherAudience is set. The SDK's chain finds no key.
func azureHosted(t *testing.T, mi string, otherAudience bool) (*awsfake.Fake, *identityfake.Fake, *aws.Client, string) {
	t.Helper()
	environment(t, false)
	host := identityfake.New(mi, "header", "1")
	hostSrv := host.Start()
	t.Cleanup(hostSrv.Close)
	for _, k := range []string{"AZURE_FEDERATED_TOKEN_FILE", "AZURE_CLIENT_ID", "MSI_ENDPOINT", "MSI_SECRET"} {
		t.Setenv(k, "")
	}
	t.Setenv("IDENTITY_ENDPOINT", hostSrv.URL+"/azure/msi/token")
	t.Setenv("IDENTITY_HEADER", "header")
	f := awsfake.New()
	f.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	app := newApp()
	audience := app
	if otherAudience {
		audience = newApp()
	}
	issuer := host.Issuer(identityfake.Azure)
	provider := f.AddOIDCProvider("333333333333", awsfake.OIDCProvider{URL: issuer, ClientIDs: []string{identityfake.AzureClientID}})
	if err := f.TrustWebIdentity(platformRole, entraTrust(provider, strings.TrimPrefix(issuer, "http://"), serverMI, app)); err != nil {
		t.Fatal(err)
	}
	f.AddRole(awsfake.Role{ARN: roleARN, Trusted: []string{platformRole}, ExternalID: "acme@*"})
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, host, aws.New(aws.Settings{
		STSEndpoint: srv.URL, Identity: aws.IdentityAzure, RoleARN: platformRole, Audience: audience,
	}, once), audience
}

func TestUnitAzureIdentity(t *testing.T) {
	f, host, c, app := azureHosted(t, serverMI, false)
	account, err := c.CallerAccount(t.Context())
	if err != nil || account != "333333333333" {
		t.Fatalf("CallerAccount = %q, %v", account, err)
	}
	if _, err := c.AssumeRole(t.Context(), input()); err != nil {
		t.Fatal(err)
	}
	calls := f.Calls()
	if len(calls) != 3 || calls[0].Action != "AssumeRoleWithWebIdentity" || calls[0].AccessKeyID != "" ||
		calls[0].SessionName != "infraweave-server" || !calls[0].Verified || calls[0].Claims.String("sub") != serverMI ||
		calls[2].AccessKeyID != calls[0].Issued.AccessKeyID {
		t.Fatalf("calls = %+v", calls)
	}
	if ids := host.Calls(); len(ids) != 1 || ids[0].Platform != identityfake.Azure || ids[0].Audience != app {
		t.Fatalf("managed identity calls = %+v", ids)
	}
}

func TestUnitAzureIdentityRefused(t *testing.T) {
	for name, c := range map[string]struct {
		mi            string
		otherAudience bool
		code          string
	}{
		"another identity": {otherMI, false, "AccessDenied"},
		"another audience": {serverMI, true, "AccessDenied"},
	} {
		t.Run(name, func(t *testing.T) {
			_, host, client, _ := azureHosted(t, c.mi, c.otherAudience)
			_, err := client.AssumeRole(t.Context(), input())
			var refused *aws.IdentityRefused
			if !errors.As(err, &refused) || refused.Code != c.code ||
				err.Error() != "aws: the server's Azure managed identity could not assume "+platformRole+": "+c.code {
				t.Fatalf("AssumeRole = %v", err)
			}
			if tok := host.Calls()[0].Token; tok == "" || strings.Contains(err.Error(), tok) {
				t.Fatal("the error holds the token, or none was issued")
			}
		})
	}
}

func TestUnitAzureSettingsValidate(t *testing.T) {
	const app = "11111111-2222-3333-4444-555555555555"
	for _, c := range []struct {
		s  aws.Settings
		ok bool
	}{
		{aws.Settings{Identity: aws.IdentityAzure, RoleARN: platformRole, Audience: app}, true},
		{aws.Settings{Identity: aws.IdentityAzure, RoleARN: platformRole}, false},
		{aws.Settings{Identity: aws.IdentityAzure, Audience: app}, false},
		{aws.Settings{Identity: aws.IdentityGCP, RoleARN: platformRole, Audience: app}, false},
		{aws.Settings{Audience: app}, false},
	} {
		if err := c.s.Validate(); (err == nil) != c.ok || err != nil && !errors.Is(err, aws.ErrSettings) {
			t.Errorf("%+v: %v", c.s, err)
		}
	}
}
