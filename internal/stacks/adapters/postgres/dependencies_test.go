package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	stackshttp "github.com/weaveplatform/infraweave/internal/stacks/adapters/http"
	"github.com/weaveplatform/infraweave/internal/stacks/adapters/postgres"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/dependency"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
)

// graphFixture is the fixture with SPACE_ADMIN for the admin and
// STACK_UPDATE for the admin and the writer in the team space, and the
// stacks slugs created there.
func graphFixture(t *testing.T, slugs ...string) (fixture, map[string]stack.Stack) {
	t.Helper()
	f := newFixture(t)
	f.authz[f.admin.Caller()][f.team] = append(f.authz[f.admin.Caller()][f.team],
		accessapi.ActionStackUpdate, accessapi.ActionStackDelete, accessapi.ActionSpaceAdmin)
	f.authz[f.writer.Caller()][f.team] = append(f.authz[f.writer.Caller()][f.team], accessapi.ActionStackUpdate)
	out := map[string]stack.Stack{}
	for _, slug := range slugs {
		st, err := f.svc.Create(t.Context(), f.admin, slug, false, "", input(slug))
		if err != nil {
			t.Fatal(err)
		}
		out[slug] = st
	}
	return f, out
}

// hiddenStack inserts the stack slug into the hidden space, which no
// principal of the fixture reads.
func (f fixture) hiddenStack(t *testing.T, slug string) kernel.ULID {
	t.Helper()
	id := kernel.NewULID()
	if _, err := f.db.Exec(t.Context(), `INSERT INTO stacks (account_id, id, slug, space_id, name,
			repository, branch, provider, vendor)
		VALUES ($1, $2, $3, $4, $3, 'infra', 'main', 'GIT', 'terraform')`,
		f.acct, id, slug, f.hidden); err != nil {
		t.Fatal(err)
	}
	return id
}

func edgesOf(ds []stacksapi.Dependency) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		out = append(out, d.Stack.Slug+">"+d.DependsOn.Slug)
	}
	return out
}

func viewEdges(ds []api.StackDependency) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		out = append(out, d.Stack.Id+">"+d.DependsOnStack.Id)
	}
	return out
}

func detail(t *testing.T, err error) string {
	t.Helper()
	return answered(t, err).Detail
}

// answered is the problem the API answers err with, failing when err is
// nil.
func answered(t *testing.T, err error) problem.Problem {
	t.Helper()
	if err == nil {
		t.Fatal("err = nil, want a refusal")
	}
	rec := httptest.NewRecorder()
	problem.ResponseError(rec, nil, err)
	var p problem.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestAccDependencyRoutes drives the dependency operations through the
// domain's partial: a chain is accepted and a cycle refused naming it, a
// batch with a cycle stores nothing, only triggerAlways changes, the
// stack view shows each stack's place in the graph, and an upstream with
// dependants is not deleted while a stack with only upstreams is, its
// edges with it.
func TestAccDependencyRoutes(t *testing.T) {
	f, stacks := graphFixture(t, "a", "b", "c", "d")
	ctx := t.Context()
	s := stackshttp.New(f.svc, f.graph, f.authz, f.spaces, f.catalog)
	admin := kernel.WithPrincipal(ctx, f.admin)
	reader := kernel.WithPrincipal(ctx, f.reader)
	create := func(c context.Context, stack, on string) (api.StackDependency, error) {
		r, err := s.StackDependencyCreate(c, api.StackDependencyCreateRequestObject{
			Body: &api.StackDependencyInput{StackId: stack, DependsOnStackId: on},
		})
		if err != nil {
			return api.StackDependency{}, err
		}
		return r.(api.StackDependencyCreate201JSONResponse).Body, nil
	}
	ab, err := create(admin, "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	if ab.Stack.Id != "a" || ab.Stack.Space.Id != "team" || ab.DependsOnStack.Id != "b" ||
		ab.DependsOnStack.Name != "b" || ab.TriggerAlways || ab.References == nil || ab.ReferenceCount != 0 {
		t.Errorf("created %+v", ab)
	}
	upstream, err := s.Stack(admin, api.StackRequestObject{StackId: "b"})
	if err != nil {
		t.Fatal(err)
	}
	whole := upstream.(api.Stack200JSONResponse).Body
	if ab.Stack.VendorConfig == nil || whole.VendorConfig == nil ||
		!reflect.DeepEqual(ab.DependsOnStack.VendorConfig, whole.VendorConfig) || len(whole.IsDependedOnBy) != 1 ||
		!reflect.DeepEqual(whole.IsDependedOnBy[0].DependsOnStack.VendorConfig, whole.VendorConfig) {
		t.Errorf("a dependency's vendorConfig = %+v, its stack's %+v", ab.DependsOnStack.VendorConfig, whole.VendorConfig)
	}
	batch, err := s.StackDependenciesCreateInBatch(admin, api.StackDependenciesCreateInBatchRequestObject{
		Body: &api.StackDependencyBatchInput{Dependencies: []api.StackDependencyInput{
			{StackId: "b", DependsOnStackId: "c", TriggerAlways: new(true)},
		}},
	})
	if err != nil || !batch.(api.StackDependenciesCreateInBatch201JSONResponse).Body[0].TriggerAlways {
		t.Fatalf("batch = %+v, %v", batch, err)
	}

	_, err = create(admin, "c", "a")
	if p := answered(t, err); p.Status != 422 || !strings.Contains(p.Detail, "c → a → b → c") ||
		len(p.Errors) != 1 || p.Errors[0].Pointer != "/dependsOnStackId" {
		t.Errorf("closing the cycle = %+v", p)
	}
	_, err = create(admin, "d", "d")
	if !strings.Contains(detail(t, err), "d → d") {
		t.Errorf("a self-dependency = %v", err)
	}
	_, err = s.StackDependenciesCreateInBatch(admin, api.StackDependenciesCreateInBatchRequestObject{
		Body: &api.StackDependencyBatchInput{Dependencies: []api.StackDependencyInput{
			{StackId: "c", DependsOnStackId: "d"}, {StackId: "d", DependsOnStackId: "a"},
		}},
	})
	if p := answered(t, err); len(p.Errors) != 1 || p.Errors[0].Pointer != "/dependencies/1/dependsOnStackId" {
		t.Errorf("a batch closing a cycle = %+v", p)
	}
	if got, _ := f.graph.Views(ctx, f.admin, []kernel.ULID{stacks["c"].ID}); len(got[stacks["c"].ID].DependsOn) != 0 {
		t.Errorf("the refused batch stored %v", edgesOf(got[stacks["c"].ID].DependsOn))
	}
	for name, c := range map[string]struct {
		ctx      context.Context
		stack    string
		on       string
		status   int
		contains string
	}{
		"a duplicate":            {admin, "a", "b", 409, "already depends on"},
		"a missing upstream":     {admin, "a", "gone", 404, `"gone"`},
		"a missing dependant":    {admin, "gone", "a", 404, `"gone"`},
		"a reader's dependency":  {reader, "a", "c", 403, "SPACE_ADMIN"},
		"a writer's dependency":  {kernel.WithPrincipal(ctx, f.writer), "a", "c", 403, "SPACE_ADMIN"},
		"a hidden upstream":      {admin, "a", "secret", 404, `"secret"`},
		"an unreadable stacks'":  {kernel.WithPrincipal(ctx, f.writer), "secret", "a", 404, `"secret"`},
		"no principal's request": {ctx, "a", "c", 401, "credential"},
	} {
		if name == "a hidden upstream" {
			f.hiddenStack(t, "secret")
		}
		_, err := create(c.ctx, c.stack, c.on)
		if p := answered(t, err); p.Status != c.status || !strings.Contains(p.Detail, c.contains) {
			t.Errorf("%s = %d %q, want %d naming %q", name, p.Status, p.Detail, c.status, c.contains)
		}
	}

	read, err := s.StackDependency(reader, api.StackDependencyRequestObject{
		StackId: "a", Params: api.StackDependencyParams{DependsOnStackId: new("b")},
	})
	if err != nil || read.(api.StackDependency200JSONResponse).Body.Id != ab.Id {
		t.Errorf("the dependency of a on b = %+v, %v", read, err)
	}
	read, err = s.StackDependency(reader, api.StackDependencyRequestObject{
		StackId: "b", Params: api.StackDependencyParams{Id: &ab.Id},
	})
	if err != nil || read.(api.StackDependency200JSONResponse).Body.Stack.Id != "a" {
		t.Errorf("the dependency by ID from its upstream = %+v, %v", read, err)
	}
	for name, params := range map[string]api.StackDependencyParams{
		"another stack's":     {Id: &ab.Id, DependsOnStackId: new("c")},
		"a missing upstream":  {DependsOnStackId: new("gone")},
		"no dependency on":    {DependsOnStackId: new("d")},
		"an ID it lacks":      {Id: new(kernel.NewULID().String())},
		"an ID that is wrong": {Id: new("nope")},
	} {
		_, err := s.StackDependency(reader, api.StackDependencyRequestObject{StackId: "a", Params: params})
		if p := answered(t, err); p.Status != 404 {
			t.Errorf("%s = %+v", name, p)
		}
	}
	_, err = s.StackDependency(reader, api.StackDependencyRequestObject{StackId: "a"})
	if p := answered(t, err); p.Status != 422 {
		t.Errorf("a dependency named by neither = %+v", p)
	}
	_, err = s.StackDependency(reader, api.StackDependencyRequestObject{
		StackId: "secret", Params: api.StackDependencyParams{DependsOnStackId: new("a")},
	})
	if p := answered(t, err); p.Status != 404 {
		t.Errorf("a hidden stack's dependency = %+v", p)
	}

	updated, err := s.StackDependencyUpdate(admin, api.StackDependencyUpdateRequestObject{
		StackDependencyId: ab.Id, Body: &api.StackDependencyUpdateInputBody{TriggerAlways: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if u := updated.(api.StackDependencyUpdate200JSONResponse); !u.Body.TriggerAlways ||
		*u.Headers.ETag != `"2"` {
		t.Errorf("updated %+v", u)
	}
	stale := `"1"`
	_, err = s.StackDependencyUpdate(admin, api.StackDependencyUpdateRequestObject{
		StackDependencyId: ab.Id, Params: api.StackDependencyUpdateParams{IfMatch: &stale},
		Body: &api.StackDependencyUpdateInputBody{},
	})
	if !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a stale update = %v", err)
	}
	patched, err := s.StackDependencyPatch(admin, api.StackDependencyPatchRequestObject{
		StackDependencyId: ab.Id, Body: &api.StackDependencyPatchApplicationMergePatchPlusJSONRequestBody{"triggerAlways": false},
	})
	if err != nil {
		t.Fatal(err)
	}
	if p := patched.(api.StackDependencyPatch200JSONResponse); p.Body.TriggerAlways || *p.Headers.ETag != `"3"` {
		t.Errorf("patched %+v", p)
	}
	_, err = s.StackDependencyPatch(reader, api.StackDependencyPatchRequestObject{
		StackDependencyId: ab.Id, Body: &api.StackDependencyPatchApplicationMergePatchPlusJSONRequestBody{"triggerAlways": true},
	})
	if p := answered(t, err); p.Status != 403 {
		t.Errorf("a reader's patch = %+v", p)
	}
	_, err = s.StackDependencyUpdate(admin, api.StackDependencyUpdateRequestObject{
		StackDependencyId: "nope", Body: &api.StackDependencyUpdateInputBody{},
	})
	if p := answered(t, err); p.Status != 404 || !strings.Contains(p.Detail, `"nope"`) {
		t.Errorf("updating a missing dependency = %+v", p)
	}

	view, err := s.Stack(reader, api.StackRequestObject{StackId: "b"})
	if err != nil {
		t.Fatal(err)
	}
	b := view.(api.Stack200JSONResponse).Body
	if !slices.Equal(viewEdges(b.DependsOn), []string{"b>c"}) ||
		!slices.Equal(viewEdges(b.IsDependedOnBy), []string{"a>b"}) ||
		!slices.Equal(viewEdges(b.DependenciesFullGraph), []string{"b>c", "a>b"}) {
		t.Errorf("b's view: %v, %v, %v", viewEdges(b.DependsOn), viewEdges(b.IsDependedOnBy),
			viewEdges(b.DependenciesFullGraph))
	}
	view, _ = s.Stack(reader, api.StackRequestObject{StackId: "a"})
	if a := view.(api.Stack200JSONResponse).Body; !slices.Equal(viewEdges(a.DependenciesFullGraph), []string{"a>b", "b>c"}) {
		t.Errorf("a's full graph = %v", viewEdges(a.DependenciesFullGraph))
	}
	view, _ = s.Stack(reader, api.StackRequestObject{StackId: "d"})
	if d := view.(api.Stack200JSONResponse).Body; d.DependsOn == nil || len(d.DependenciesFullGraph) != 0 {
		t.Errorf("d's view %+v", d.DependsOn)
	}

	for _, destroy := range []bool{false, true} {
		_, err = s.StackDelete(admin, api.StackDeleteRequestObject{
			StackId: "b", Params: api.StackDeleteParams{DestroyResources: &destroy},
		})
		if p := answered(t, err); p.Status != 409 || !strings.Contains(p.Detail, ": a;") {
			t.Errorf("deleting b with destroyResources %t = %+v", destroy, p)
		}
		err = f.svc.DeleteStack(ctx, f.acct, stacks["b"].ID, destroy, "schedule/b")
		if inv, ok := errors.AsType[*kernel.Invalid](err); !ok || !strings.Contains(inv.Detail, ": a;") {
			t.Errorf("a decided delete of b with destroy %t = %v", destroy, err)
		}
	}
	if _, err = s.StackDelete(admin, api.StackDeleteRequestObject{StackId: "a"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.graph.Views(ctx, f.admin, []kernel.ULID{stacks["b"].ID}); len(got[stacks["b"].ID].DependedOnBy) != 0 {
		t.Errorf("a's edges outlived it: %v", edgesOf(got[stacks["b"].ID].DependedOnBy))
	}
	_, err = s.StackDependencyDelete(admin, api.StackDependencyDeleteRequestObject{StackDependencyId: ab.Id})
	if p := answered(t, err); p.Status != 404 {
		t.Errorf("deleting a deleted stack's dependency = %+v", p)
	}
	bc, err := f.store().Find(ctx, f.acct, stacks["b"].ID, stacks["c"].ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.StackDependencyDelete(admin, api.StackDependencyDeleteRequestObject{
		StackDependencyId: bc.ID.String(), Params: api.StackDependencyDeleteParams{IfMatch: new(`"9"`)},
	})
	if !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a stale delete = %v", err)
	}
	deleted, err := s.StackDependencyDelete(admin, api.StackDependencyDeleteRequestObject{StackDependencyId: bc.ID.String()})
	if err != nil || deleted.(api.StackDependencyDelete200JSONResponse).Body.Stack.Id != "b" {
		t.Errorf("deleted %+v, %v", deleted, err)
	}
	if _, err := s.StackDelete(admin, api.StackDeleteRequestObject{StackId: "c"}); err != nil {
		t.Errorf("deleting c with no dependants = %v", err)
	}
	var audits int
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM audit_trail_entries
		WHERE account_id = $1 AND affected_type = 'STACK_DEPENDENCY' AND related_type = 'STACK'
		  AND affected_metadata->>'stackName' <> '' AND affected_metadata->>'dependsOnStackName' <> ''`,
		f.acct).Scan(&audits); err != nil || audits != 5 {
		t.Errorf("%d audit entries naming both stacks, %v; want 2 creates, 2 updates and 1 delete", audits, err)
	}
}

// store is a fresh dependency store on the fixture's database.
func (f fixture) store() *postgres.Dependencies { return postgres.NewDependencies(f.db) }

// TestAccDependencyStoreKeys writes edges the table's keys refuse: one
// whose upstream was deleted after the service read it answers
// stacksapi.ErrNotFound, and a second edge between the same stacks an
// *Exists, so the service names each to the caller.
func TestAccDependencyStoreKeys(t *testing.T) {
	f, st := graphFixture(t, "app", "net")
	ctx := t.Context()
	store := f.store()
	edge := func(upstream stacksapi.Stack) dependency.Dependency {
		d := dependency.Dependency{Account: f.acct, Version: 1}
		d.ID, d.Stack, d.DependsOn = kernel.NewULID(), st["app"].Stack, upstream
		return d
	}
	gone := stacksapi.Stack{ID: kernel.NewULID(), Account: f.acct, Slug: "gone"}
	if err := store.Create(ctx, edge(gone)); !errors.Is(err, stacksapi.ErrNotFound) {
		t.Errorf("an edge to a deleted stack = %v", err)
	}
	if err := store.Create(ctx, edge(st["net"].Stack)); err != nil {
		t.Fatal(err)
	}
	if err := store.Create(ctx, edge(st["net"].Stack)); !errors.As(err, new(*dependency.Exists)) {
		t.Errorf("a second edge between the same stacks = %v", err)
	}
}
