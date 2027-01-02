package postgres_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// api adds stack api in space app beside web, and answers it.
func (f *fixture) api() stacksapi.Stack {
	st := stacksapi.Stack{ID: kernel.NewULID(), Account: f.acct, Slug: "api", Name: "API", Space: f.sp["app"]}
	f.stacks.mu.Lock()
	defer f.stacks.mu.Unlock()
	f.stacks.all["api"] = st
	return st
}

// managed is an Azure managed identity of the workers' tenant by object ID.
func managed(oid string) *workersapi.WorkerIdentity {
	return &workersapi.WorkerIdentity{
		Provider: workersapi.IdentityAzureManaged,
		Issuer:   "https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/v2.0", Subject: oid,
	}
}

// subjects are the subjects of the application's federated credentials
// that the installation added, sorted.
func (f *fixture) subjects(objectID string) []string {
	var out []string
	for _, c := range f.apps.credsOf(objectID) {
		if strings.HasPrefix(c.Name, "infraweave-") {
			out = append(out, c.Subject)
		}
	}
	slices.Sort(out)
	return out
}

// TestAccAzureWorkerIdentity checks that a worker identity integration's
// application holds no password and one federated credential per
// identity the pools of its attached stacks declare, shared by pools that
// declare the same one; that a phase receives the application, the
// tenant and ARM_USE_OIDC with the exchange its worker makes, naming the
// pool's provider; that maintenance follows a pool's identity; and that
// switching type removes the pools' credentials.
func TestAccAzureWorkerIdentity(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	const oid1, oid2 = "aaaaaaaa-0000-0000-0000-000000000001", "aaaaaaaa-0000-0000-0000-000000000002"
	blue := f.pools.declare("blue", managed(oid1))
	green := f.pools.declare("green", managed(oid1))
	f.stacks.runOn("web", blue)
	api := f.api()
	f.stacks.runOn("api", green)
	i := f.createAzure(t, "prod", "acme", integration.AzureInput{Credential: integration.CredentialWorkerIdentity})
	if i.Credential != integration.CredentialWorkerIdentity || i.SecretKeyID != "" || len(f.apps.passwordsOf(i.ObjectID)) != 0 {
		t.Fatalf("created %+v", i)
	}
	f.attachAzure(t, i, "web", true, true, nil)
	f.attachAzure(t, i, "api", true, false, nil)
	creds := f.apps.credsOf(i.ObjectID)
	if len(creds) != 1 || creds[0].Subject != oid1 || creds[0].Issuer != managed(oid1).Issuer ||
		creds[0].Audience != integration.TokenExchangeAudience || !strings.HasPrefix(creds[0].Name, "infraweave-") {
		t.Fatalf("credentials %+v", creds)
	}

	p, err := f.phase(t, f.web.ID, kernel.NewULID(), cloudapi.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	want := &cloudapi.AzureExchange{
		Integration: i.ID, IntegrationName: "prod", TenantID: customer, ClientID: i.ApplicationID,
		Provider: cloudapi.IdentityAzureManaged,
	}
	if p.AzureExchange == nil || *p.AzureExchange != *want {
		t.Fatalf("exchange %+v", p.AzureExchange)
	}
	env := map[string]cloudapi.Variable{}
	for _, v := range p.Environment {
		env[v.Name] = v
	}
	if len(env) != 3 || env[cloudapi.ARMUseOIDC].Value != "true" || env[cloudapi.ARMClientID].Value != i.ApplicationID ||
		env[cloudapi.ARMTenantID].Value != customer {
		t.Fatalf("write = %+v", env)
	}
	vars, err := f.svc.CredentialVariables(ctx, f.acct, []kernel.ULID{f.web.ID})
	if err != nil || !slices.Equal(vars[f.web.ID], []string{
		cloudapi.ARMClientID, cloudapi.ARMOIDCToken, cloudapi.ARMTenantID, cloudapi.ARMUseOIDC,
	}) {
		t.Fatalf("variables = %v, %v", vars, err)
	}

	// A Google service account names its provider in the exchange, and
	// maintenance adds its credential and drops the one no pool declares.
	f.pools.declare("green", &workersapi.WorkerIdentity{
		Provider: workersapi.IdentityGCPServiceAccount, Issuer: "https://accounts.google.com", Subject: "1234567890",
	})
	f.pools.declare("blue", managed(oid2))
	if _, err := f.maintain(t); err != nil {
		t.Fatal(err)
	}
	if got := f.subjects(i.ObjectID); !slices.Equal(got, []string{"1234567890", oid2}) {
		t.Fatalf("maintained subjects %v", got)
	}
	if p, err := f.phase(t, api.ID, kernel.NewULID(), cloudapi.ScopeRead); err != nil ||
		p.AzureExchange == nil || p.AzureExchange.Provider != cloudapi.IdentityGCPServiceAccount {
		t.Fatalf("read on api: %+v, %v", p.AzureExchange, err)
	}

	// An AKS cluster's service account is trusted by its cluster's issuer
	// with the trailing slash its tokens carry, which Entra matches exactly.
	cluster := &workersapi.WorkerIdentity{
		Provider: workersapi.IdentityKubernetesServiceAccount, Issuer: "https://oidc.example.test/cluster/",
		Subject: "system:serviceaccount:iw-workers:workers-worker-controller",
	}
	f.pools.declare("green", cluster)
	if _, err := f.maintain(t); err != nil {
		t.Fatal(err)
	}
	if got := f.subjects(i.ObjectID); !slices.Equal(got, []string{oid2, cluster.Subject}) {
		t.Fatalf("maintained subjects %v", got)
	}
	if !slices.ContainsFunc(f.apps.credsOf(i.ObjectID), func(c integration.FederatedCredential) bool {
		return c.Issuer == cluster.Issuer && c.Subject == cluster.Subject && c.Audience == integration.TokenExchangeAudience
	}) {
		t.Fatalf("credentials %+v", f.apps.credsOf(i.ObjectID))
	}
	if p, err := f.phase(t, api.ID, kernel.NewULID(), cloudapi.ScopeRead); err != nil ||
		p.AzureExchange == nil || p.AzureExchange.Provider != cloudapi.IdentityKubernetesServiceAccount {
		t.Fatalf("read on api: %+v, %v", p.AzureExchange, err)
	}

	// Back to a client secret: the pools' credentials go.
	if _, err := f.svc.UpdateAzure(ctx, f.admin, i.ID.String(), kernel.Expect{}, integration.AzureInput{
		Name: "prod", Space: "acme", Credential: integration.CredentialClientSecret,
	}); err != nil {
		t.Fatal(err)
	}
	if got := f.subjects(i.ObjectID); len(got) != 0 {
		t.Fatalf("subjects after the switch %v", got)
	}
	// And to the workers' identities again: the passwords go.
	if _, err := f.svc.UpdateAzure(ctx, f.admin, i.ID.String(), kernel.Expect{}, integration.AzureInput{
		Name: "prod", Space: "acme", Credential: integration.CredentialWorkerIdentity,
	}); err != nil {
		t.Fatal(err)
	}
	if len(f.apps.passwordsOf(i.ObjectID)) != 0 || len(f.subjects(i.ObjectID)) != 2 {
		t.Fatalf("passwords %v, credentials %+v", f.apps.passwordsOf(i.ObjectID), f.apps.credsOf(i.ObjectID))
	}
}

// TestAccAzureWorkerIdentityRefusals checks that a phase on the public
// pool, or on a pool declaring no identity, fails naming the integration
// and the pool; that more worker identities than Entra holds refuse the
// attachment that would need them; and that an unreadable pool fails the
// attachment and the phase.
func TestAccAzureWorkerIdentityRefusals(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	i := f.createAzure(t, "prod", "acme", integration.AzureInput{Credential: integration.CredentialWorkerIdentity})
	f.attachAzure(t, i, "web", true, true, nil)
	for _, c := range []struct {
		name string
		pool kernel.ULID
		want string
	}{
		{"public", kernel.ULID{}, "stack web runs on the public worker pool, which declares none."},
		{"undeclared", f.pools.declare("bare", nil), "worker pool bare declares no identity."},
		{"unknown", kernel.NewULID(), "declares no identity."},
	} {
		f.stacks.runOn("web", c.pool)
		_, err := f.phase(t, f.web.ID, kernel.NewULID(), cloudapi.ScopeRead)
		var invalid *kernel.Invalid
		if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "Azure integration prod trusts the identity") ||
			!strings.HasSuffix(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}

	// Twenty-one identities need more credentials than Entra holds.
	f.stacks.mu.Lock()
	for n := range 21 {
		slug := fmt.Sprintf("s%d", n)
		f.stacks.all[slug] = stacksapi.Stack{ID: kernel.NewULID(), Account: f.acct, Slug: slug, Name: slug, Space: f.sp["app"]}
	}
	f.stacks.mu.Unlock()
	for n := range 21 {
		slug := fmt.Sprintf("s%d", n)
		f.stacks.runOn(slug, f.pools.declare(slug, managed(fmt.Sprintf("bbbbbbbb-0000-0000-0000-%012d", n))))
		_, _, err := f.svc.AttachAzure(ctx, f.admin, slug, i.ID.String(), true, false, nil)
		if n < integration.MaxFederatedCredentials && err != nil {
			t.Fatalf("%s: %v", slug, err)
		}
		if n == integration.MaxFederatedCredentials && (!isConflict(err) || !strings.Contains(err.Error(), "21 federated credentials")) {
			t.Fatalf("a 21st identity: %v", err)
		}
	}
	if n := len(f.subjects(i.ObjectID)); n != integration.MaxFederatedCredentials {
		t.Fatalf("%d credentials", n)
	}

	f.pools.mu.Lock()
	f.pools.err = errBroken
	f.pools.mu.Unlock()
	f.api()
	if _, _, err := f.svc.AttachAzure(ctx, f.admin, "api", i.ID.String(), true, false, nil); !errors.Is(err, errBroken) {
		t.Fatalf("a broken pool read at attach: %v", err)
	}
	f.stacks.runOn("web", f.pools.declare("again", managed("cccccccc-0000-0000-0000-000000000000")))
	if _, err := f.phase(t, f.web.ID, kernel.NewULID(), cloudapi.ScopeRead); !errors.Is(err, errBroken) {
		t.Fatalf("a broken pool read at a phase: %v", err)
	}
	f.pools.mu.Lock()
	f.pools.err = nil
	f.pools.mu.Unlock()
	f.stacks.mu.Lock()
	f.stacks.err = errBroken
	f.stacks.mu.Unlock()
	if _, err := f.maintain(t); !errors.Is(err, errBroken) {
		t.Fatalf("a broken stack read at maintenance: %v", err)
	}
}
