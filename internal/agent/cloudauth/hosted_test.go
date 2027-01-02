package cloudauth

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/agent/workeridentity"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/aws/awsfake"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
)

// The launcher's own role on Azure, which trusts the workers' managed
// identity, and that identity's object ID.
const (
	azureRoleARN = "arn:aws:iam::333333333333:role/azure-workers"
	workersMI    = "bbbbbbbb-0000-4000-8000-000000000001"
)

// newApp is a fresh Entra application client ID: azidentity caches a
// managed identity's tokens by resource across the credentials of one
// process, so each test asks for an audience of its own.
func newApp() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b) // crypto/rand does not fail
	return fmt.Sprintf("22222222-3333-4444-5555-%x", b)
}

// managedFixture is a fake STS whose account holds an IAM OIDC provider of
// the host's managed identity issuer listing the identity's client ID, whose launcher role trusts
// workersMI for app and whose customer's role trusts the launcher role
// with the external ID "ours", and the launcher's host, whose managed
// identity is mi.
func managedFixture(t *testing.T, mi, app string) (*fixture, *identityfake.Fake) {
	t.Helper()
	host := identityfake.New(mi, "header", "1")
	hostSrv := host.Start()
	t.Cleanup(hostSrv.Close)
	for _, k := range []string{"AZURE_FEDERATED_TOKEN_FILE", "AZURE_CLIENT_ID", "MSI_ENDPOINT", "MSI_SECRET"} {
		t.Setenv(k, "")
	}
	t.Setenv("IDENTITY_ENDPOINT", hostSrv.URL+"/azure/msi/token")
	t.Setenv("IDENTITY_HEADER", "header")
	f := newFixture(t)
	f.fake.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	issuer := host.Issuer(identityfake.Azure)
	provider := f.fake.AddOIDCProvider("333333333333", awsfake.OIDCProvider{URL: issuer, ClientIDs: []string{identityfake.AzureClientID}})
	h := strings.TrimPrefix(issuer, "http://")
	if err := f.fake.TrustWebIdentity(azureRoleARN, []byte(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
	  "Principal":{"Federated":"`+provider+`"},"Action":"sts:AssumeRoleWithWebIdentity",
	  "Condition":{"StringEquals":{"`+h+`:sub":"`+workersMI+`","`+h+`:aud":"`+identityfake.AzureClientID+`","`+h+`:oaud":"`+app+`"}}}]}`)); err != nil {
		t.Fatal(err)
	}
	f.fake.AddRole(awsfake.Role{ARN: roleARN, Trusted: []string{azureRoleARN}, ExternalID: "ours", MaxDuration: 12 * time.Hour})
	return f, host
}

func (f *fixture) azureAssumer(audience string) *Assumer {
	return f.hostedAssumer(HostRole{
		RoleARN: azureRoleARN, Audience: audience, Holder: AzureHolder, Src: workeridentity.NewAzure(nil),
	})
}

func TestUnitAssumeWithAzureIdentity(t *testing.T) {
	app := newApp()
	f, host := managedFixture(t, workersMI, app)
	as := worker("ours")
	as.DurationSeconds = 3600
	got, err := f.azureAssumer(app).Assume(t.Context(), []wire.RunSpecCloudAssumption{as}, "")
	if err != nil {
		t.Fatal(err)
	}
	calls := f.fake.Calls()
	if len(calls) != 2 || calls[0].Action != "AssumeRoleWithWebIdentity" || calls[0].RoleARN != azureRoleARN ||
		calls[0].SessionName != "infraweave-launcher" || !calls[0].Verified || calls[0].Claims.String("sub") != workersMI {
		t.Fatalf("calls = %+v", calls)
	}
	if c := calls[1]; c.Action != "AssumeRole" || c.AccessKeyID != calls[0].Issued.AccessKeyID || got[AccessKeyID] != c.Issued.AccessKeyID {
		t.Fatalf("the integration's role was assumed as %+v", c)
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
		"another identity": {"bbbbbbbb-0000-4000-8000-000000000002", false, "AccessDenied"},
		"another audience": {workersMI, true, "AccessDenied"},
	} {
		t.Run(name, func(t *testing.T) {
			app := newApp()
			f, host := managedFixture(t, c.mi, app)
			audience := app
			if c.otherAudience {
				audience = newApp()
			}
			_, err := f.azureAssumer(audience).Assume(t.Context(), []wire.RunSpecCloudAssumption{worker("ours")}, "")
			var failed *Failed
			want := "AWS integration Worker could not assume role " + roleARN + ": the launcher's Azure managed identity " +
				"could not assume its AWS role " + azureRoleARN + ": " + c.code + ": "
			if !errors.As(err, &failed) || failed.Code != c.code || !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("Assume = %v", err)
			}
			if tok := host.Calls()[0].Token; tok == "" || strings.Contains(err.Error(), tok) {
				t.Fatal("the error holds the token, or none was issued")
			}
		})
	}
}

func TestUnitHostTokenEmpty(t *testing.T) {
	empty := hostToken{h: &HostRole{Src: emptySource{}}}
	if _, err := empty.GetIdentityToken(); !errors.Is(err, workeridentity.ErrEmpty) {
		t.Fatalf("GetIdentityToken = %v", err)
	}
}

type emptySource struct{}

func (emptySource) Token(context.Context, string) (string, error) { return "", nil }

// STS refuses a token whose azp its provider does not list, although the
// provider lists its aud, and only the token's own claims tell that from
// another refusal.
func TestUnitAHostIdentitySTSRefusesSaysWhatSTSSaid(t *testing.T) {
	app := newApp()
	f, host := managedFixture(t, workersMI, app)
	f.fake.AddOIDCProvider("333333333333", awsfake.OIDCProvider{URL: host.Issuer(identityfake.Azure), ClientIDs: []string{app}})
	_, err := f.azureAssumer(app).Assume(t.Context(), []wire.RunSpecCloudAssumption{worker("ours")}, "")
	var failed *Failed
	if !errors.As(err, &failed) || failed.Code != "InvalidIdentityToken" || !strings.Contains(err.Error(), ": InvalidIdentityToken: ") {
		t.Fatalf("Assume = %v", err)
	}
	if tok := host.Calls()[0].Token; tok == "" || strings.Contains(err.Error(), tok) {
		t.Fatalf("the failure holds the token: %v", err)
	}
	if p := failed.Presented; p == nil || p.Issuer != host.Issuer(identityfake.Azure) || p.Audience != app || p.Asked != app ||
		p.AuthorizedParty != identityfake.AzureClientID || p.Version != "2.0" {
		t.Fatalf("the failure describes the refused token as %+v", p)
	}
}
