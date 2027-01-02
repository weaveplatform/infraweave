package postgres_test

import (
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
)

// phase answers the credentials of run's phase on the stack st for scope.
func (f *fixture) phase(t *testing.T, st kernel.ULID, run kernel.ULID, scope cloudapi.Scope) (cloudapi.Phase, error) {
	t.Helper()
	return f.svc.ForPhase(t.Context(), cloudapi.PhaseRequest{Account: f.acct, Stack: st, Run: run, Scope: scope})
}

// TestAccForPhase checks that a phase receives the credentials of the
// attachment that serves its side, assumed now with that side's external
// ID, the run's session name, the integration's duration and region, and
// the session tags of one that tags its sessions; that a side no
// attachment serves receives none; and that a worker's integration is
// answered as the assumption its worker makes, the server assuming
// nothing.
func TestAccForPhase(t *testing.T) {
	f := newFixture(t)
	run := kernel.NewULID()
	for _, scope := range []cloudapi.Scope{cloudapi.ScopeRead, cloudapi.ScopeWrite} {
		if p, err := f.phase(t, f.web.ID, run, scope); err != nil || p.Environment != nil || p.WorkerAssumptions != nil {
			t.Fatalf("%s with no attachment = %+v, %v", scope, p, err)
		}
	}
	reader := f.create(t, "reader", "team", integration.Input{
		Region: ptr("eu-west-1"), Duration: ptr[int32](1800), TagSession: true,
	})
	f.attach(t, reader, "web", true, false)
	attaching := len(f.roles.assumed)
	p, err := f.phase(t, f.web.ID, run, cloudapi.ScopeRead)
	if err != nil {
		t.Fatal(err)
	}
	n := strconv.Itoa(attaching + 1)
	want := []cloudapi.Variable{
		{Name: cloudapi.AWSAccessKeyID, Value: "ASIA" + n, Secret: true},
		{Name: cloudapi.AWSSecretAccessKey, Value: "secret" + n, Secret: true},
		{Name: cloudapi.AWSSecurityToken, Value: "token" + n, Secret: true},
		{Name: cloudapi.AWSSessionToken, Value: "token" + n, Secret: true},
	}
	if !slices.Equal(p.Environment, want) || p.WorkerAssumptions != nil {
		t.Fatalf("read = %+v", p)
	}
	got := f.roles.assumed[attaching]
	if got.RoleARN != reader.RoleARN || got.ExternalID != integration.ExternalID("acme", reader.ID, "web", integration.Read) ||
		got.SessionName != integration.SessionName(run, "web", "acme") || got.Duration != 30*time.Minute ||
		got.Region != "eu-west-1" || !maps.Equal(got.Tags, map[string]string{
		integration.TagRun: run.String(), integration.TagStack: "web", integration.TagSpace: "app",
	}) {
		t.Fatalf("assumed %+v", got)
	}
	if p, err := f.phase(t, f.web.ID, run, cloudapi.ScopeWrite); err != nil || p.Environment != nil {
		t.Fatalf("write with a read attachment alone = %+v, %v", p, err)
	}

	writer := f.create(t, "writer", "", integration.Input{})
	f.attach(t, writer, "web", false, true)
	if _, err := f.phase(t, f.web.ID, run, cloudapi.ScopeWrite); err != nil {
		t.Fatal(err)
	}
	got = f.roles.assumed[len(f.roles.assumed)-1]
	if got.RoleARN != writer.RoleARN || got.ExternalID != integration.ExternalID("acme", writer.ID, "web", integration.Write) ||
		got.Tags != nil || got.Region != "" || got.Duration != time.Hour {
		t.Fatalf("assumed %+v", got)
	}

	worker := f.create(t, "worker", "hidden", integration.Input{
		Worker: true, ExternalID: "ours", Duration: ptr[int32](7200), Region: ptr("us-east-2"), TagSession: true,
	})
	f.attach(t, worker, "db", true, true)
	before := len(f.roles.assumed)
	p, err = f.phase(t, f.data.ID, run, cloudapi.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.roles.assumed) != before || p.Environment != nil || len(p.WorkerAssumptions) != 1 {
		t.Fatalf("worker = %+v, assumed %d", p, len(f.roles.assumed)-before)
	}
	a := p.WorkerAssumptions[0]
	if a.Integration != worker.ID || a.IntegrationName != "worker" || a.RoleARN != worker.RoleARN ||
		a.AssumeWith != cloudapi.AssumeWithWorkerCredentials ||
		a.ExternalID != "ours" || a.SessionName != integration.SessionName(run, "db", "acme") ||
		a.DurationSeconds != 7200 || a.Region != "us-east-2" ||
		!maps.Equal(a.Tags, map[string]string{integration.TagRun: run.String(), integration.TagStack: "db", integration.TagSpace: "hidden"}) {
		t.Fatalf("worker assumption = %+v", a)
	}

	vars, err := f.svc.CredentialVariables(t.Context(), f.acct, []kernel.ULID{f.web.ID, f.data.ID, kernel.NewULID()})
	if err != nil || len(vars) != 2 || !slices.Equal(vars[f.web.ID], cloudapi.AWSVariables()) ||
		!slices.Equal(vars[f.data.ID], cloudapi.AWSVariables()) {
		t.Fatalf("variables = %v, %v", vars, err)
	}
}

// TestAccForPhaseComputedAndLegacy checks that an attachment computed from
// an autoattach label serves its side, and that a stack's legacy AWS role
// is assumed with the legacy external ID for either side.
func TestAccForPhaseComputedAndLegacy(t *testing.T) {
	f := newFixture(t)
	f.stacks.labels["web"] = []string{"prod"}
	run := kernel.NewULID()
	auto := f.create(t, "auto", "team", integration.Input{Autoattach: true, Labels: []string{"autoattach_write:prod"}})
	if _, err := f.phase(t, f.web.ID, run, cloudapi.ScopeWrite); err != nil {
		t.Fatal(err)
	}
	if got := f.roles.assumed[len(f.roles.assumed)-1]; got.ExternalID != integration.ExternalID("acme", auto.ID, "web", integration.Write) {
		t.Fatalf("assumed %+v", got)
	}
	if _, _, err := f.svc.SetLegacy(t.Context(), f.admin, "db", integration.LegacyInput{RoleARN: role("legacy")}); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []cloudapi.Scope{cloudapi.ScopeRead, cloudapi.ScopeWrite} {
		if _, err := f.phase(t, f.data.ID, run, scope); err != nil {
			t.Fatal(err)
		}
		if got := f.roles.assumed[len(f.roles.assumed)-1]; got.RoleARN != role("legacy") ||
			got.ExternalID != integration.LegacyExternalID("acme", "db") {
			t.Fatalf("%s assumed %+v", scope, got)
		}
	}
	vars, err := f.svc.CredentialVariables(t.Context(), f.acct, []kernel.ULID{f.web.ID})
	if err != nil || !slices.Equal(vars[f.web.ID], cloudapi.AWSVariables()) {
		t.Fatalf("variables = %v, %v", vars, err)
	}
}

// TestAccForPhaseRefused checks that a role that refuses the server at a
// handover answers a *kernel.Invalid naming the integration, STS's code,
// the trust text and STS's message, and that a scope that is
// neither side and each failed read are errors.
func TestAccForPhaseRefused(t *testing.T) {
	f := newFixture(t)
	run := kernel.NewULID()
	i := f.create(t, "deploy", "team", integration.Input{})
	f.attach(t, i, "web", true, true)
	f.roles.trusted[i.RoleARN] = nil
	_, err := f.phase(t, f.web.ID, run, cloudapi.ScopeRead)
	inv, ok := errors.AsType[*kernel.Invalid](err)
	if !ok || !strings.Contains(inv.Detail, "AWS integration deploy") || !strings.Contains(inv.Detail, "AccessDenied") ||
		!strings.Contains(inv.Detail, integration.TrustDetail) || !strings.Contains(inv.Detail, "not authorized") {
		t.Fatalf("err = %v", err)
	}
	docs, in := f.raised.take()
	want := internalerror.Document{
		Error: "The AWS role of a run could not be assumed.", Message: inv.Detail, Severity: internalerror.Error, Code: "cloud.aws_role",
		Component: internalerror.Component{Kind: internalerror.AWSIntegration, ID: i.ID}, Cause: internalerror.Integration,
	}
	if len(docs) != 1 || docs[0].Run == nil || *docs[0].Run != run || in[0] != i.Space.String() {
		t.Fatalf("reported %+v in %v, want the refusal of run %s in %s", docs, in, run, i.Space)
	}
	if docs[0].Run = nil; docs[0] != want {
		t.Errorf("reported %+v\nwant %+v", docs[0], want)
	}
	// The run keeps STS's answer when its report is lost.
	f.raised.err = errBroken
	if _, err := f.phase(t, f.web.ID, run, cloudapi.ScopeRead); err == nil || err.Error() != inv.Error() {
		t.Errorf("without its report the phase fails with %v", err)
	}
	f.raised.err = nil
	f.raised.take()
	if _, err := f.phase(t, f.web.ID, run, "admin"); err == nil {
		t.Fatal("a scope that is neither side succeeded")
	}
	f.roles.err = errBroken
	if _, err := f.phase(t, f.web.ID, run, cloudapi.ScopeRead); !errors.Is(err, errBroken) {
		t.Fatalf("err = %v", err)
	}
	if docs, _ := f.raised.take(); len(docs) != 0 {
		t.Errorf("a failure the next handover may not have is reported: %+v", docs)
	}
	f.roles.err = nil
	f.accountsBroken(t)
	if _, err := f.phase(t, f.web.ID, run, cloudapi.ScopeRead); !errors.Is(err, errBroken) {
		t.Fatalf("accounts: err = %v", err)
	}
	f.spaces.err = errBroken
	if _, err := f.phase(t, f.web.ID, run, cloudapi.ScopeRead); !errors.Is(err, errBroken) {
		t.Fatalf("spaces: err = %v", err)
	}
	if _, err := f.svc.CredentialVariables(t.Context(), f.acct, []kernel.ULID{f.web.ID}); !errors.Is(err, errBroken) {
		t.Fatalf("variables: err = %v", err)
	}
	f.spaces.err = nil
	f.stacks.err = errBroken
	if _, err := f.phase(t, f.web.ID, run, cloudapi.ScopeRead); !errors.Is(err, errBroken) {
		t.Fatalf("stacks: err = %v", err)
	}
}

// TestAccForPhaseModule checks that a module's run receives the
// credentials of the module's integrations as a stack's run receives a
// stack's: its AWS role assumed with the module's external ID of the
// side, the session named for the module and the session tagged with the
// module's slug in the stack's place; the side no attachment serves
// receiving nothing; a worker identity Azure integration answering the
// exchange its worker makes with the identity of the module's pool; and
// a federated credential one the variables that point the run's tool at
// its OIDC token. A request names a stack or a module, never both or
// neither.
func TestAccForPhaseModule(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	run := kernel.NewULID()
	const oid = "aaaaaaaa-0000-0000-0000-000000000003"
	pool := f.pools.declare("blue", managed(oid))
	reg, m := f.bindModule(t, "terraform-aws-vpc", "team")
	m.WorkerPool = &pool
	reg.all[m.Slug] = m
	module := func(id kernel.ULID, scope cloudapi.Scope) (cloudapi.Phase, error) {
		return f.svc.ForPhase(ctx, cloudapi.PhaseRequest{Account: f.acct, Module: &id, Run: run, Scope: scope})
	}

	deploy := f.create(t, "deploy", "team", integration.Input{TagSession: true})
	// The external ID is <account slug>@<integration ULID>@<module
	// slug>@<read or write>, and the session name <run ULID>@<module
	// slug>@<account slug>.
	//
	// ref: decision 0006 "AWS external ID and session name"
	external := "acme@" + deploy.ID.String() + "@terraform-aws-vpc@write"
	f.roles.trusted[deploy.RoleARN] = []string{external}
	f.attach(t, deploy, "terraform-aws-vpc", false, true)
	p, err := module(m.ID, cloudapi.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	if names := variableNames(p.Environment); !slices.Equal(names, cloudapi.AWSVariables()) || p.WorkerAssumptions != nil {
		t.Fatalf("write = %v, %+v", names, p.WorkerAssumptions)
	}
	got := f.roles.assumed[len(f.roles.assumed)-1]
	if got.RoleARN != deploy.RoleARN || got.ExternalID != external ||
		got.SessionName != run.String()+"@terraform-aws-vpc@acme" || !maps.Equal(got.Tags, map[string]string{
		integration.TagRun: run.String(), integration.TagStack: "terraform-aws-vpc", integration.TagSpace: "team",
	}) {
		t.Fatalf("assumed %+v", got)
	}
	if p, err := module(m.ID, cloudapi.ScopeRead); err != nil || p.Environment != nil || p.WorkerAssumptions != nil {
		t.Fatalf("read with a write attachment alone = %+v, %v", p, err)
	}

	worker := f.createAzure(t, "prod", "team", integration.AzureInput{Credential: integration.CredentialWorkerIdentity})
	f.attachAzure(t, worker, "terraform-aws-vpc", false, true, nil)
	if got := f.subjects(worker.ObjectID); !slices.Equal(got, []string{oid}) {
		t.Fatalf("the application trusts %v, want the identity of the module's pool", got)
	}
	p, err = module(m.ID, cloudapi.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	want := cloudapi.AzureExchange{
		Integration: worker.ID, IntegrationName: "prod", TenantID: customer, ClientID: worker.ApplicationID,
		Provider: cloudapi.IdentityAzureManaged,
	}
	if p.AzureExchange == nil || *p.AzureExchange != want {
		t.Fatalf("exchange %+v", p.AzureExchange)
	}
	if names := variableNames(p.Environment); !slices.Contains(names, cloudapi.ARMUseOIDC) ||
		!slices.Contains(names, cloudapi.ARMClientID) || !slices.Contains(names, cloudapi.AWSAccessKeyID) {
		t.Fatalf("write = %v", names)
	}

	// A module on the public pool has no identity for its worker to
	// exchange.
	public := cloudapi.ModuleTarget{ID: kernel.NewULID(), Slug: "terraform-aws-dns", Name: "dns", Space: f.sp["team"]}
	reg.all[public.Slug] = public
	f.attachAzure(t, worker, public.Slug, false, true, nil)
	_, err = module(public.ID, cloudapi.ScopeWrite)
	if inv, ok := errors.AsType[*kernel.Invalid](err); !ok || !strings.Contains(inv.Detail, "module terraform-aws-dns") ||
		!strings.Contains(inv.Detail, "Azure integration prod") {
		t.Fatalf("public pool: %v", err)
	}

	federated := f.createAzure(t, "fed", "team", integration.AzureInput{Credential: integration.CredentialFederated})
	other := cloudapi.ModuleTarget{ID: kernel.NewULID(), Slug: "terraform-aws-iam", Name: "iam", Space: f.sp["team"]}
	reg.all[other.Slug] = other
	f.attachAzure(t, federated, other.Slug, false, true, ptr(sub1))
	p, err = module(other.ID, cloudapi.ScopeWrite)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, v := range p.Environment {
		env[v.Name] = v.Value
	}
	if p.AzureExchange != nil || !maps.Equal(env, map[string]string{
		cloudapi.ARMClientID: federated.ApplicationID, cloudapi.ARMTenantID: customer,
		cloudapi.ARMSubscriptionID: sub1, cloudapi.ARMUseOIDC: "true",
		cloudapi.ARMOIDCTokenFilePath: cloudapi.OIDCTokenPath,
	}) {
		t.Fatalf("federated = %v, exchange %+v", env, p.AzureExchange)
	}

	if _, err := f.svc.ForPhase(ctx, cloudapi.PhaseRequest{
		Account: f.acct, Stack: f.web.ID, Module: &m.ID, Run: run, Scope: cloudapi.ScopeWrite,
	}); err == nil {
		t.Error("a request naming a stack and a module succeeded")
	}
	if _, err := f.svc.ForPhase(ctx, cloudapi.PhaseRequest{Account: f.acct, Run: run, Scope: cloudapi.ScopeWrite}); err == nil {
		t.Error("a request naming neither a stack nor a module succeeded")
	}
	if _, err := module(kernel.NewULID(), cloudapi.ScopeWrite); !errors.Is(err, cloudapi.ErrNoModule) {
		t.Errorf("an absent module: %v", err)
	}
}

// variableNames are the names of vars, sorted.
func variableNames(vars []cloudapi.Variable) []string {
	out := make([]string, len(vars))
	for n, v := range vars {
		out[n] = v.Name
	}
	slices.Sort(out)
	return out
}
