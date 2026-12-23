package pg_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
	"github.com/weaveplatform/infraweave/internal/workers/internal/core/pool"
)

const azureIssuer = "https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/v2.0"

// aksIssuer is an AKS cluster's OIDC issuer, whose trailing slash its
// tokens carry in iss, so a pool keeps it.
const aksIssuer = "https://oidc.example.test/11111111-2222-3333-4444-555555555555/66666666-7777-8888-9999-000000000000/"

// TestAccPoolIdentity checks that a pool declares, changes and drops the
// identity its workers hold, a managed identity's object ID stored in
// lower case, and that PoolIdentities answers each of the account's pools
// among those asked once, without one it lacks.
func TestAccPoolIdentity(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	p, err := f.svc.Create(ctx, f.admin, pool.Input{Name: "Azure", Identity: &workersapi.WorkerIdentity{
		Provider: workersapi.IdentityAzureManaged, Issuer: azureIssuer, Subject: "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE",
	}}, f.csr)
	if err != nil {
		t.Fatal(err)
	}
	want := workersapi.WorkerIdentity{
		Provider: workersapi.IdentityAzureManaged, Issuer: azureIssuer, Subject: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
	}
	if got, err := f.store.Get(ctx, f.acct, p.ID, false); err != nil || got.Identity == nil || *got.Identity != want {
		t.Fatalf("stored %+v, %v", got.Identity, err)
	}
	bare, err := f.svc.Create(ctx, f.admin, pool.Input{Name: "Bare"}, f.csr)
	if err != nil || bare.Identity != nil {
		t.Fatalf("bare %+v, %v", bare.Identity, err)
	}
	gone := kernel.NewULID()
	ids, err := f.svc.PoolIdentities(ctx, f.acct, []kernel.ULID{p.ID, bare.ID, p.ID, gone})
	if err != nil || len(ids) != 2 || ids[p.ID].Name != "Azure" || *ids[p.ID].Identity != want ||
		ids[bare.ID].Identity != nil || ids[bare.ID].ID != bare.ID {
		t.Fatalf("identities %+v, %v", ids, err)
	}

	gcp := workersapi.WorkerIdentity{
		Provider: workersapi.IdentityGCPServiceAccount, Issuer: "https://accounts.google.com", Subject: "1234567890",
	}
	up, err := f.svc.Update(ctx, f.admin, p.ID.String(), kernel.Expect{}, pool.Input{Name: "Azure", Identity: &gcp})
	if err != nil || up.Identity == nil || *up.Identity != gcp {
		t.Fatalf("updated %+v, %v", up.Identity, err)
	}
	role := workersapi.WorkerIdentity{
		Provider: workersapi.IdentityAWSRole, Issuer: "https://0f1e2d3c.tokens.sts.global.api.aws",
		Subject: "arn:aws:iam::444444444444:role/workers",
	}
	up, err = f.svc.Update(ctx, f.admin, p.ID.String(), kernel.Expect{}, pool.Input{Name: "Azure", Identity: &role})
	if err != nil || up.Identity == nil || *up.Identity != role {
		t.Fatalf("updated %+v, %v", up.Identity, err)
	}
	cluster := workersapi.WorkerIdentity{
		Provider: workersapi.IdentityKubernetesServiceAccount, Issuer: aksIssuer,
		Subject: "system:serviceaccount:iw-workers:workers-worker-controller",
	}
	up, err = f.svc.Update(ctx, f.admin, p.ID.String(), kernel.Expect{}, pool.Input{Name: "Azure", Identity: &cluster})
	if err != nil || up.Identity == nil || *up.Identity != cluster {
		t.Fatalf("updated %+v, %v", up.Identity, err)
	}
	if up, err = f.svc.Update(ctx, f.admin, p.ID.String(), kernel.Expect{}, pool.Input{Name: "Azure"}); err != nil ||
		up.Identity != nil {
		t.Fatalf("dropped %+v, %v", up.Identity, err)
	}
	if ids, err := f.svc.PoolIdentities(ctx, kernel.NewAccountID(), []kernel.ULID{p.ID}); err != nil || len(ids) != 0 {
		t.Fatalf("another account's %+v, %v", ids, err)
	}
	if _, err := pool.New(f.deps).PoolIdentities(ctx, f.acct, []kernel.ULID{{}}); err != nil {
		t.Fatalf("the zero ID: %v", err)
	}
}

// TestAccPoolIdentityRefusals checks that an identity a federated
// credential could not trust is refused, naming each field, and that a
// store that cannot be read fails PoolIdentities.
func TestAccPoolIdentityRefusals(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	long := "https://issuer.example/" + strings.Repeat("a", 600)
	for _, c := range []struct {
		name string
		id   workersapi.WorkerIdentity
		want []string
	}{
		{"no provider", workersapi.WorkerIdentity{Issuer: azureIssuer, Subject: "x"}, []string{"/identity/provider"}},
		{
			"the name Google Cloud's provider does not have",
			workersapi.WorkerIdentity{Provider: "GOOGLE_SERVICE_ACCOUNT", Issuer: "https://accounts.google.com", Subject: "1"},
			[]string{"/identity/provider"},
		},
		{
			"not a GUID",
			workersapi.WorkerIdentity{Provider: workersapi.IdentityAzureManaged, Issuer: azureIssuer, Subject: "x"},
			[]string{"/identity/subject"},
		},
		{"not numerals", workersapi.WorkerIdentity{
			Provider: workersapi.IdentityGCPServiceAccount, Issuer: "https://accounts.google.com", Subject: "sa@x.iam",
		}, []string{"/identity/subject"}},
		{"not a role's ARN", workersapi.WorkerIdentity{
			Provider: workersapi.IdentityAWSRole, Issuer: "https://0f1e2d3c.tokens.sts.global.api.aws",
			Subject: "arn:aws:sts::444444444444:assumed-role/workers/session",
		}, []string{"/identity/subject"}},
		{"not a service account's subject", workersapi.WorkerIdentity{
			Provider: workersapi.IdentityKubernetesServiceAccount, Issuer: aksIssuer, Subject: "iw-workers:workers",
		}, []string{"/identity/subject"}},
		{"a service account without a namespace", workersapi.WorkerIdentity{
			Provider: workersapi.IdentityKubernetesServiceAccount, Issuer: aksIssuer, Subject: "system:serviceaccount:workers",
		}, []string{"/identity/subject"}},
		{"a name Kubernetes gives no service account", workersapi.WorkerIdentity{
			Provider: workersapi.IdentityKubernetesServiceAccount, Issuer: aksIssuer, Subject: "system:serviceaccount:iw-workers:Workers",
		}, []string{"/identity/subject"}},
		{"a cluster's issuer that is no URL", workersapi.WorkerIdentity{
			Provider: workersapi.IdentityKubernetesServiceAccount, Issuer: "oidc.example.test/", Subject: "system:serviceaccount:iw-workers:workers",
		}, []string{"/identity/issuer"}},
		{"not a URL", workersapi.WorkerIdentity{
			Provider: workersapi.IdentityGCPServiceAccount, Issuer: "accounts.google.com",
			Subject: "1",
		}, []string{"/identity/issuer"}},
		{
			"too long",
			workersapi.WorkerIdentity{Provider: workersapi.IdentityGCPServiceAccount, Issuer: long, Subject: "1"},
			[]string{"/identity/issuer"},
		},
		{"unparsable", workersapi.WorkerIdentity{
			Provider: workersapi.IdentityGCPServiceAccount, Issuer: "https://%zz",
			Subject: "1",
		}, []string{"/identity/issuer"}},
	} {
		_, err := f.svc.Create(ctx, f.admin, pool.Input{Name: c.name, Identity: &c.id}, f.csr)
		invalid, ok := errors.AsType[*kernel.Invalid](err)
		if !ok {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		got := make([]string, 0, len(invalid.Errors))
		for _, e := range invalid.Errors {
			got = append(got, e.Pointer)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	f.db.Close()
	if _, err := f.svc.PoolIdentities(ctx, f.acct, []kernel.ULID{kernel.NewULID()}); err == nil {
		t.Fatal("a closed store answered")
	}
}
