package postgres_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/postgres"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
)

// gcpAccounts is the installation's Google Cloud identity: the accounts it
// created, by email, and the next call's refusal.
type gcpAccounts struct {
	mu      sync.Mutex
	held    map[string]string
	deleted []string
	refuse  error
}

func (g *gcpAccounts) take() error {
	err := g.refuse
	g.refuse = nil
	return err
}

func (g *gcpAccounts) Create(_ context.Context, id, _, _ string) (integration.ServiceAccount, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.take(); err != nil {
		return integration.ServiceAccount{}, err
	}
	email := id + "@installation.iam.gserviceaccount.com"
	g.held[email] = "1" + strings.Repeat("0", 20)
	return integration.ServiceAccount{Email: email, UniqueID: g.held[email]}, nil
}

func (g *gcpAccounts) Get(_ context.Context, email string) (integration.ServiceAccount, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.take(); err != nil {
		return integration.ServiceAccount{}, err
	}
	return integration.ServiceAccount{Email: email, UniqueID: g.held[email]}, nil
}

func (g *gcpAccounts) Delete(_ context.Context, email string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.take(); err != nil {
		return err
	}
	delete(g.held, email)
	g.deleted = append(g.deleted, email)
	return nil
}

func (g *gcpAccounts) Token(_ context.Context, email string, _ []string, _ time.Duration) (integration.AccessToken, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.take(); err != nil {
		return integration.AccessToken{}, err
	}
	return integration.AccessToken{Value: "ya29." + email}, nil
}

// gcpService is f's service with the Google Cloud identity g.
func (f *fixture) gcpService(g integration.ServiceAccounts) *integration.Service {
	return integration.New(integration.Deps{
		Store: f.store, Azure: postgres.NewAzure(f.db, f.keys), GCP: f.store, ServiceAccounts: g, DB: f.db,
		Spaces: f.spaces, Accounts: accounts{}, Stacks: f.stacks, Authz: authz{}, Roles: f.roles,
		Enabled: func(context.Context, kernel.AccountID) (bool, error) { return true, nil },
		Now:     func() time.Time { return f.now }, Trusts: f.trusts, Pools: f.pools, Events: f.raised,
	})
}

func TestAccGCPIntegrationsRoundTripAndAreIsolatedByAccount(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	other := kernel.NewAccountID()
	i := integration.GCPIntegration{
		Account: f.acct, Stack: f.web.ID, ServiceAccountEmail: "iw-web@installation.iam.gserviceaccount.com",
		ServiceAccountUniqueID: "100000000000000000001", TokenScopes: []string{"https://www.googleapis.com/auth/compute"},
		Created: f.now, Updated: f.now, Version: 1,
	}
	if err := f.store.PutGCP(ctx, i); err != nil {
		t.Fatal(err)
	}
	got, err := f.store.GetGCP(ctx, f.acct, f.web.ID)
	if err != nil || got.ServiceAccountEmail != i.ServiceAccountEmail || got.ServiceAccountUniqueID != i.ServiceAccountUniqueID ||
		!slices.Equal(got.TokenScopes, i.TokenScopes) || got.Worker || got.WorkloadIdentityProvider != "" ||
		!got.Created.Equal(f.now) || got.Version != 1 {
		t.Fatalf("GetGCP = %+v, %v", got, err)
	}
	i.TokenScopes, i.Version, i.Updated = []string{"https://www.googleapis.com/auth/cloud-platform"}, 2, f.now.Add(time.Minute)
	if err := f.store.PutGCP(ctx, i); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.store.GetGCP(ctx, f.acct, f.web.ID); got.Version != 2 || got.TokenScopes[0] != i.TokenScopes[0] ||
		!got.Updated.Equal(i.Updated) {
		t.Fatalf("replaced = %+v", got)
	}
	// Another account's stack of the same ID is another row, which
	// neither account reads of the other.
	if _, err := f.store.GetGCP(ctx, other, f.web.ID); !errors.Is(err, integration.ErrNotFound) {
		t.Fatalf("another account reads it: %v", err)
	}
	theirs := i
	// Theirs is generated in their worker, for their own account through
	// their provider, with an Azure managed identity's audience.
	theirs.Account, theirs.ServiceAccountEmail, theirs.ServiceAccountUniqueID = other, "deploy@customer.iam.gserviceaccount.com", ""
	theirs.Worker, theirs.Audience = true, "api://infraweave-gcp"
	theirs.WorkloadIdentityProvider = "projects/123/locations/global/workloadIdentityPools/workers/providers/azure-hosts"
	if err := f.store.PutGCP(ctx, theirs); err != nil {
		t.Fatal(err)
	}
	if all, err := f.store.GCPOf(ctx, f.acct, []kernel.ULID{f.web.ID, f.data.ID}); err != nil || len(all) != 1 ||
		all[f.web.ID].ServiceAccountEmail != i.ServiceAccountEmail {
		t.Fatalf("GCPOf = %+v, %v", all, err)
	}
	if all, err := f.store.OldestGCP(ctx, other, 10); err != nil || len(all) != 1 || all[0].ServiceAccountUniqueID != "" ||
		!all[0].Worker || all[0].WorkloadIdentityProvider != theirs.WorkloadIdentityProvider || all[0].Audience != theirs.Audience {
		t.Fatalf("OldestGCP = %+v, %v", all, err)
	}
	if err := f.store.DeleteGCP(ctx, f.acct, f.web.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.GetGCP(ctx, f.acct, f.web.ID); !errors.Is(err, integration.ErrNotFound) {
		t.Fatalf("deleted = %v", err)
	}
	if _, err := f.store.GetGCP(ctx, other, f.web.ID); err != nil {
		t.Fatalf("the delete reached another account: %v", err)
	}
	// The table refuses an integration without a scope.
	i.TokenScopes = []string{}
	if err := f.store.PutGCP(ctx, i); err == nil {
		t.Fatal("an integration without a scope was stored")
	}
}

func TestAccGCPIntegrationLifecycle(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	g := &gcpAccounts{held: map[string]string{}}
	svc := f.gcpService(g)
	compute := []string{"https://www.googleapis.com/auth/compute"}
	i, err := svc.SetGCP(ctx, f.admin, "web", integration.GCPInput{TokenScopes: compute})
	if err != nil {
		t.Fatal(err)
	}
	want := "iw-" + strings.ToLower(f.web.ID.String()) + "@installation.iam.gserviceaccount.com"
	if i.ServiceAccountEmail != want || i.Version != 1 {
		t.Fatalf("SetGCP = %+v", i)
	}
	vars, err := svc.CredentialVariables(ctx, f.acct, []kernel.ULID{f.web.ID, f.data.ID})
	if err != nil || !slices.Equal(vars[f.web.ID], []string{cloudapi.GCPAccessToken}) || len(vars[f.data.ID]) != 0 {
		t.Fatalf("CredentialVariables = %v, %v", vars, err)
	}
	for _, scope := range []cloudapi.Scope{cloudapi.ScopeRead, cloudapi.ScopeWrite} {
		ph, err := svc.ForPhase(ctx, cloudapi.PhaseRequest{Account: f.acct, Stack: f.web.ID, Run: kernel.NewULID(), Scope: scope})
		if err != nil || len(ph.Environment) != 1 || ph.Environment[0].Value != "ya29."+want || !ph.Environment[0].Secret {
			t.Fatalf("ForPhase %s = %+v, %v", scope, ph, err)
		}
	}
	// A Google Cloud refusal fails the phase naming the integration.
	g.refuse = &integration.GCPRefused{Status: http.StatusForbidden, Reason: "PERMISSION_DENIED", Err: errBroken}
	_, err = svc.ForPhase(ctx, cloudapi.PhaseRequest{Account: f.acct, Stack: f.web.ID, Run: kernel.NewULID(), Scope: cloudapi.ScopeRead})
	if inv, ok := errors.AsType[*kernel.Invalid](err); !ok || !strings.Contains(inv.Detail, "Google Cloud integration of stack web") ||
		!strings.Contains(inv.Detail, "403 PERMISSION_DENIED") {
		t.Fatalf("a refusal = %v", err)
	}
	if docs, in := f.raised.take(); len(docs) != 1 || docs[0].Code != "cloud.gcp_token" || !strings.Contains(docs[0].Message, "403 PERMISSION_DENIED") ||
		docs[0].Component != (internalerror.Component{Kind: internalerror.Stack, ID: f.web.ID}) || in[0] != f.web.Space.String() {
		t.Errorf("reported %+v in %v", docs, in)
	}
	f.now = f.now.Add(time.Hour)
	again, err := svc.SetGCP(ctx, f.admin, "web", integration.GCPInput{TokenScopes: []string{"https://www.googleapis.com/auth/cloud-platform"}})
	if err != nil || again.ServiceAccountEmail != want || again.Version != 2 || !again.Created.Equal(i.Created) || len(g.held) != 1 {
		t.Fatalf("SetGCP again = %+v, %v", again, err)
	}
	if found, ok, err := svc.GCPForStack(ctx, f.acct, f.web.ID); err != nil || !ok || found.TokenScopes[0] != again.TokenScopes[0] {
		t.Fatalf("GCPForStack = %+v %t %v", found, ok, err)
	}
	// Google Cloud failing the delete keeps the integration for a retry.
	g.refuse = &integration.GCPRefused{Status: http.StatusInternalServerError, Reason: "INTERNAL", Err: errBroken}
	if _, _, err := svc.DeleteGCP(ctx, f.admin, "web"); err == nil {
		t.Fatal("a failed delete succeeded")
	}
	deleted, found, err := svc.DeleteGCP(ctx, f.admin, "web")
	if err != nil || !found || deleted.ServiceAccountEmail != want || len(g.held) != 0 {
		t.Fatalf("DeleteGCP = %+v %t %v", deleted, found, err)
	}
	if _, found, err := svc.DeleteGCP(ctx, f.admin, "web"); err != nil || found {
		t.Fatalf("a second delete = %t %v", found, err)
	}
	if got := f.audits(t); !slices.Equal(got, []string{
		integration.GCPActionCreate, integration.GCPActionCreate, integration.GCPActionDelete,
	}) {
		t.Fatalf("audits = %v", got)
	}
	var body, meta string
	if err := f.db.QueryRow(ctx, `SELECT body::text, affected_type FROM audit_trail_entries
		WHERE account_id = $1 AND action = $2 ORDER BY created_at LIMIT 1`, f.acct.ULID, integration.GCPActionCreate).Scan(&body, &meta); err != nil {
		t.Fatal(err)
	}
	if meta != "STACK" || !strings.Contains(body, compute[0]) || strings.Contains(body, "ya29") {
		t.Fatalf("audit %s %s", meta, body)
	}
}

func TestAccGCPIntegrationGoesWithItsStackAndAccount(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	g := &gcpAccounts{held: map[string]string{}}
	svc := f.gcpService(g)
	scopes := integration.GCPInput{TokenScopes: []string{"https://www.googleapis.com/auth/compute"}}
	if _, err := svc.SetGCP(ctx, f.admin, "web", scopes); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetGCP(ctx, f.admin, "db", scopes); err != nil {
		t.Fatal(err)
	}
	// Google Cloud failing the account's delete leaves the stack's deletion
	// whole: the account is left for the operator.
	g.refuse = errBroken
	if err := svc.StackGuard().Deleting(ctx, f.web); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := svc.GCPForStack(ctx, f.acct, f.web.ID); found || len(g.held) != 2 {
		t.Fatalf("after a failed account delete: found %t, held %v", found, g.held)
	}
	if err := svc.StackGuard().Deleting(ctx, f.data); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := svc.GCPForStack(ctx, f.acct, f.data.ID); found || len(g.held) != 1 {
		t.Fatalf("after the stack's delete: found %t, held %v", found, g.held)
	}
	if err := svc.StackGuard().Deleting(ctx, f.data); err != nil {
		t.Fatalf("a stack without an integration: %v", err)
	}
	if _, err := svc.SetGCP(ctx, f.admin, "db", scopes); err != nil {
		t.Fatal(err)
	}
	g.refuse = errBroken
	if _, err := svc.PurgeGCP(ctx, f.acct, 1); !errors.Is(err, errBroken) {
		t.Fatalf("a failed purge = %v", err)
	}
	for {
		done, err := svc.PurgeGCP(ctx, f.acct, 1)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
	}
	if _, found, _ := svc.GCPForStack(ctx, f.acct, f.data.ID); found {
		t.Fatal("the purge kept the integration")
	}
	// Without cloud.gcp the rows go alone.
	if err := f.store.PutGCP(ctx, integration.GCPIntegration{
		Account: f.acct, Stack: f.web.ID, ServiceAccountEmail: "x@installation.iam.gserviceaccount.com",
		TokenScopes: scopes.TokenScopes, Created: f.now, Updated: f.now, Version: 1,
	}); err != nil {
		t.Fatal(err)
	}
	bare := f.gcpService(nil)
	if done, err := bare.PurgeGCP(ctx, f.acct, 5); done || err != nil {
		t.Fatalf("purge without cloud.gcp = %t %v", done, err)
	}
	if done, err := bare.PurgeGCP(ctx, f.acct, 5); !done || err != nil {
		t.Fatalf("purge without cloud.gcp, again = %t %v", done, err)
	}
}

func TestAccGCPStoreUnavailable(t *testing.T) {
	db := pool(t)
	s := postgres.New(db)
	db.Close()
	ctx := context.Background()
	acct, id := kernel.NewAccountID(), kernel.NewULID()
	for name, err := range map[string]error{
		"GetGCP":    func() error { _, err := s.GetGCP(ctx, acct, id); return err }(),
		"PutGCP":    s.PutGCP(ctx, integration.GCPIntegration{Account: acct, Stack: id}),
		"DeleteGCP": s.DeleteGCP(ctx, acct, id),
		"GCPOf":     func() error { _, err := s.GCPOf(ctx, acct, []kernel.ULID{id}); return err }(),
		"OldestGCP": func() error { _, err := s.OldestGCP(ctx, acct, 1); return err }(),
	} {
		if err == nil || errors.Is(err, integration.ErrNotFound) {
			t.Errorf("%s on a closed pool = %v", name, err)
		}
	}
}
