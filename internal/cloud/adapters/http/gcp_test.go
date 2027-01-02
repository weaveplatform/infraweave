package cloudhttp

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
	api "github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// gcpStore holds one Google Cloud integration per stack.
type gcpStore struct {
	rows map[kernel.ULID]integration.GCPIntegration
}

func (g *gcpStore) GetGCP(_ context.Context, _ kernel.AccountID, stack kernel.ULID) (integration.GCPIntegration, error) {
	i, ok := g.rows[stack]
	if !ok {
		return integration.GCPIntegration{}, integration.ErrNotFound
	}
	return i, nil
}

func (g *gcpStore) PutGCP(_ context.Context, i integration.GCPIntegration) error {
	g.rows[i.Stack] = i
	return nil
}

func (g *gcpStore) DeleteGCP(_ context.Context, _ kernel.AccountID, stack kernel.ULID) error {
	delete(g.rows, stack)
	return nil
}

func (g *gcpStore) GCPOf(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]integration.GCPIntegration, error) {
	return g.rows, nil
}

func (g *gcpStore) OldestGCP(context.Context, kernel.AccountID, int) ([]integration.GCPIntegration, error) {
	return nil, nil
}

// accounts creates service accounts in project installation, or refuses
// every call with refusal, or each read with unread.
type serviceAccounts struct {
	refusal error
	unread  error
	deleted []string
}

func (g *serviceAccounts) Create(_ context.Context, accountID, _, _ string) (integration.ServiceAccount, error) {
	if g.refusal != nil {
		return integration.ServiceAccount{}, g.refusal
	}
	return integration.ServiceAccount{Email: accountID + "@installation.iam.gserviceaccount.com", UniqueID: "1"}, nil
}

func (g *serviceAccounts) Get(_ context.Context, email string) (integration.ServiceAccount, error) {
	return integration.ServiceAccount{Email: email, UniqueID: "1"}, g.unread
}

func (g *serviceAccounts) Delete(_ context.Context, email string) error {
	g.deleted = append(g.deleted, email)
	return g.refusal
}

func (g *serviceAccounts) Token(context.Context, string, []string, time.Duration) (integration.AccessToken, error) {
	return integration.AccessToken{}, g.refusal
}

// newGCPFixture serves the stack infra of world with sas as the
// installation's Google Cloud identity, none when nil.
func newGCPFixture(sas *serviceAccounts) (fixture, *gcpStore) {
	st, sp, sk := world()
	rows := &gcpStore{rows: map[kernel.ULID]integration.GCPIntegration{}}
	deps := integration.Deps{
		Store: st, GCP: rows, DB: db{}, Spaces: sp, Accounts: accounts{}, Stacks: sk, Authz: authz{}, Roles: roles{},
		Enabled: func(context.Context, kernel.AccountID) (bool, error) { return true, nil },
	}
	if sas != nil {
		deps.ServiceAccounts = sas
	}
	p := kernel.Principal{Kind: kernel.PrincipalAPIKey, ActorID: kernel.NewULID(), AccountID: st.i.Account, Login: "admin"}
	return fixture{
		srv: New(integration.New(deps), sp, sk), store: st, ctx: kernel.WithPrincipal(context.Background(), p),
	}, rows
}

func create(f fixture, scopes ...string) (api.StackIntegrationGcpCreateResponseObject, error) {
	return f.srv.StackIntegrationGcpCreate(f.ctx, api.StackIntegrationGcpCreateRequestObject{
		StackId: "infra", Body: &api.StackIntegrationGcpCreateRequest{TokenScopes: scopes},
	})
}

func TestUnitTheGCPIntegrationIsCreatedAndDeleted(t *testing.T) {
	sas := &serviceAccounts{}
	f, rows := newGCPFixture(sas)
	scopes := []string{"https://www.googleapis.com/auth/compute"}
	res, err := create(f, scopes...)
	if err != nil {
		t.Fatal(err)
	}
	v := res.(api.StackIntegrationGcpCreate200JSONResponse).Body
	if !v.Activated || v.ServiceAccountEmail == nil || !slices.Equal(v.TokenScopes, scopes) || len(rows.rows) != 1 {
		t.Fatalf("created %+v", v)
	}
	email := *v.ServiceAccountEmail
	gone, err := f.srv.StackIntegrationGcpDelete(f.ctx, api.StackIntegrationGcpDeleteRequestObject{StackId: "infra"})
	if err != nil {
		t.Fatal(err)
	}
	d := gone.(api.StackIntegrationGcpDelete200JSONResponse).Body
	if d.Activated || d.ServiceAccountEmail != nil || d.TokenScopes == nil || len(d.TokenScopes) != 0 ||
		len(rows.rows) != 0 || !slices.Equal(sas.deleted, []string{email}) {
		t.Fatalf("deleted %+v, Google Cloud deleted %v", d, sas.deleted)
	}
	// Deleting a stack's missing integration answers it inactive as well.
	if _, err := f.srv.StackIntegrationGcpDelete(f.ctx, api.StackIntegrationGcpDeleteRequestObject{StackId: "infra"}); err != nil {
		t.Fatal(err)
	}
}

func TestUnitGCPIntegrationRefusals(t *testing.T) {
	f, _ := newGCPFixture(nil)
	if _, err := create(f, "https://www.googleapis.com/auth/compute"); !is(err, problem.InstallationUnsupported) {
		t.Fatalf("without a project = %v", err)
	}
	if _, err := f.srv.StackIntegrationGcpDelete(f.ctx, api.StackIntegrationGcpDeleteRequestObject{StackId: "infra"}); !is(err, problem.InstallationUnsupported) {
		t.Fatalf("delete without a project = %v", err)
	}
	f, _ = newGCPFixture(&serviceAccounts{refusal: &integration.GCPRefused{Status: http.StatusForbidden, Reason: "PERMISSION_DENIED", Err: errBroken}})
	_, err := create(f, "https://www.googleapis.com/auth/compute")
	if e, ok := errors.AsType[*problem.Error](err); !ok || !is(err, problem.UpstreamError) ||
		e.Problem.Detail != "The stack's Google Cloud integration failed: Google Cloud answered 403 PERMISSION_DENIED." {
		t.Fatalf("Google Cloud refusing = %v", err)
	}
	f, _ = newGCPFixture(&serviceAccounts{unread: &integration.GCPRefused{Status: http.StatusForbidden, Reason: "PERMISSION_DENIED", Message: "Denied.", Err: errBroken}})
	_, err = create(f, "https://www.googleapis.com/auth/compute")
	if e, ok := errors.AsType[*problem.Error](err); !ok || !is(err, problem.UpstreamError) ||
		!strings.Contains(e.Problem.Detail, "@installation.iam.gserviceaccount.com cannot be read: Google Cloud answered 403 PERMISSION_DENIED: Denied.") ||
		strings.Contains(e.Problem.Detail, "..") {
		t.Fatalf("Google Cloud refusing the read = %v", err)
	}
	if _, err := create(f, "compute"); !errors.As(err, new(*kernel.Invalid)) {
		t.Fatalf("a scope that is not Google's = %v", err)
	}
	f.ctx = context.Background()
	if _, err := create(f, "https://www.googleapis.com/auth/compute"); !is(err, problem.Unauthenticated) {
		t.Fatalf("without a principal = %v", err)
	}
	if _, err := f.srv.StackIntegrationGcpDelete(f.ctx, api.StackIntegrationGcpDeleteRequestObject{StackId: "infra"}); !is(err, problem.Unauthenticated) {
		t.Fatalf("delete without a principal = %v", err)
	}
}

func TestUnitAWorkerGCPIntegrationShowsTheCustomersProviderAndAccount(t *testing.T) {
	// The installation has no project: the worker generates the token.
	f, rows := newGCPFixture(nil)
	provider := "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/aws-hosts"
	email := "deploy@customer.iam.gserviceaccount.com"
	yes, audience := true, "api://infraweave-gcp"
	res, err := f.srv.StackIntegrationGcpCreate(f.ctx, api.StackIntegrationGcpCreateRequestObject{
		StackId: "infra", Body: &api.StackIntegrationGcpCreateRequest{
			TokenScopes: []string{"https://www.googleapis.com/auth/compute"}, GenerateCredentialsInWorker: &yes,
			WorkloadIdentityProvider: &provider, ServiceAccountEmail: &email, Audience: &audience,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	v := res.(api.StackIntegrationGcpCreate200JSONResponse).Body
	if !v.Activated || !v.GenerateCredentialsInWorker || v.WorkloadIdentityProvider == nil || *v.WorkloadIdentityProvider != provider ||
		v.ServiceAccountEmail == nil || *v.ServiceAccountEmail != email {
		t.Fatalf("created %+v", v)
	}
	for _, i := range rows.rows {
		if !i.Worker || i.Audience != audience {
			t.Fatalf("stored %+v", i)
		}
	}
	if _, err := f.srv.StackIntegrationGcpDelete(f.ctx, api.StackIntegrationGcpDeleteRequestObject{StackId: "infra"}); err != nil ||
		len(rows.rows) != 0 {
		t.Fatalf("delete = %v, rows %v", err, rows.rows)
	}
}
