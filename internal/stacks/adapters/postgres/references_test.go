package postgres_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stackshttp "github.com/weaveplatform/infraweave/internal/stacks/adapters/http"
	"github.com/weaveplatform/infraweave/internal/stacks/adapters/postgres"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/dependency"
)

// TestAccDependencyReferences adds, changes and deletes references
// through the domain's partial: a reference without a type reads back
// ENVIRONMENT_VARIABLE, FILE_MOUNT is stored, an input name maps one
// output, an expression is type-checked on save, a batch is all or
// nothing, and every change moves on its dependency's version.
func TestAccDependencyReferences(t *testing.T) {
	f, _ := graphFixture(t, "app", "net")
	ctx := t.Context()
	s := stackshttp.New(f.svc, f.graph, f.authz, f.spaces, f.catalog)
	admin := kernel.WithPrincipal(ctx, f.admin)
	reader := kernel.WithPrincipal(ctx, f.reader)
	r, err := s.StackDependencyCreate(admin, api.StackDependencyCreateRequestObject{
		Body: &api.StackDependencyInput{StackId: "app", DependsOnStackId: "net"},
	})
	if err != nil {
		t.Fatal(err)
	}
	dep := r.(api.StackDependencyCreate201JSONResponse).Body.Id
	added, err := s.StackDependenciesAddReference(admin, api.StackDependenciesAddReferenceRequestObject{
		StackDependencyId: dep,
		Body:              &api.StackDependencyReferenceInput{OutputName: "vpc_id", InputName: "TF_VAR_vpc_id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	vpc := added.(api.StackDependenciesAddReference201JSONResponse).Body
	if vpc.Type != api.ConfigType("ENVIRONMENT_VARIABLE") || vpc.TriggerAlways || vpc.Expression != nil {
		t.Errorf("added %+v", vpc)
	}
	mount := api.ConfigType("FILE_MOUNT")
	batch, err := s.StackDependenciesAddReferences(admin, api.StackDependenciesAddReferencesRequestObject{
		StackDependencyId: dep,
		Body: &api.StackDependenciesAddReferencesRequest{References: []api.StackDependencyReferenceInput{
			{
				OutputName: "subnets", InputName: "SUBNETS", Type: &mount, TriggerAlways: new(true),
				Expression: new(`value.join(",")`),
			},
			{OutputName: "region", InputName: "REGION", Expression: new(`string(outputs.region) + "-" + string(value)`)},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	refs := batch.(api.StackDependenciesAddReferences201JSONResponse).Body
	if len(refs) != 2 || refs[0].Type != mount || !refs[0].TriggerAlways || *refs[0].Expression != `value.join(",")` {
		t.Errorf("added in a batch %+v", refs)
	}
	one := func(out, in string) []api.StackDependencyReferenceInput {
		return []api.StackDependencyReferenceInput{{OutputName: out, InputName: in}}
	}
	for name, c := range map[string]struct {
		ctx    context.Context
		in     []api.StackDependencyReferenceInput
		status int
		ptr    string
	}{
		"a taken input name": {admin, one("x", "REGION"), 409, ""},
		"one input mapped twice": {admin, []api.StackDependencyReferenceInput{
			{OutputName: "x", InputName: "X"}, {OutputName: "y", InputName: "X"},
		}, 422, "/references/1/inputName"},
		"an expression in error": {admin, []api.StackDependencyReferenceInput{
			{OutputName: "x", InputName: "Y", Expression: new("value +")},
		}, 422, "/references/0/expression"},
		"an unknown variable": {admin, []api.StackDependencyReferenceInput{
			{OutputName: "x", InputName: "Y", Expression: new("env.X")},
		}, 422, "/references/0/expression"},
		"empty names": {admin, []api.StackDependencyReferenceInput{{}}, 422, "/references/0/outputName"},
		"an unknown type": {admin, []api.StackDependencyReferenceInput{
			{OutputName: "x", InputName: "Z", Type: new(api.ConfigType("SECRET"))},
		}, 422, "/references/0/type"},
		"a reader's reference":     {reader, one("x", "Z"), 403, ""},
		"an unauthenticated batch": {ctx, one("x", "Z"), 401, ""},
	} {
		_, err := s.StackDependenciesAddReferences(c.ctx, api.StackDependenciesAddReferencesRequestObject{
			StackDependencyId: dep, Body: &api.StackDependenciesAddReferencesRequest{References: c.in},
		})
		p := answered(t, err)
		if p.Status != c.status || c.ptr != "" && (len(p.Errors) == 0 || p.Errors[0].Pointer != c.ptr) {
			t.Errorf("%s = %+v, want %d at %q", name, p, c.status, c.ptr)
		}
	}
	_, err = s.StackDependenciesAddReference(admin, api.StackDependenciesAddReferenceRequestObject{
		StackDependencyId: kernel.NewULID().String(),
		Body:              &api.StackDependencyReferenceInput{OutputName: "x", InputName: "Z"},
	})
	if p := answered(t, err); p.Status != 404 {
		t.Errorf("a reference of a missing dependency = %+v", p)
	}

	updatedOne, err := s.StackDependenciesUpdateReference(admin, api.StackDependenciesUpdateReferenceRequestObject{
		ReferenceId: vpc.Id,
		Body: &api.StackDependencyReferenceUpdateInputBody{
			OutputName: "vpc", InputName: "TF_VAR_vpc", Expression: new("value"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if u := updatedOne.(api.StackDependenciesUpdateReference200JSONResponse).Body; u.Id != vpc.Id ||
		u.OutputName != "vpc" || *u.Expression != "value" {
		t.Errorf("updated %+v", u)
	}
	many, err := s.StackDependenciesUpdateReferences(admin, api.StackDependenciesUpdateReferencesRequestObject{
		Body: &api.StackDependenciesUpdateReferencesRequest{References: []api.StackDependencyReferenceUpdateInput{
			{Id: refs[0].Id, OutputName: "subnets", InputName: "SUBNET_IDS"},
			{Id: refs[1].Id, OutputName: "region", InputName: "AWS_REGION", TriggerAlways: new(true)},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if u := many.(api.StackDependenciesUpdateReferences200JSONResponse).Body; u[0].Expression != nil ||
		u[0].Type != api.ConfigType("ENVIRONMENT_VARIABLE") || !u[1].TriggerAlways {
		t.Errorf("updated in a batch %+v", u)
	}
	update := func(id, out, in string) api.StackDependencyReferenceUpdateInput {
		return api.StackDependencyReferenceUpdateInput{Id: id, OutputName: out, InputName: in}
	}
	for name, c := range map[string]struct {
		ctx    context.Context
		in     []api.StackDependencyReferenceUpdateInput
		status int
	}{
		"a missing reference":  {admin, []api.StackDependencyReferenceUpdateInput{update(kernel.NewULID().String(), "x", "X")}, 404},
		"a malformed ID":       {admin, []api.StackDependencyReferenceUpdateInput{update("nope", "x", "X")}, 404},
		"one reference twice":  {admin, []api.StackDependencyReferenceUpdateInput{update(vpc.Id, "x", "X"), update(vpc.Id, "x", "Y")}, 422},
		"a taken input name":   {admin, []api.StackDependencyReferenceUpdateInput{update(vpc.Id, "x", "AWS_REGION")}, 409},
		"an invalid input":     {admin, []api.StackDependencyReferenceUpdateInput{update(vpc.Id, "", "X")}, 422},
		"a reader's update":    {reader, []api.StackDependencyReferenceUpdateInput{update(vpc.Id, "x", "X")}, 403},
		"an unauthenticated's": {ctx, []api.StackDependencyReferenceUpdateInput{update(vpc.Id, "x", "X")}, 401},
	} {
		_, err := s.StackDependenciesUpdateReferences(c.ctx, api.StackDependenciesUpdateReferencesRequestObject{
			Body: &api.StackDependenciesUpdateReferencesRequest{References: c.in},
		})
		if p := answered(t, err); p.Status != c.status {
			t.Errorf("%s = %+v, want %d", name, p, c.status)
		}
	}
	_, err = s.StackDependenciesUpdateReference(admin, api.StackDependenciesUpdateReferenceRequestObject{
		ReferenceId: "nope", Body: &api.StackDependencyReferenceUpdateInputBody{OutputName: "x", InputName: "X"},
	})
	if p := answered(t, err); p.Status != 404 || !strings.Contains(p.Detail, `"nope"`) {
		t.Errorf("updating a malformed reference = %+v", p)
	}

	got, err := s.StackDependency(reader, api.StackDependencyRequestObject{
		StackId: "app", Params: api.StackDependencyParams{Id: &dep},
	})
	if err != nil {
		t.Fatal(err)
	}
	if d := got.(api.StackDependency200JSONResponse).Body; d.ReferenceCount != 3 ||
		d.References[0].InputName != "AWS_REGION" {
		t.Errorf("read back %+v", d)
	}
	_, err = s.StackDependenciesDeleteReferences(reader, api.StackDependenciesDeleteReferencesRequestObject{
		Params: api.StackDependenciesDeleteReferencesParams{Ids: []string{vpc.Id}},
	})
	if p := answered(t, err); p.Status != 403 {
		t.Errorf("a reader's delete = %+v", p)
	}
	_, err = s.StackDependenciesDeleteReferences(ctx, api.StackDependenciesDeleteReferencesRequestObject{})
	if p := answered(t, err); p.Status != 401 {
		t.Errorf("an unauthenticated delete = %+v", p)
	}
	_, err = s.StackDependenciesDeleteReferences(admin, api.StackDependenciesDeleteReferencesRequestObject{
		Params: api.StackDependenciesDeleteReferencesParams{Ids: []string{vpc.Id, kernel.NewULID().String()}},
	})
	if p := answered(t, err); p.Status != 404 {
		t.Errorf("deleting with a missing reference = %+v", p)
	}
	deleted, err := s.StackDependenciesDeleteReferences(admin, api.StackDependenciesDeleteReferencesRequestObject{
		Params: api.StackDependenciesDeleteReferencesParams{Ids: []string{refs[0].Id, refs[1].Id, refs[0].Id}},
	})
	if err != nil || len(deleted.(api.StackDependenciesDeleteReferences200JSONResponse).Body) != 2 {
		t.Errorf("deleted %+v, %v", deleted, err)
	}
	gone, err := s.StackDependenciesDeleteReference(admin, api.StackDependenciesDeleteReferenceRequestObject{ReferenceId: vpc.Id})
	if err != nil || gone.(api.StackDependenciesDeleteReference200JSONResponse).Body.InputName != "TF_VAR_vpc" {
		t.Errorf("deleted %+v, %v", gone, err)
	}
	_, err = s.StackDependenciesDeleteReference(admin, api.StackDependenciesDeleteReferenceRequestObject{ReferenceId: vpc.Id})
	if p := answered(t, err); p.Status != 404 {
		t.Errorf("deleting a deleted reference = %+v", p)
	}
	d, err := f.graph.Get(ctx, f.admin, dep)
	// One create, two additions, two updates and two deletes.
	if err != nil || d.Version != 7 || len(d.References) != 0 {
		t.Errorf("the dependency after its references = version %d, %+v, %v", d.Version, d.References, err)
	}
}

// TestAccDependencyNoChecker refuses an expression saved before a checker
// is bound, and saves a reference whose expression is empty.
func TestAccDependencyNoChecker(t *testing.T) {
	f, _ := graphFixture(t, "app", "net")
	ctx := t.Context()
	at := func(int) string { return "" }
	graph := dependency.New(dependency.Deps{Store: f.store(), DB: f.db, Stacks: f.svc, Authz: f.authz})
	ds, err := graph.Create(ctx, f.admin, []dependency.Input{{Stack: "app", DependsOn: "net"}}, at)
	if err != nil {
		t.Fatal(err)
	}
	id := ds[0].ID.String()
	if _, err := graph.AddReferences(ctx, f.admin, id, []dependency.ReferenceInput{
		{OutputName: "a", InputName: "A", Expression: new("value")},
	}, at); err == nil {
		t.Error("an expression saved with no checker")
	}
	if refs, err := graph.AddReferences(ctx, f.admin, id, []dependency.ReferenceInput{
		{OutputName: "a", InputName: "A", Expression: new("")},
	}, at); err != nil || refs[0].Expression != nil {
		t.Errorf("an empty expression = %+v, %v", refs, err)
	}
}

// TestAccDependencyRace creates, at once and many times over, two
// dependencies that together close a cycle: the account's lock lets one
// of each pair succeed and refuses the other.
func TestAccDependencyRace(t *testing.T) {
	f, _ := graphFixture(t, "x", "y")
	ctx := t.Context()
	at := func(int) string { return "" }
	for range 10 {
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, in := range []dependency.Input{{Stack: "x", DependsOn: "y"}, {Stack: "y", DependsOn: "x"}} {
			wg.Go(func() { _, errs[i] = f.graph.Create(ctx, f.admin, []dependency.Input{in}, at) })
		}
		wg.Wait()
		ok := 0
		for _, err := range errs {
			if err == nil {
				ok++
			} else if _, invalid := errors.AsType[*kernel.Invalid](err); !invalid {
				t.Fatalf("a racing create = %v", err)
			}
		}
		if ok != 1 {
			t.Fatalf("%d of two racing creates closing a cycle succeeded: %v", ok, errs)
		}
		if _, err := f.db.Exec(ctx, `DELETE FROM stack_dependencies WHERE account_id = $1`, f.acct); err != nil {
			t.Fatal(err)
		}
	}
}

// TestAccDependencyReads reads a diamond's graph as other domains do:
// direct upstreams and dependants, the transitive closure either way with
// each edge once, the dependants a delete refuses, and the spaces the
// access domain decides a dependency and a reference in; the account's
// purge takes the graph with its stacks.
func TestAccDependencyReads(t *testing.T) {
	f, st := graphFixture(t, "top", "left", "right", "foot", "alone")
	ctx := t.Context()
	at := func(int) string { return "" }
	ds, err := f.graph.Create(ctx, f.admin, []dependency.Input{
		{Stack: "left", DependsOn: "top"},
		{Stack: "right", DependsOn: "top"},
		{Stack: "foot", DependsOn: "left"},
		{Stack: "foot", DependsOn: "right"},
	}, at)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := f.graph.AddReferences(ctx, f.admin, ds[2].ID.String(),
		[]dependency.ReferenceInput{{OutputName: "o", InputName: "I"}}, at)
	if err != nil {
		t.Fatal(err)
	}
	var port stacksapi.StackDependencies = f.store()
	down, err := port.Downstream(ctx, f.acct, []kernel.ULID{st["top"].ID, st["left"].ID})
	if err != nil || !slices.Equal(edgesOf(down), []string{"foot>left", "foot>right", "left>top", "right>top"}) {
		t.Errorf("Downstream = %v, %v", edgesOf(down), err)
	}
	if len(down) == 0 || len(down[0].References) != 1 || down[0].References[0].InputName != "I" {
		t.Errorf("Downstream's references = %+v", down)
	}
	up, err := port.Upstream(ctx, f.acct, []kernel.ULID{st["foot"].ID})
	if err != nil || len(up) != 4 {
		t.Errorf("Upstream = %v, %v", edgesOf(up), err)
	}
	on, err := port.DependsOn(ctx, f.acct, []kernel.ULID{st["foot"].ID, st["alone"].ID})
	if err != nil || !slices.Equal(edgesOf(on[st["foot"].ID]), []string{"foot>left", "foot>right"}) || len(on) != 1 {
		t.Errorf("DependsOn = %v, %v", on, err)
	}
	by, err := port.DependedOnBy(ctx, f.acct, []kernel.ULID{st["top"].ID})
	if err != nil || !slices.Equal(edgesOf(by[st["top"].ID]), []string{"left>top", "right>top"}) {
		t.Errorf("DependedOnBy = %v, %v", by, err)
	}
	if got, err := f.store().Dependants(ctx, f.acct, st["top"].ID); err != nil || len(got) != 2 {
		t.Errorf("Dependants = %v, %v", got, err)
	}
	err = tx.Do(ctx, f.db, tx.Options{}, func(ctx context.Context) error {
		got, err := port.Downstream(ctx, f.acct, []kernel.ULID{st["alone"].ID})
		if len(got) != 0 {
			t.Errorf("a stack without dependants reaches %v", edgesOf(got))
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}

	if space, err := f.graph.SpaceOf(ctx, f.acct, ds[0].ID.String()); err != nil || space != f.team {
		t.Errorf("SpaceOf = %v, %v", space, err)
	}
	if space, err := f.graph.ReferenceSpaceOf(ctx, f.acct, refs[0].ID.String()); err != nil || space != f.team {
		t.Errorf("ReferenceSpaceOf = %v, %v", space, err)
	}
	for _, id := range []string{"nope", kernel.NewULID().String()} {
		if _, err := f.graph.SpaceOf(ctx, f.acct, id); !errors.Is(err, accessapi.ErrNoSubject) {
			t.Errorf("SpaceOf(%s) = %v", id, err)
		}
		if _, err := f.graph.ReferenceSpaceOf(ctx, f.acct, id); !errors.Is(err, accessapi.ErrNoSubject) {
			t.Errorf("ReferenceSpaceOf(%s) = %v", id, err)
		}
	}

	env := f.graph.Surface().Env
	if c, err := env(ctx, f.reader, ds[0].ID.String()); err != nil || c.Sample["value"] != "" {
		t.Errorf("the surface's context = %+v, %v", c, err)
	}
	stranger := f.reader
	stranger.ActorID = kernel.NewULID()
	for ref, p := range map[string]kernel.Principal{
		"nope": f.reader, kernel.NewULID().String(): f.reader, ds[0].ID.String(): stranger,
	} {
		if _, err := env(ctx, p, ref); !errors.Is(err, expr.ErrNoContext) {
			t.Errorf("the surface's context %s = %v", ref, err)
		}
	}

	for {
		done, err := postgres.New(f.db).Purge(ctx, f.acct, 2)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
	}
	var left int
	if err := f.db.QueryRow(ctx, `SELECT (SELECT count(*) FROM stack_dependencies WHERE account_id = $1)
		+ (SELECT count(*) FROM stack_dependency_references WHERE account_id = $1)`, f.acct).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d graph rows outlived the purge, %v", left, err)
	}
}
