package postgres_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/postgres"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// azureGet reads the integration id as it is stored.
func (f *fixture) azureGet(t *testing.T, id kernel.ULID) integration.AzureIntegration {
	t.Helper()
	i, err := postgres.NewAzure(f.db, f.keys).Get(t.Context(), f.acct, id, integration.NoLock)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

// env is the phase's environment by name, failing the test on an error.
func (f *fixture) env(t *testing.T, st kernel.ULID, scope cloudapi.Scope) map[string]cloudapi.Variable {
	t.Helper()
	p, err := f.phase(t, st, kernel.NewULID(), scope)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]cloudapi.Variable{}
	for _, v := range p.Environment {
		out[v.Name] = v
	}
	return out
}

// maintain runs one maintenance pass at f.now.
func (f *fixture) maintain(t *testing.T) ([]integration.Failing, error) {
	t.Helper()
	return f.svc.MaintainAzure(t.Context())
}

// TestAccAzureClientSecret checks that a client secret integration's
// application gets a password at create, sealed in its row, and that a
// phase on the side an attachment serves receives the application, the
// tenant, the subscription of the attachment or else the default, and the
// secret as a secret; that the first handover records the service
// principal; and that the computed variables name what runs receive.
func TestAccAzureClientSecret(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	i := f.createAzure(t, "prod", "team", integration.AzureInput{DefaultSubscription: ptr(sub2)})
	if i.Credential != integration.CredentialClientSecret || i.SecretKeyID != "key-1" || i.SecretAt == nil ||
		!i.SecretAt.Equal(f.now) {
		t.Fatalf("created %+v", i)
	}
	if got := f.apps.passwordsOf(i.ObjectID); !slices.Equal(got, []string{"key-1"}) {
		t.Fatalf("passwords %v", got)
	}
	var sealed []byte
	if err := f.db.QueryRow(ctx, `SELECT client_secret_sealed FROM azure_integrations WHERE id = $1`,
		i.ID).Scan(&sealed); err != nil || len(sealed) == 0 || bytes.Contains(sealed, []byte("secret-key-1")) {
		t.Fatalf("the stored secret is not sealed: %v", err)
	}

	f.attachAzure(t, i, "web", true, false, ptr(sub1))
	env := f.env(t, f.web.ID, cloudapi.ScopeRead)
	want := map[string]cloudapi.Variable{
		cloudapi.ARMClientID:       {Name: cloudapi.ARMClientID, Value: i.ApplicationID},
		cloudapi.ARMTenantID:       {Name: cloudapi.ARMTenantID, Value: customer},
		cloudapi.ARMSubscriptionID: {Name: cloudapi.ARMSubscriptionID, Value: sub1},
		cloudapi.ARMClientSecret:   {Name: cloudapi.ARMClientSecret, Value: "secret-key-1", Secret: true},
	}
	if len(env) != len(want) {
		t.Fatalf("read = %+v", env)
	}
	for name, v := range want {
		if env[name] != v {
			t.Errorf("%s = %+v, want %+v", name, env[name], v)
		}
	}
	if sp := f.azureGet(t, i.ID).ServicePrincipal; sp == nil || *sp != "sp-object" {
		t.Fatalf("service principal %v", sp)
	}
	if env := f.env(t, f.web.ID, cloudapi.ScopeWrite); len(env) != 0 {
		t.Fatalf("write with a read attachment alone = %+v", env)
	}

	vars, err := f.svc.CredentialVariables(ctx, f.acct, []kernel.ULID{f.web.ID})
	if err != nil || !slices.Equal(vars[f.web.ID], []string{
		cloudapi.ARMClientID, cloudapi.ARMClientSecret, cloudapi.ARMSubscriptionID, cloudapi.ARMTenantID,
	}) {
		t.Fatalf("variables = %v, %v", vars, err)
	}

	// The default subscription serves an attachment that names none.
	dflt := f.createAzure(t, "default", "hidden", integration.AzureInput{DefaultSubscription: ptr(sub2)})
	f.attachAzure(t, dflt, "db", false, true, nil)
	if env := f.env(t, f.data.ID, cloudapi.ScopeWrite); env[cloudapi.ARMSubscriptionID].Value != sub2 {
		t.Fatalf("write = %+v", env)
	}
	// Without either subscription none is handed, and a service principal
	// that cannot be read fails nothing and is read at the next handover.
	f.apps.mu.Lock()
	f.apps.spErr = errBroken
	f.apps.mu.Unlock()
	bare := f.createAzure(t, "bare", "hidden", integration.AzureInput{})
	f.attachAzure(t, bare, "db", true, false, nil)
	if env := f.env(t, f.data.ID, cloudapi.ScopeRead); len(env) != 3 || env[cloudapi.ARMClientSecret].Value != "secret-key-3" {
		t.Fatalf("read without a subscription = %+v", env)
	}
	vars, err = f.svc.CredentialVariables(ctx, f.acct, []kernel.ULID{f.data.ID})
	if err != nil || len(vars[f.data.ID]) != 4 {
		t.Fatalf("variables = %v, %v", vars, err)
	}

	if sp := f.azureGet(t, bare.ID).ServicePrincipal; sp != nil {
		t.Fatalf("an unread service principal %v", *sp)
	}

	// A client secret integration whose secret is gone is refused.
	held := f.azureGet(t, bare.ID)
	if err := postgres.NewAzure(f.db, f.keys).SetCredential(ctx, held, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.phase(t, f.data.ID, kernel.NewULID(), cloudapi.ScopeRead); !errors.As(err, new(*kernel.Invalid)) ||
		!strings.Contains(err.Error(), "bare") {
		t.Fatalf("no secret: %v", err)
	}
}

// attachmentOf is the Azure attachment of the stack st that serves the
// write side, or the read side when read.
func (f *fixture) attachmentOf(t *testing.T, st kernel.ULID, read bool) integration.Attachment {
	t.Helper()
	all, err := postgres.NewAzure(f.db, f.keys).Attachments(t.Context(), f.acct, []kernel.ULID{st}, true)
	n := slices.IndexFunc(all[st], func(a integration.Attachment) bool { return (read && a.Read) || (!read && a.Write) })
	if err != nil || n < 0 {
		t.Fatalf("attachments %v, %v", all, err)
	}
	return all[st][n]
}

// TestAccAzureRotation checks that maintenance replaces a password once it
// is a day old, keeping the one it replaced for a day more, after which it
// removes it; that a run handed either authenticates meanwhile; that a
// failing Graph keeps the current secret and is answered as an alarm once
// it has failed for two days; and that success clears it.
func TestAccAzureRotation(t *testing.T) {
	f := newFixture(t)
	start := f.now
	i := f.createAzure(t, "prod", "team", integration.AzureInput{})
	f.attachAzure(t, i, "web", true, true, nil)
	secret := func() string { return f.env(t, f.web.ID, cloudapi.ScopeWrite)[cloudapi.ARMClientSecret].Value }

	if alarms, err := f.maintain(t); err != nil || alarms != nil || f.azureGet(t, i.ID).SecretKeyID != "key-1" {
		t.Fatalf("a fresh secret rotated: %v, %v", alarms, err)
	}
	f.now = start.Add(integration.RotateAfter)
	if _, err := f.maintain(t); err != nil {
		t.Fatal(err)
	}
	got := f.azureGet(t, i.ID)
	if got.SecretKeyID != "key-2" || got.PreviousKeyID != "key-1" || !got.PreviousReplacedAt.Equal(f.now) ||
		!slices.Equal(f.apps.passwordsOf(i.ObjectID), []string{"key-1", "key-2"}) || secret() != "secret-key-2" {
		t.Fatalf("rotated %+v, passwords %v", got, f.apps.passwordsOf(i.ObjectID))
	}
	var previous []byte
	if err := f.db.QueryRow(t.Context(), `SELECT previous_client_secret_sealed FROM azure_integrations
		WHERE id = $1`, i.ID).Scan(&previous); err != nil || len(previous) == 0 ||
		bytes.Contains(previous, []byte("secret-key-1")) {
		t.Fatalf("the previous secret is not sealed: %v", err)
	}
	// A pass within the previous one's day leaves both.
	f.now = f.now.Add(time.Hour)
	if _, err := f.maintain(t); err != nil || len(f.apps.passwordsOf(i.ObjectID)) != 2 {
		t.Fatalf("passwords %v, %v", f.apps.passwordsOf(i.ObjectID), err)
	}
	// A day after the rotation the previous is removed, and the current,
	// a day old itself, replaced.
	f.now = start.Add(integration.RotateAfter + integration.PreviousLifetime)
	if _, err := f.maintain(t); err != nil {
		t.Fatal(err)
	}
	got = f.azureGet(t, i.ID)
	if got.SecretKeyID != "key-3" || got.PreviousKeyID != "key-2" ||
		!slices.Equal(f.apps.passwordsOf(i.ObjectID), []string{"key-2", "key-3"}) {
		t.Fatalf("second rotation %+v, passwords %v", got, f.apps.passwordsOf(i.ObjectID))
	}

	// Graph failing keeps the current secret and counts from the first
	// failure.
	f.apps.mu.Lock()
	f.apps.passwordErr = errBroken
	f.apps.mu.Unlock()
	failed := start.Add(3 * integration.RotateAfter)
	f.now = failed
	alarms, err := f.maintain(t)
	if !errors.Is(err, errBroken) || alarms != nil || secret() != "secret-key-3" {
		t.Fatalf("a first failure: %v, %v", alarms, err)
	}
	if got := f.azureGet(t, i.ID); got.RotationFailing == nil || !got.RotationFailing.Equal(failed) {
		t.Fatalf("failing since %v", got.RotationFailing)
	}
	docs, in := f.raised.take()
	if len(docs) != 1 || docs[0].Code != "cloud.azure_credentials" || docs[0].Message != errBroken.Error() || docs[0].Run != nil ||
		docs[0].Component != (internalerror.Component{Kind: internalerror.AzureIntegration, ID: i.ID}) || in[0] != i.Space.String() {
		t.Errorf("reported %+v in %v", docs, in)
	}
	f.now = failed.Add(integration.RotationAlarm)
	alarms, err = f.maintain(t)
	if !errors.Is(err, errBroken) || len(alarms) != 1 || alarms[0].Integration.ID != i.ID ||
		!alarms[0].Since.Equal(failed) || !errors.Is(alarms[0].Err, errBroken) {
		t.Fatalf("an alarm: %+v, %v", alarms, err)
	}
	if docs, _ := f.raised.take(); len(docs) != 0 {
		t.Errorf("a failure that goes on is reported again: %+v", docs)
	}
	f.apps.mu.Lock()
	f.apps.passwordErr = nil
	f.apps.mu.Unlock()
	if alarms, err := f.maintain(t); err != nil || alarms != nil {
		t.Fatalf("recovered: %v, %v", alarms, err)
	}
	if got := f.azureGet(t, i.ID); got.RotationFailing != nil || got.SecretKeyID != "key-4" {
		t.Fatalf("recovered %+v", got)
	}
}

// TestAccAzureRotationRace checks that a rotation whose row changed
// between its read and its write removes the password it added.
func TestAccAzureRotationRace(t *testing.T) {
	f := newFixture(t)
	i := f.createAzure(t, "prod", "team", integration.AzureInput{})
	f.now = f.now.Add(integration.RotateAfter)
	// The integration moves to federated credentials after maintenance
	// reads it: maintenance is run on the row as it was.
	stale := f.azureGet(t, i.ID)
	if _, err := f.svc.UpdateAzure(t.Context(), f.admin, i.ID.String(), kernel.Expect{}, integration.AzureInput{
		Name: "prod", Space: "team", Credential: integration.CredentialFederated,
	}); err != nil {
		t.Fatal(err)
	}
	svc := integration.New(integration.Deps{
		Store: f.store, Azure: staleAzure{postgres.NewAzure(f.db, f.keys), stale}, Applications: f.apps, DB: f.db,
		Spaces: f.spaces, Accounts: accounts{}, Stacks: f.stacks, Authz: f.authzOf(), Roles: f.roles,
		Now: func() time.Time { return f.now }, Trusts: f.trusts,
	})
	if _, err := svc.MaintainAzure(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.apps.passwordsOf(i.ObjectID); len(got) != 0 {
		t.Fatalf("passwords %v", got)
	}
	if got := f.azureGet(t, i.ID); got.Credential != integration.CredentialFederated || got.SecretKeyID != "" {
		t.Fatalf("stored %+v", got)
	}
}

// staleAzure is the Azure store whose maintenance reads find i as it was.
type staleAzure struct {
	*postgres.AzureStore
	i integration.AzureIntegration
}

func (s staleAzure) Maintainable(_ context.Context, _, _ time.Time, after integration.AzureKey, _ int) ([]integration.AzureIntegration, error) {
	if after != (integration.AzureKey{}) {
		return nil, nil
	}
	return []integration.AzureIntegration{s.i}, nil
}

// TestAccAzureFederated checks that a federated credential integration's
// application holds no password and one federated credential per attached
// stack, run type and scope, which every attachment write keeps in line;
// that runs receive the OIDC token file instead of a secret; that
// switching type removes the other's credentials, keeping one the
// installation did not add; and that maintenance repairs a credential
// removed in Entra.
func TestAccAzureFederated(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	i := f.createAzure(t, "prod", "team", integration.AzureInput{Credential: integration.CredentialFederated})
	if i.Credential != integration.CredentialFederated || i.SecretKeyID != "" || len(f.apps.passwordsOf(i.ObjectID)) != 0 {
		t.Fatalf("created %+v", i)
	}
	a := f.attachAzure(t, i, "web", true, true, nil)
	creds := f.apps.credsOf(i.ObjectID)
	if len(creds) != 5 {
		t.Fatalf("credentials %+v", creds)
	}
	for _, c := range creds {
		if c.Issuer != "https://infraweave.example" || c.Audience != "infraweave.example/acme" ||
			!strings.HasPrefix(c.Name, "infraweave-") ||
			!strings.HasPrefix(c.Subject, "space:"+f.web.Space.String()+":stack:web:run_type:") {
			t.Errorf("credential %+v", c)
		}
	}
	subjects := make([]string, len(creds))
	for n, c := range creds {
		subjects[n] = strings.TrimPrefix(c.Subject, "space:"+f.web.Space.String()+":stack:web:")
	}
	slices.Sort(subjects)
	if want := []string{
		"run_type:DESTROY:scope:write", "run_type:PROPOSED:scope:read", "run_type:TASK:scope:write",
		"run_type:TRACKED:scope:read", "run_type:TRACKED:scope:write",
	}; !slices.Equal(subjects, want) {
		t.Fatalf("subjects %v", subjects)
	}
	env := f.env(t, f.web.ID, cloudapi.ScopeWrite)
	if _, ok := env[cloudapi.ARMClientSecret]; ok || env[cloudapi.ARMUseOIDC].Value != "true" ||
		env[cloudapi.ARMOIDCTokenFilePath].Value != cloudapi.OIDCTokenPath || env[cloudapi.ARMUseOIDC].Secret ||
		env[cloudapi.ARMClientID].Value != i.ApplicationID {
		t.Fatalf("write = %+v", env)
	}
	vars, err := f.svc.CredentialVariables(ctx, f.acct, []kernel.ULID{f.web.ID})
	if err != nil || !slices.Equal(vars[f.web.ID], []string{
		cloudapi.ARMClientID, cloudapi.ARMOIDCTokenFilePath, cloudapi.ARMTenantID, cloudapi.ARMUseOIDC,
	}) {
		t.Fatalf("variables = %v, %v", vars, err)
	}
	// A read-only attachment needs the read side's two.
	if _, _, err := f.svc.UpdateAzureAttachment(ctx, f.admin, a.ID.String(), true, false, nil); err != nil {
		t.Fatal(err)
	}
	if creds := f.apps.credsOf(i.ObjectID); len(creds) != 2 {
		t.Fatalf("read-only credentials %+v", creds)
	}
	// Maintenance restores a credential deleted in Entra.
	removed := f.apps.credsOf(i.ObjectID)[0]
	if err := f.apps.DeleteFederatedCredential(ctx, i.ObjectID, removed.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := f.maintain(t); err != nil || len(f.apps.credsOf(i.ObjectID)) != 2 {
		t.Fatalf("repaired %+v, %v", f.apps.credsOf(i.ObjectID), err)
	}
	// A failing Graph fails an attachment write, which stores nothing.
	f.apps.mu.Lock()
	f.apps.credErr = errBroken
	f.apps.mu.Unlock()
	if _, _, err := f.svc.UpdateAzureAttachment(ctx, f.admin, a.ID.String(), true, true, nil); !errors.Is(err, errBroken) {
		t.Fatalf("err = %v", err)
	}
	if got := f.attachmentOf(t, f.web.ID, true); got.Write {
		t.Fatal("a failed write was stored")
	}
	f.apps.mu.Lock()
	f.apps.credErr = nil
	f.apps.mu.Unlock()
	// A credential the installation did not add survives a switch.
	if err := f.apps.AddFederatedCredential(ctx, i.ObjectID, integration.FederatedCredential{Name: "github"}); err != nil {
		t.Fatal(err)
	}
	up, err := f.svc.UpdateAzure(ctx, f.admin, i.ID.String(), kernel.Expect{}, integration.AzureInput{
		Name: "prod", Space: "team", Credential: integration.CredentialClientSecret,
	})
	if err != nil || up.Credential != integration.CredentialClientSecret || up.SecretKeyID == "" {
		t.Fatalf("to client secret %+v, %v", up, err)
	}
	if creds := f.apps.credsOf(i.ObjectID); len(creds) != 1 || creds[0].Name != "github" {
		t.Fatalf("credentials after the switch %+v", creds)
	}
	if env := f.env(t, f.web.ID, cloudapi.ScopeRead); env[cloudapi.ARMClientSecret].Value == "" {
		t.Fatalf("read = %+v", env)
	}
	// An update that leaves the type out keeps it.
	if up, err := f.svc.UpdateAzure(ctx, f.admin, i.ID.String(), kernel.Expect{}, integration.AzureInput{
		Name: "prod", Space: "team",
	}); err != nil || up.Credential != integration.CredentialClientSecret {
		t.Fatalf("kept %+v, %v", up, err)
	}
	// Back to federated: every password goes.
	if _, err := f.svc.UpdateAzure(ctx, f.admin, i.ID.String(), kernel.Expect{}, integration.AzureInput{
		Name: "prod", Space: "team", Credential: integration.CredentialFederated,
	}); err != nil {
		t.Fatal(err)
	}
	if got := f.apps.passwordsOf(i.ObjectID); len(got) != 0 || len(f.apps.credsOf(i.ObjectID)) != 3 {
		t.Fatalf("passwords %v, credentials %+v", got, f.apps.credsOf(i.ObjectID))
	}
	// Detaching removes the stack's credentials.
	if _, _, err := f.svc.DetachAzure(ctx, f.admin, a.ID.String()); err != nil {
		t.Fatal(err)
	}
	if creds := f.apps.credsOf(i.ObjectID); len(creds) != 1 {
		t.Fatalf("detached credentials %+v", creds)
	}
}

// TestAccAzureFederatedRefusals checks that an attachment needing more
// federated credentials than Entra holds, a subject template naming each
// run, an unreadable trust and an unknown credential type are refused.
func TestAccAzureFederatedRefusals(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	if _, err := f.svc.CreateAzure(ctx, f.admin, integration.AzureInput{
		Name: "x", TenantID: customer, Credential: "PASSWORD",
	}); !errors.As(err, new(*kernel.Invalid)) {
		t.Fatalf("an unknown type: %v", err)
	}
	i := f.createAzure(t, "prod", "team", integration.AzureInput{Credential: integration.CredentialFederated})
	f.stacks.mu.Lock()
	for _, slug := range []string{"s1", "s2", "s3", "s4"} {
		f.stacks.all[slug] = stacksapi.Stack{ID: kernel.NewULID(), Account: f.acct, Slug: slug, Name: slug, Space: f.sp["app"]}
	}
	f.stacks.mu.Unlock()
	for _, slug := range []string{"web", "s1", "s2", "s3"} {
		f.attachAzure(t, i, slug, true, true, nil)
	}
	if _, _, err := f.svc.AttachAzure(ctx, f.admin, "s4", i.ID.String(), true, true, nil); !isConflict(err) ||
		!strings.Contains(err.Error(), "25 federated credentials") {
		t.Fatalf("a 21st credential: %v", err)
	}
	if n := len(f.apps.credsOf(i.ObjectID)); n != 20 {
		t.Fatalf("%d credentials", n)
	}
	f.trusts.fail(accessapi.ErrRunSubject)
	if _, _, err := f.svc.AttachAzure(ctx, f.admin, "s4", i.ID.String(), true, false, nil); !isConflict(err) {
		t.Fatalf("a run subject: %v", err)
	}
	f.trusts.fail(errBroken)
	if _, _, err := f.svc.AttachAzure(ctx, f.admin, "s4", i.ID.String(), true, false, nil); !errors.Is(err, errBroken) {
		t.Fatalf("a broken trust: %v", err)
	}
	// Maintenance answers the failure.
	if _, err := f.maintain(t); !errors.Is(err, errBroken) {
		t.Fatalf("maintenance: %v", err)
	}
	if got := f.azureGet(t, i.ID); got.RotationFailing == nil {
		t.Fatal("no failure recorded")
	}
}
