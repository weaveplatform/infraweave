package registryhttp_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryhttp "github.com/weaveplatform/infraweave/internal/registry/adapters/http"
	"github.com/weaveplatform/infraweave/internal/registry/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/core/port"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

var errDown = errors.New("down")

// noTx is a transaction that commits and rolls back nothing, for a store
// that keeps its rows in memory.
type noTx struct{ pgx.Tx }

func (noTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (noTx) Commit(context.Context) error   { return nil }
func (noTx) Rollback(context.Context) error { return nil }

type db struct{}

func (db) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return noTx{}, nil }

// store keeps modules in memory by slug, failing every call when down;
// after is the cursor the last search started after.
type store struct {
	port.Store

	rows  map[string]port.Module
	down  bool
	after string
}

func (s *store) err() error {
	if s.down {
		return errDown
	}
	return nil
}

func (s *store) Starred(context.Context, kernel.AccountID, kernel.ULID, port.Actor) (bool, error) {
	return false, s.err()
}

func (s *store) Create(_ context.Context, m port.Module) error {
	if s.down {
		return errDown
	}
	s.rows[m.Slug] = m
	return nil
}

func (s *store) BySlug(_ context.Context, _ kernel.AccountID, slug string, _ port.Lock) (port.Module, error) {
	if s.down {
		return port.Module{}, errDown
	}
	m, ok := s.rows[slug]
	if !ok {
		return port.Module{}, port.ErrNotFound
	}
	return m, nil
}

func (s *store) Write(ctx context.Context, m port.Module) error { return s.Create(ctx, m) }

func (s *store) Delete(_ context.Context, _ kernel.AccountID, id kernel.ULID) error {
	maps.DeleteFunc(s.rows, func(_ string, m port.Module) bool { return m.ID == id })
	return s.err()
}

func (s *store) PoolIDs(context.Context, kernel.AccountID) ([]kernel.ULID, error) {
	return nil, s.err()
}

// Search answers the modules by slug, a page of in.First when it names a
// size.
func (s *store) Search(_ context.Context, _ kernel.AccountID, in search.Input, _ port.Scope) (search.Result[port.Module], error) {
	if s.down {
		return search.Result[port.Module]{}, errDown
	}
	s.after = in.After
	var out search.Result[port.Module]
	for _, slug := range slices.Sorted(maps.Keys(s.rows)) {
		if slug <= in.After {
			continue
		}
		if in.First != nil && len(out.Edges) == int(*in.First) {
			out.HasNext = true
			break
		}
		out.Edges = append(out.Edges, search.Edge[port.Module]{Cursor: slug, Node: s.rows[slug]})
		out.End = slug
	}
	return out, nil
}

func (s *store) Suggest(context.Context, kernel.AccountID, search.SuggestionsInput, port.Scope) (search.Suggestions, error) {
	return search.Suggestions{}, s.err()
}

func (s *store) ModuleContexts(context.Context, kernel.AccountID, kernel.ULID) ([]configapi.ModuleContextAttachment, error) {
	return nil, s.err()
}

func (s *store) Elements(context.Context, kernel.AccountID, kernel.ULID) ([]configapi.Element, error) {
	return []configapi.Element{{Name: "OWN", Value: crypt.NewValue([]byte("own"))}}, s.err()
}

func (s *store) ModulePolicies(context.Context, kernel.AccountID, kernel.ULID) ([]policyapi.ModulePolicyAttachment, error) {
	return nil, s.err()
}

// access is an account of the top space and team, in each of which a
// principal may act, failing every call when down.
type access struct {
	team kernel.ULID
	top  kernel.ULID
	down bool
}

func (a *access) err() error {
	if a.down {
		return errDown
	}
	return nil
}

func (a *access) Hold(context.Context, kernel.AccountID, kernel.ULID) error { return a.err() }

func (a *access) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	if slug != "team" {
		return kernel.ULID{}, accessapi.ErrNoSpace
	}
	return a.team, a.err()
}

func (a *access) Slugs(context.Context, kernel.AccountID) (map[kernel.ULID]string, error) {
	return map[kernel.ULID]string{a.top: "root", a.team: "team"}, a.err()
}

func (a *access) Tree(context.Context, kernel.AccountID) ([]accessapi.SpaceNode, error) {
	return []accessapi.SpaceNode{{ID: a.top, Slug: "root"}, {ID: a.team, Slug: "team", Parent: a.top}}, a.err()
}

func (a *access) Authorize(context.Context, kernel.Principal, accessapi.Action, kernel.ULID) (bool, error) {
	return true, a.err()
}

func (a *access) Reachable(context.Context, kernel.Principal, accessapi.Action) ([]kernel.ULID, error) {
	return []kernel.ULID{a.top, a.team}, a.err()
}

func (a *access) Holds(context.Context, kernel.Principal, accessapi.Action) (bool, error) {
	return true, a.err()
}

func (a *access) Actions(context.Context, kernel.Principal, kernel.ULID) ([]accessapi.Action, error) {
	return []accessapi.Action{accessapi.ActionSpaceRead, accessapi.ActionSpaceWrite}, a.err()
}

// accounts names every account acme, failing when down.
type accounts struct{ down bool }

func (a *accounts) Slug(context.Context, kernel.AccountID) (string, error) {
	if a.down {
		return "", errDown
	}
	return "acme", nil
}

// pools holds every pool.
type pools struct{}

func (pools) Hold(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) error { return nil }

// contexts answers attached for every module, failing when down.
type contexts struct {
	attached []configapi.AttachedContext
	down     bool
}

func (c *contexts) AttachedContexts(context.Context, kernel.AccountID, []configapi.ModuleContextAttachment) ([]configapi.AttachedContext, error) {
	if c.down {
		return nil, errDown
	}
	return c.attached, nil
}

// environment resolves every module to resolved, failing when down.
type environment struct {
	configapi.Environment

	resolved configapi.Resolved
	down     bool
}

func (e *environment) ResolveFor(context.Context, kernel.AccountID, configapi.ResolveRequest) (configapi.Resolved, error) {
	if e.down {
		return configapi.Resolved{}, errDown
	}
	return e.resolved, nil
}

// policies answers attached for every module, failing when down.
type policies struct {
	attached []policyapi.AttachedPolicy
	down     bool
}

func (p *policies) AttachedPolicies(context.Context, kernel.Principal, policyapi.Module, []policyapi.ModulePolicyAttachment) ([]policyapi.AttachedPolicy, error) {
	if p.down {
		return nil, errDown
	}
	return p.attached, nil
}

type fixture struct {
	srv         registryhttp.Server
	store       *store
	access      *access
	accounts    *accounts
	contexts    *contexts
	environment *environment
	policies    *policies
	requests    *requests
	svc         *module.Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		store:       &store{rows: map[string]port.Module{}},
		access:      &access{team: kernel.NewULID(), top: kernel.NewULID()},
		accounts:    &accounts{},
		contexts:    &contexts{},
		environment: &environment{},
		policies:    &policies{},
		requests:    &requests{},
	}
	svc := module.New(module.Deps{Store: f.store, DB: db{}, Spaces: f.access, Authz: f.access, Pools: pools{}})
	f.svc = svc
	f.srv = registryhttp.New(svc, f.access, f.access, f.accounts, registryhttp.Attached{
		Contexts: f.contexts, Environment: f.environment, Policies: f.policies,
	}, "registry.example.com")
	return f
}

func signedIn(t *testing.T) context.Context {
	t.Helper()
	return kernel.WithPrincipal(t.Context(), kernel.Principal{
		Kind: kernel.PrincipalAPIKey, ActorID: kernel.NewULID(), AccountID: kernel.NewAccountID(),
		Source: "api", Identity: "admin",
	})
}

// create creates terraform-aws-vpc in team.
func (f *fixture) create(ctx context.Context, t *testing.T) api.Module {
	t.Helper()
	res, err := f.srv.ModuleCreate(ctx, api.ModuleCreateRequestObject{Body: &api.ModuleCreateInput{
		Repository: "terraform-aws-vpc", UpdateInput: api.ModuleUpdateInput{Branch: "main", Space: new("team")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return res.(api.ModuleCreate201JSONResponse).Body
}

// calls are every handler's call on terraform-aws-vpc in ctx.
func (f *fixture) calls(ctx context.Context) map[string]func() error {
	result := func(_ any, err error) error { return err }
	body := func() *api.ModuleUpdateV2Input {
		return &api.ModuleUpdateV2Input{Repository: "terraform-aws-vpc", Branch: "dev"}
	}
	return map[string]func() error{
		"ModuleCreate": func() error {
			return result(f.srv.ModuleCreate(ctx, api.ModuleCreateRequestObject{Body: &api.ModuleCreateInput{
				Repository: "terraform-aws-net", UpdateInput: api.ModuleUpdateInput{Branch: "main"},
			}}))
		},
		"Module": func() error { return result(f.srv.Module(ctx, api.ModuleRequestObject{ModuleId: "terraform-aws-vpc"})) },
		"Modules": func() error {
			return result(f.srv.Modules(ctx, api.ModulesRequestObject{}))
		},
		"SearchModules": func() error {
			return result(f.srv.SearchModules(ctx, api.SearchModulesRequestObject{Body: &api.SearchModulesRequest{}}))
		},
		"SearchModulesSuggestions": func() error {
			return result(f.srv.SearchModulesSuggestions(ctx, api.SearchModulesSuggestionsRequestObject{
				Body: &api.SearchModulesSuggestionsRequest{},
			}))
		},
		"ModuleUpdateV2": func() error {
			return result(f.srv.ModuleUpdateV2(ctx, api.ModuleUpdateV2RequestObject{ModuleId: "terraform-aws-vpc", Body: body()}))
		},
		"ModulePatch": func() error {
			return result(f.srv.ModulePatch(ctx, api.ModulePatchRequestObject{
				ModuleId: "terraform-aws-vpc", Body: &api.MergePatch{"branch": "dev"},
			}))
		},
		"ModuleDisable": func() error {
			return result(f.srv.ModuleDisable(ctx, api.ModuleDisableRequestObject{ModuleId: "terraform-aws-vpc"}))
		},
		"ModuleEnable": func() error {
			return result(f.srv.ModuleEnable(ctx, api.ModuleEnableRequestObject{ModuleId: "terraform-aws-vpc"}))
		},
		"ModuleDelete": func() error {
			return result(f.srv.ModuleDelete(ctx, api.ModuleDeleteRequestObject{ModuleId: "terraform-aws-vpc"}))
		},
	}
}

// TestUnitUnauthenticated checks that every handler refuses a request
// with no principal as 401.
func TestUnitUnauthenticated(t *testing.T) {
	t.Parallel()
	for name, call := range newFixture(t).calls(t.Context()) {
		if pe, ok := errors.AsType[*problem.Error](call()); !ok || pe.Problem.Status != 401 {
			t.Errorf("%s with no principal = %v", name, pe)
		}
	}
}

// TestUnitFailures checks that a failing store, access domain, accounts
// or a domain whose attachments a module's view shows fails each handler
// that reaches it, not as a refusal; the suggestions read no view.
func TestUnitFailures(t *testing.T) {
	t.Parallel()
	searches := []string{"SearchModulesSuggestions"}
	for name, c := range map[string]struct {
		fail   func(*fixture)
		search bool
	}{
		"store":       {func(f *fixture) { f.store.down = true }, true},
		"access":      {func(f *fixture) { f.access.down = true }, true},
		"accounts":    {func(f *fixture) { f.accounts.down = true }, false},
		"contexts":    {func(f *fixture) { f.contexts.down = true }, false},
		"environment": {func(f *fixture) { f.environment.down = true }, false},
		"policies":    {func(f *fixture) { f.policies.down = true }, false},
		"requests": {func(f *fixture) {
			f.requests.down = true
			f.svc.BindPullRequests(f.requests)
		}, false},
	} {
		ctx := signedIn(t)
		f := newFixture(t)
		for call := range f.calls(ctx) {
			f := newFixture(t)
			f.create(ctx, t)
			c.fail(f)
			err := f.calls(ctx)[call]()
			if !c.search && slices.Contains(searches, call) {
				if err != nil {
					t.Errorf("%s with the %s down = %v; want it answered", call, name, err)
				}
				continue
			}
			if !errors.Is(err, errDown) {
				t.Errorf("%s with the %s down = %v", call, name, err)
			}
		}
	}
}

// TestUnitModuleViewAnswersItsSettingsAndAttachments checks that a
// module created with its name, provider, namespace, workflow tool and
// sparse checkout paths answers each, with its source address on the
// installation's host; that its attached contexts answer their hooks and
// an empty list for no labels, a mounted write-only element as a file
// without its value, and each resolved element of a context with that
// context; and that an attached policy answers an empty list for no
// labels, its template's slug and its evaluations of the module.
func TestUnitModuleViewAnswersItsSettingsAndAttachments(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := signedIn(t)
	attachment := configapi.ModuleContextAttachment{ID: kernel.NewULID(), Context: kernel.NewULID(), Priority: 1}
	mounted := configapi.Element{Name: "/etc/key", FileMount: true, WriteOnly: true, Value: crypt.NewValue([]byte("k"))}
	f.contexts.attached = []configapi.AttachedContext{{
		Attachment: attachment, Slug: "prod", Name: "Prod",
		Hooks:  map[string][]string{stacksapi.BeforeInit: {"make init"}},
		Config: []configapi.Element{mounted},
	}}
	f.environment.resolved = configapi.Resolved{Elements: []configapi.Element{
		{Name: "OWN", Source: configapi.SourceModule, Value: crypt.NewValue([]byte("own"))},
		{Name: "/etc/key", FileMount: true, WriteOnly: true, Context: "prod", Value: crypt.NewValue([]byte("k"))},
	}}
	evaluation := kernel.NewULID()
	f.policies.attached = []policyapi.AttachedPolicy{{
		Attachment: policyapi.ModulePolicyAttachment{ID: kernel.NewULID(), Policy: kernel.NewULID()},
		Name:       "plan", Type: "PLAN", Body: "package spacelift", TemplateSlug: new("impact-radius"),
		Evaluations: []policyapi.EvaluationRecord{{ID: evaluation, Outcome: "warn", At: time.Unix(1700000000, 0)}},
	}}
	tool := api.TerraformWorkflowToolOPENTOFU
	res, err := f.srv.ModuleCreate(ctx, api.ModuleCreateRequestObject{Body: &api.ModuleCreateInput{
		Repository: "infra", Name: new("vpc"), TerraformProvider: new("aws"), Namespace: new("acme-org"),
		WorkflowTool: &tool,
		UpdateInput: api.ModuleUpdateInput{
			Branch: "main", Space: new("team"), GitSparseCheckoutPaths: &[]string{"modules/vpc"},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	v := res.(api.ModuleCreate201JSONResponse).Body
	if v.Id != "terraform-aws-vpc" || v.Namespace != "acme-org" || v.WorkflowTool != tool ||
		v.ModuleSource != "registry.example.com/acme/vpc/aws" || v.Space != "team" || !v.CanWrite ||
		v.GitSparseCheckoutPaths == nil || !slices.Equal(*v.GitSparseCheckoutPaths, []string{"modules/vpc"}) {
		t.Errorf("created module = %+v", v)
	}
	if len(v.AttachedContexts) != 1 {
		t.Fatalf("attachedContexts = %+v", v.AttachedContexts)
	}
	c := v.AttachedContexts[0]
	if c.ContextLabels == nil || len(c.ContextLabels) != 0 || !slices.Equal(c.ContextHooks.BeforeInit, []string{"make init"}) ||
		c.ContextHooks.AfterApply == nil || len(c.Config) != 1 || c.Config[0].Type != api.FILEMOUNT || c.Config[0].Value != nil {
		t.Errorf("attached context = %+v", c)
	}
	if len(v.Config) != 1 || v.Config[0].Id != "OWN" || v.Config[0].Value == nil || *v.Config[0].Value != "own" {
		t.Errorf("config = %+v", v.Config)
	}
	if len(v.RuntimeConfig) != 2 || v.RuntimeConfig[0].Context != nil ||
		v.RuntimeConfig[1].Context == nil || v.RuntimeConfig[1].Context.ContextId != "prod" {
		t.Errorf("runtimeConfig = %+v", v.RuntimeConfig)
	}
	if len(v.AttachedPolicies) != 1 {
		t.Fatalf("attachedPolicies = %+v", v.AttachedPolicies)
	}
	p := v.AttachedPolicies[0]
	if p.PolicyLabels == nil || p.PolicyName != "plan" || p.PolicyTemplateSlug == nil || *p.PolicyTemplateSlug != "impact-radius" ||
		!slices.Equal(p.EvaluationRecords, []api.PolicyEvaluationRecord{{Key: evaluation.String(), Outcome: "warn", Timestamp: 1700000000}}) {
		t.Errorf("attached policy = %+v", p)
	}
}

// TestUnitModuleViewWithoutAttachmentReaders checks that a module's view
// answers empty attachment lists while no domain that reads them is
// bound.
func TestUnitModuleViewWithoutAttachmentReaders(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	svc := module.New(module.Deps{Store: f.store, DB: db{}, Spaces: f.access, Authz: f.access, Pools: pools{}})
	f.srv = registryhttp.New(svc, f.access, f.access, f.accounts, registryhttp.Attached{}, "registry.example.com")
	v := f.create(signedIn(t), t)
	if v.AttachedContexts == nil || len(v.AttachedContexts) != 0 || len(v.AttachedPolicies) != 0 ||
		len(v.Config) != 0 || len(v.RuntimeConfig) != 0 {
		t.Errorf("view without readers = %+v", v)
	}
}

// TestUnitModulePatchKeepsWhatItLeavesOut checks that a merge patch
// keeps the sparse checkout paths and the worker pool it does not name,
// and that a replacement sets the paths it names.
func TestUnitModulePatchKeepsWhatItLeavesOut(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := signedIn(t)
	pool := kernel.NewULID().String()
	f.create(ctx, t)
	res, err := f.srv.ModuleUpdateV2(ctx, api.ModuleUpdateV2RequestObject{ModuleId: "terraform-aws-vpc", Body: &api.ModuleUpdateV2Input{
		Repository: "terraform-aws-vpc", Branch: "main", Space: new("team"), WorkerPool: &pool,
		GitSparseCheckoutPaths: &[]string{"a", "b"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	put := res.(api.ModuleUpdateV2200JSONResponse).Body
	if put.GitSparseCheckoutPaths == nil || !slices.Equal(*put.GitSparseCheckoutPaths, []string{"a", "b"}) ||
		put.WorkerPool == nil || put.WorkerPool.Id != pool {
		t.Fatalf("replaced module = %+v", put)
	}
	patched, err := f.srv.ModulePatch(ctx, api.ModulePatchRequestObject{
		ModuleId: "terraform-aws-vpc", Body: &api.MergePatch{"description": "networks"},
	})
	if err != nil {
		t.Fatal(err)
	}
	v := patched.(api.ModulePatch200JSONResponse).Body
	if v.Description == nil || *v.Description != "networks" || v.Space != "team" ||
		v.GitSparseCheckoutPaths == nil || !slices.Equal(*v.GitSparseCheckoutPaths, []string{"a", "b"}) ||
		v.WorkerPool == nil || v.WorkerPool.Id != pool {
		t.Errorf("patched module = %+v", v)
	}
}

// TestUnitModulesPagesWithACursor checks that a page the limit cuts
// short names the cursor the next page starts after, and that the last
// page names none.
func TestUnitModulesPagesWithACursor(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := signedIn(t)
	f.create(ctx, t)
	if _, err := f.srv.ModuleCreate(ctx, api.ModuleCreateRequestObject{Body: &api.ModuleCreateInput{
		Repository: "terraform-aws-net", UpdateInput: api.ModuleUpdateInput{Branch: "main"},
	}}); err != nil {
		t.Fatal(err)
	}
	limit := api.Limit(1)
	res, err := f.srv.Modules(ctx, api.ModulesRequestObject{Params: api.ModulesParams{Limit: &limit}})
	if err != nil {
		t.Fatal(err)
	}
	page := res.(api.Modules200JSONResponse).Body
	if len(page.Items) != 1 || page.Items[0].Id != "terraform-aws-net" || page.NextCursor == nil || *page.NextCursor != "terraform-aws-net" {
		t.Errorf("first page = %+v", page)
	}
	res, err = f.srv.Modules(ctx, api.ModulesRequestObject{Params: api.ModulesParams{Cursor: page.NextCursor}})
	if err != nil {
		t.Fatal(err)
	}
	last := res.(api.Modules200JSONResponse).Body
	if f.store.after != "terraform-aws-net" || len(last.Items) != 1 || last.Items[0].Id != "terraform-aws-vpc" || last.NextCursor != nil {
		t.Errorf("last page after %q = %+v", f.store.after, last)
	}
}
