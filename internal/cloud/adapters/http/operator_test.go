package cloudhttp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
	opapi "github.com/weaveplatform/infraweave/internal/platform/gen/operator"
	cursor "github.com/weaveplatform/infraweave/internal/platform/httpkit/page"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// tenancy is two accounts of one organization in memory: each with its
// stacks, its AWS and Azure integrations and its stacks' Google Cloud
// integrations, and the principals the clouds still hold.
type tenancy struct {
	stacks map[kernel.AccountID][]stacksapi.Stack
	aws    map[kernel.AccountID][]integration.Integration
	azure  map[kernel.AccountID][]integration.AzureIntegration
	gcp    map[kernel.AccountID]map[kernel.ULID]integration.GCPIntegration
	// applications and serviceAccounts are the principals Entra and
	// Google Cloud hold, by object ID and email.
	applications, serviceAccounts []string
	// graph and gcpRefusal fail each delete of an application or a service
	// account when set.
	graph, gcpRefusal error
	// refusal answers each stack delete when set.
	refusal error
	deleted []string
}

// opStore is integration.Store over a tenancy; what the operator never calls
// stays nil.
type opStore struct {
	integration.Store
	t *tenancy
}

func (s opStore) List(_ context.Context, acct kernel.AccountID, _ []kernel.ULID, legacy bool, p integration.Page) ([]integration.Integration, bool, error) {
	if !legacy {
		return nil, false, errBroken
	}
	var out []integration.Integration
	for _, i := range s.t.aws[acct] {
		if i.Name > p.After {
			out = append(out, i)
		}
	}
	if len(out) > p.Limit {
		return out[:p.Limit], true, nil
	}
	return out, false, nil
}

func (s opStore) Get(_ context.Context, acct kernel.AccountID, id kernel.ULID, _ integration.Lock) (integration.Integration, error) {
	for _, i := range s.t.aws[acct] {
		if i.ID == id {
			return i, nil
		}
	}
	return integration.Integration{}, fmt.Errorf("%w: integration %s", integration.ErrNotFound, id)
}

func (s opStore) Delete(_ context.Context, acct kernel.AccountID, id kernel.ULID) error {
	s.t.aws[acct] = slices.DeleteFunc(s.t.aws[acct], func(i integration.Integration) bool { return i.ID == id })
	return nil
}

func (s opStore) Audit(context.Context, kernel.AuditEntry) error { return nil }

// opAzure is integration.AzureStore over a tenancy.
type opAzure struct {
	integration.AzureStore
	t *tenancy
}

func (s opAzure) List(_ context.Context, acct kernel.AccountID, _ []kernel.ULID, _ integration.Page) ([]integration.AzureIntegration, bool, error) {
	return s.t.azure[acct], false, nil
}

func (s opAzure) Get(_ context.Context, acct kernel.AccountID, id kernel.ULID, _ integration.Lock) (integration.AzureIntegration, error) {
	for _, i := range s.t.azure[acct] {
		if i.ID == id {
			return i, nil
		}
	}
	return integration.AzureIntegration{}, fmt.Errorf("%w: Azure integration %s", integration.ErrNotFound, id)
}

func (s opAzure) Delete(_ context.Context, acct kernel.AccountID, id kernel.ULID) error {
	s.t.azure[acct] = slices.DeleteFunc(s.t.azure[acct], func(i integration.AzureIntegration) bool { return i.ID == id })
	return nil
}

// opGCP is integration.GCPStore over a tenancy.
type opGCP struct{ t *tenancy }

func (s opGCP) GetGCP(_ context.Context, acct kernel.AccountID, stack kernel.ULID) (integration.GCPIntegration, error) {
	i, ok := s.t.gcp[acct][stack]
	if !ok {
		return integration.GCPIntegration{}, integration.ErrNotFound
	}
	return i, nil
}

func (s opGCP) PutGCP(context.Context, integration.GCPIntegration) error { return errBroken }

func (s opGCP) DeleteGCP(_ context.Context, acct kernel.AccountID, stack kernel.ULID) error {
	delete(s.t.gcp[acct], stack)
	return nil
}

func (s opGCP) GCPOf(_ context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]integration.GCPIntegration, error) {
	out := map[kernel.ULID]integration.GCPIntegration{}
	for _, id := range stacks {
		if i, ok := s.t.gcp[acct][id]; ok {
			out[id] = i
		}
	}
	return out, nil
}

func (s opGCP) OldestGCP(context.Context, kernel.AccountID, int) ([]integration.GCPIntegration, error) {
	return nil, errBroken
}

// opApps is Entra's applications of a tenancy.
type opApps struct {
	integration.Applications
	t *tenancy
}

func (a opApps) Delete(_ context.Context, objectID string) error {
	if a.t.graph != nil {
		return a.t.graph
	}
	a.t.applications = slices.DeleteFunc(a.t.applications, func(o string) bool { return o == objectID })
	return nil
}

// opAccounts is Google Cloud's service accounts of a tenancy.
type opAccounts struct {
	integration.ServiceAccounts
	t *tenancy
}

func (a opAccounts) Delete(_ context.Context, email string) error {
	if a.t.gcpRefusal != nil {
		return a.t.gcpRefusal
	}
	a.t.serviceAccounts = slices.DeleteFunc(a.t.serviceAccounts, func(e string) bool { return e == email })
	return nil
}

// opStacks is the stacks domain over a tenancy: its reads, and its
// delete, which takes the stack's Google Cloud integration with its
// service account as the cloud domain's guard does.
type opStacks struct {
	stacksapi.Stacks
	t *tenancy
}

func (s opStacks) InSpaces(_ context.Context, acct kernel.AccountID, _ []kernel.ULID) ([]stacksapi.Stack, error) {
	return s.t.stacks[acct], nil
}

func (s opStacks) Get(_ context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error) {
	for _, st := range s.t.stacks[acct] {
		if st.ID == id {
			return st, nil
		}
	}
	return stacksapi.Stack{}, stacksapi.ErrNotFound
}

func (s opStacks) BySlug(_ context.Context, acct kernel.AccountID, slug string) (stacksapi.Stack, error) {
	for _, st := range s.t.stacks[acct] {
		if st.Slug == slug {
			return st, nil
		}
	}
	return stacksapi.Stack{}, stacksapi.ErrNotFound
}

func (s opStacks) DeleteStack(ctx context.Context, acct kernel.AccountID, id kernel.ULID, destroy bool, by string) error {
	if _, err := s.Get(ctx, acct, id); err != nil {
		return err
	}
	if s.t.refusal != nil {
		return s.t.refusal
	}
	s.t.stacks[acct] = slices.DeleteFunc(s.t.stacks[acct], func(st stacksapi.Stack) bool { return st.ID == id })
	delete(s.t.gcp[acct], id)
	s.t.deleted = append(s.t.deleted, fmt.Sprintf("%s %s destroy=%t by %s", acct, id, destroy, by))
	return nil
}

// opWorld is the operator partial over a tenancy of the organization
// acme, whose accounts main and dev are named in that order, called as
// the operator.
type opWorld struct {
	srv       OperatorServer
	t         *tenancy
	ctx       context.Context
	main, dev kernel.AccountID
	// web is dev's stack, which has a Google Cloud integration, and infra
	// main's.
	web, infra             stacksapi.Stack
	deploy                 integration.Integration
	prod                   integration.AzureIntegration
	email                  string
	organizationsLookedFor []string
}

func newOpWorld() *opWorld {
	w := &opWorld{main: kernel.NewAccountID(), dev: kernel.NewAccountID()}
	w.infra = stacksapi.Stack{ID: kernel.NewULID(), Account: w.main, Slug: "infra", Name: "Infra"}
	w.web = stacksapi.Stack{ID: kernel.NewULID(), Account: w.dev, Slug: "web", Name: "Web"}
	w.deploy = integration.Integration{Account: w.dev, ID: kernel.NewULID(), Name: "deploy"}
	w.prod = integration.AzureIntegration{Account: w.dev, ID: kernel.NewULID(), Name: "prod", ObjectID: "object-prod"}
	w.email = "iw-web@infraweave-test.iam.gserviceaccount.com"
	w.t = &tenancy{
		stacks: map[kernel.AccountID][]stacksapi.Stack{w.main: {w.infra}, w.dev: {w.web}},
		aws:    map[kernel.AccountID][]integration.Integration{w.dev: {w.deploy}},
		azure:  map[kernel.AccountID][]integration.AzureIntegration{w.dev: {w.prod}},
		gcp: map[kernel.AccountID]map[kernel.ULID]integration.GCPIntegration{
			w.main: {}, w.dev: {w.web.ID: {Account: w.dev, Stack: w.web.ID, ServiceAccountEmail: w.email}},
		},
		applications: []string{w.prod.ObjectID}, serviceAccounts: []string{w.email},
	}
	stacks := opStacks{t: w.t}
	svc := integration.New(integration.Deps{
		Store: opStore{t: w.t}, Azure: opAzure{t: w.t}, GCP: opGCP{t: w.t},
		ServiceAccounts: opAccounts{t: w.t}, Applications: opApps{t: w.t},
		DB: db{}, Spaces: spaces{top: kernel.NewULID()}, Accounts: accounts{}, Stacks: stacks, Authz: authz{},
	})
	orgAccounts := func(_ context.Context, slug string) ([]accessapi.OrganizationAccount, bool, error) {
		w.organizationsLookedFor = append(w.organizationsLookedFor, slug)
		switch slug {
		case "acme":
			return []accessapi.OrganizationAccount{
				{ID: w.main, Slug: "main", Name: "Main"}, {ID: w.dev, Slug: "dev", Name: "Dev"},
			}, true, nil
		case "down":
			return nil, false, errBroken
		}
		return nil, false, nil
	}
	w.srv = NewOperatorServer(svc, orgAccounts, stacks)
	w.ctx = kernel.WithPrincipal(context.Background(), kernel.Principal{
		Kind: kernel.PrincipalOperator, ActorID: kernel.NewULID(), Login: "operator-key",
	})
	return w
}

func (w *opWorld) contents(t *testing.T, cursor *string, limit int32) opapi.OrganizationContentsPage {
	t.Helper()
	res, err := w.srv.OrganizationContents(w.ctx, opapi.OrganizationContentsRequestObject{
		Organization: "acme", Params: opapi.OrganizationContentsParams{Cursor: cursor, Limit: &limit},
	})
	if err != nil {
		t.Fatal(err)
	}
	return res.(opapi.OrganizationContents200JSONResponse).Body
}

func (w *opWorld) deleteIntegration(kind opapi.OrganizationIntegrationDeleteParamsKind, id string) error {
	_, err := w.srv.OrganizationIntegrationDelete(w.ctx, opapi.OrganizationIntegrationDeleteRequestObject{
		Organization: "acme", Kind: kind, Integration: id,
	})
	return err
}

func (w *opWorld) deleteStack(id string) error {
	_, err := w.srv.OrganizationStackDelete(w.ctx, opapi.OrganizationStackDeleteRequestObject{
		Organization: "acme", Stack: id,
	})
	return err
}

func TestUnitOperatorListsAnOrganizationsStacksAndIntegrationsAccountByAccount(t *testing.T) {
	w := newOpWorld()
	first := w.contents(t, nil, 1)
	if len(first.Items) != 1 || first.NextCursor == nil {
		t.Fatalf("first page %+v", first)
	}
	if got, want := first.Items[0], (opapi.AccountContents{
		Id: w.main.String(), Slug: "main", Name: "Main",
		Stacks:       []opapi.ContentItem{{Kind: opapi.ContentItemKindStack, Id: w.infra.ID.String(), Name: "Infra"}},
		Integrations: []opapi.ContentItem{},
	}); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("main = %+v, want %+v", got, want)
	}
	second := w.contents(t, first.NextCursor, 1)
	if len(second.Items) != 1 || second.NextCursor != nil {
		t.Fatalf("second page %+v", second)
	}
	if got, want := second.Items[0], (opapi.AccountContents{
		Id: w.dev.String(), Slug: "dev", Name: "Dev",
		Stacks: []opapi.ContentItem{{Kind: opapi.ContentItemKindStack, Id: w.web.ID.String(), Name: "Web"}},
		Integrations: []opapi.ContentItem{
			{Kind: opapi.ContentItemKindAws, Id: w.deploy.ID.String(), Name: "deploy"},
			{Kind: opapi.ContentItemKindAzure, Id: w.prod.ID.String(), Name: "prod"},
			{Kind: opapi.ContentItemKindGcp, Id: w.web.ID.String(), Name: w.email},
		},
	}); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("dev = %+v, want %+v", got, want)
	}
	if all := w.contents(t, nil, 20); len(all.Items) != 2 || all.NextCursor != nil {
		t.Errorf("one page of both = %+v", all)
	}

	for name, req := range map[string]opapi.OrganizationContentsRequestObject{
		"a cursor of another list": {Organization: "acme", Params: opapi.OrganizationContentsParams{Cursor: new("nope")}},
		"a cursor of no account":   {Organization: "acme", Params: opapi.OrganizationContentsParams{Cursor: w.cursorOf(t, kernel.NewULID().String())}},
	} {
		if _, err := w.srv.OrganizationContents(w.ctx, req); !is(err, problem.InvalidCursor) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if _, err := w.srv.OrganizationContents(w.ctx, opapi.OrganizationContentsRequestObject{Organization: "initech"}); !is(err, problem.NotFound) {
		t.Errorf("no such organization = %v", err)
	}
	if _, err := w.srv.OrganizationContents(w.ctx, opapi.OrganizationContentsRequestObject{Organization: "down"}); !errors.Is(err, errBroken) {
		t.Errorf("the access domain failing = %v", err)
	}
}

// cursorOf is the contents list's cursor after the account id.
func (w *opWorld) cursorOf(t *testing.T, id string) *string {
	t.Helper()
	c, err := cursor.Encode(contentsList, kernel.Cursor[string]{Key: id, ID: id})
	if err != nil {
		t.Fatal(err)
	}
	return &c
}

func TestUnitOperatorDeletesAStackInTheAccountThatHoldsIt(t *testing.T) {
	w := newOpWorld()
	if err := w.deleteStack(w.web.ID.String()); err != nil {
		t.Fatal(err)
	}
	if want := []string{fmt.Sprintf("%s %s destroy=false by operator-key", w.dev, w.web.ID)}; !slices.Equal(w.t.deleted, want) {
		t.Errorf("deleted %v, want %v", w.t.deleted, want)
	}
	if len(w.t.gcp[w.dev]) != 0 {
		t.Errorf("the stack's Google Cloud integration stays: %v", w.t.gcp[w.dev])
	}
	for name, id := range map[string]string{
		"a stack deleted": w.web.ID.String(), "a stack of no account": kernel.NewULID().String(), "no ULID": "web",
	} {
		if err := w.deleteStack(id); !is(err, problem.NotFound) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if _, err := w.srv.OrganizationStackDelete(w.ctx, opapi.OrganizationStackDeleteRequestObject{
		Organization: "initech", Stack: w.infra.ID.String(),
	}); !is(err, problem.NotFound) {
		t.Errorf("no such organization = %v", err)
	}
}

func TestUnitOperatorPassesAStacksRefusalThrough(t *testing.T) {
	w := newOpWorld()
	w.t.refusal = &kernel.Invalid{Detail: "Stacks depend on infra: web."}
	err := w.deleteStack(w.infra.ID.String())
	if e, ok := errors.AsType[*problem.Error](err); !ok || !is(err, problem.InvalidState) ||
		e.Problem.Detail != "Stacks depend on infra: web." {
		t.Errorf("dependants = %v", err)
	}
	w.t.refusal = stacksapi.ErrDeleting
	if err := w.deleteStack(w.infra.ID.String()); !is(err, problem.InvalidState) {
		t.Errorf("a deleting stack = %v", err)
	}
	w.t.refusal = errBroken
	if err := w.deleteStack(w.infra.ID.String()); !errors.Is(err, errBroken) {
		t.Errorf("a failing delete = %v", err)
	}
	if len(w.t.stacks[w.main]) != 1 {
		t.Errorf("a refused stack is gone: %v", w.t.stacks[w.main])
	}
	if _, err := w.srv.OrganizationStackDelete(context.Background(), opapi.OrganizationStackDeleteRequestObject{
		Organization: "acme", Stack: w.infra.ID.String(),
	}); !is(err, problem.Unauthenticated) {
		t.Errorf("without a principal = %v", err)
	}
}

func TestUnitOperatorDeletesEachIntegrationWithTheCloudPrincipalItCreated(t *testing.T) {
	w := newOpWorld()
	for _, c := range []struct {
		kind opapi.OrganizationIntegrationDeleteParamsKind
		id   string
	}{
		{opapi.OrganizationIntegrationDeleteParamsKindAws, w.deploy.ID.String()},
		{opapi.OrganizationIntegrationDeleteParamsKindAzure, w.prod.ID.String()},
		{opapi.OrganizationIntegrationDeleteParamsKindGcp, w.web.ID.String()},
	} {
		if err := w.deleteIntegration(c.kind, c.id); err != nil {
			t.Fatalf("delete %s %s: %v", c.kind, c.id, err)
		}
		if err := w.deleteIntegration(c.kind, c.id); !is(err, problem.NotFound) {
			t.Errorf("%s deleted again = %v", c.kind, err)
		}
	}
	if len(w.t.aws[w.dev]) != 0 || len(w.t.azure[w.dev]) != 0 || len(w.t.gcp[w.dev]) != 0 {
		t.Errorf("integrations stay: %v %v %v", w.t.aws, w.t.azure, w.t.gcp)
	}
	if len(w.t.applications) != 0 || len(w.t.serviceAccounts) != 0 {
		t.Errorf("Entra holds %v and Google Cloud %v", w.t.applications, w.t.serviceAccounts)
	}
	if len(w.t.stacks[w.dev]) != 1 {
		t.Errorf("the Google Cloud integration's stack is gone")
	}
	for name, c := range map[string]struct {
		kind opapi.OrganizationIntegrationDeleteParamsKind
		id   string
	}{
		"an AWS ID that is no ULID":  {opapi.OrganizationIntegrationDeleteParamsKindAws, "deploy"},
		"a GCP stack of no ULID":     {opapi.OrganizationIntegrationDeleteParamsKindGcp, "web"},
		"a GCP stack of none":        {opapi.OrganizationIntegrationDeleteParamsKindGcp, kernel.NewULID().String()},
		"another account's stack ID": {opapi.OrganizationIntegrationDeleteParamsKindGcp, w.infra.ID.String()},
		"a kind of no cloud":         {"oracle", w.deploy.ID.String()},
	} {
		if err := w.deleteIntegration(c.kind, c.id); !is(err, problem.NotFound) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if _, err := w.srv.OrganizationIntegrationDelete(w.ctx, opapi.OrganizationIntegrationDeleteRequestObject{
		Organization: "initech", Kind: opapi.OrganizationIntegrationDeleteParamsKindAws, Integration: w.deploy.ID.String(),
	}); !is(err, problem.NotFound) {
		t.Errorf("no such organization = %v", err)
	}
	if _, err := w.srv.OrganizationIntegrationDelete(context.Background(), opapi.OrganizationIntegrationDeleteRequestObject{
		Organization: "acme", Kind: opapi.OrganizationIntegrationDeleteParamsKindAws, Integration: w.deploy.ID.String(),
	}); !is(err, problem.Unauthenticated) {
		t.Errorf("without a principal = %v", err)
	}
}

func TestUnitOperatorKeepsAnIntegrationWhoseCloudRefusesItsPrincipalsDelete(t *testing.T) {
	w := newOpWorld()
	w.t.graph = &integration.GraphFailure{Status: http.StatusServiceUnavailable, Code: "serviceNotAvailable", Err: errBroken}
	if err := w.deleteIntegration(opapi.OrganizationIntegrationDeleteParamsKindAzure, w.prod.ID.String()); !is(err, problem.ServiceUnavailable) {
		t.Errorf("Graph failing = %v", err)
	}
	w.t.gcpRefusal = &integration.GCPRefused{Status: http.StatusForbidden, Reason: "PERMISSION_DENIED", Err: errBroken}
	if err := w.deleteIntegration(opapi.OrganizationIntegrationDeleteParamsKindGcp, w.web.ID.String()); !is(err, problem.UpstreamError) {
		t.Errorf("Google Cloud refusing = %v", err)
	}
	if len(w.t.azure[w.dev]) != 1 || len(w.t.gcp[w.dev]) != 1 || len(w.t.applications) != 1 || len(w.t.serviceAccounts) != 1 {
		t.Errorf("a refused delete removed something: %v %v %v %v", w.t.azure, w.t.gcp, w.t.applications, w.t.serviceAccounts)
	}
	w.t.graph, w.t.gcpRefusal = nil, nil
	if err := w.deleteIntegration(opapi.OrganizationIntegrationDeleteParamsKindAzure, w.prod.ID.String()); err != nil {
		t.Errorf("the retry = %v", err)
	}
}
