package dependency_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/internal/core"
	"github.com/weaveplatform/infraweave/internal/stacks/internal/dependency"
)

// errBoom is the failure a fake answers with when a test makes it fail.
var errBoom = errors.New("boom")

// fakeDB begins transactions that commit and roll back nothing.
type fakeDB struct{}

type fakeTx struct{ pgx.Tx }

func (fakeDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return fakeTx{}, nil }
func (fakeTx) Commit(context.Context) error                           { return nil }
func (fakeTx) Rollback(context.Context) error                         { return nil }

// fakeStore keeps one account's graph in memory. A method named in fail
// answers its error instead, and createErr is what Create answers.
type fakeStore struct {
	deps      map[kernel.ULID]dependency.Dependency
	refs      map[kernel.ULID]dependency.Owned
	fail      map[string]error
	createErr error
	// vanish names references the second read of lockReferences loses,
	// as a concurrent delete would.
	vanish map[kernel.ULID]bool
	reads  int
	audits []kernel.AuditEntry
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		deps: map[kernel.ULID]dependency.Dependency{}, refs: map[kernel.ULID]dependency.Owned{},
		fail: map[string]error{}, vanish: map[kernel.ULID]bool{},
	}
}

func (f *fakeStore) Lock(context.Context, kernel.AccountID) error { return f.fail["Lock"] }

func (f *fakeStore) Edges(context.Context, kernel.AccountID) ([]dependency.Edge, error) {
	if err := f.fail["Edges"]; err != nil {
		return nil, err
	}
	var out []dependency.Edge
	for _, d := range f.deps {
		out = append(out, dependency.Edge{Stack: d.Stack.ID, DependsOn: d.DependsOn.ID})
	}
	return out, nil
}

func (f *fakeStore) Create(_ context.Context, d dependency.Dependency) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.deps[d.ID] = d
	return nil
}

func (f *fakeStore) Get(_ context.Context, _ kernel.AccountID, id kernel.ULID, _ bool) (dependency.Dependency, error) {
	if err := f.fail["Get"]; err != nil {
		return dependency.Dependency{}, err
	}
	d, ok := f.deps[id]
	if !ok {
		return dependency.Dependency{}, dependency.ErrNoDependency
	}
	return d, nil
}

func (f *fakeStore) Find(_ context.Context, _ kernel.AccountID, stack, dependsOn kernel.ULID) (dependency.Dependency, error) {
	if err := f.fail["Find"]; err != nil {
		return dependency.Dependency{}, err
	}
	for _, d := range f.deps {
		if d.Stack.ID == stack && d.DependsOn.ID == dependsOn {
			return d, nil
		}
	}
	return dependency.Dependency{}, dependency.ErrNoDependency
}

func (f *fakeStore) Write(_ context.Context, d dependency.Dependency) error {
	if err := f.fail["Write"]; err != nil {
		return err
	}
	f.deps[d.ID] = d
	return nil
}

func (f *fakeStore) Delete(_ context.Context, _ kernel.AccountID, id kernel.ULID) error {
	if err := f.fail["Delete"]; err != nil {
		return err
	}
	delete(f.deps, id)
	return nil
}

func (f *fakeStore) AddReferences(_ context.Context, _ kernel.AccountID, dep kernel.ULID, refs []stacksapi.Reference) error {
	if err := f.fail["AddReferences"]; err != nil {
		return err
	}
	for _, r := range refs {
		f.refs[r.ID] = dependency.Owned{Reference: r, Dependency: dep}
	}
	return nil
}

func (f *fakeStore) References(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) ([]dependency.Owned, error) {
	if err := f.fail["References"]; err != nil {
		return nil, err
	}
	f.reads++
	if err := f.fail["References again"]; err != nil && f.reads > 1 {
		return nil, err
	}
	var out []dependency.Owned
	for _, id := range ids {
		if r, ok := f.refs[id]; ok && (f.reads <= 1 || !f.vanish[id]) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeStore) WriteReference(_ context.Context, _ kernel.AccountID, r dependency.Owned) error {
	f.refs[r.ID] = r
	return nil
}

func (f *fakeStore) DeleteReferences(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) error {
	if err := f.fail["DeleteReferences"]; err != nil {
		return err
	}
	for _, id := range ids {
		delete(f.refs, id)
	}
	return nil
}

func (f *fakeStore) Audit(_ context.Context, e kernel.AuditEntry) error {
	if err := f.fail["Audit"]; err != nil {
		return err
	}
	f.audits = append(f.audits, e)
	return nil
}

func (f *fakeStore) Dependants(context.Context, kernel.AccountID, kernel.ULID) ([]stacksapi.Stack, error) {
	return nil, nil
}

// edgesBy lists the dependencies whose end, picked by end, is one of ids.
func (f *fakeStore) edgesBy(ids []kernel.ULID, end func(dependency.Dependency) kernel.ULID) map[kernel.ULID][]stacksapi.Dependency {
	out := map[kernel.ULID][]stacksapi.Dependency{}
	for _, id := range ids {
		for _, d := range f.deps {
			if end(d) == id {
				out[id] = append(out[id], d.Dependency)
			}
		}
	}
	return out
}

func (f *fakeStore) DependsOn(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID][]stacksapi.Dependency, error) {
	if err := f.fail["DependsOn"]; err != nil {
		return nil, err
	}
	return f.edgesBy(ids, func(d dependency.Dependency) kernel.ULID { return d.Stack.ID }), nil
}

func (f *fakeStore) DependedOnBy(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID][]stacksapi.Dependency, error) {
	if err := f.fail["DependedOnBy"]; err != nil {
		return nil, err
	}
	return f.edgesBy(ids, func(d dependency.Dependency) kernel.ULID { return d.DependsOn.ID }), nil
}

func (f *fakeStore) Upstream(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) ([]stacksapi.Dependency, error) {
	if err := f.fail["Upstream"]; err != nil {
		return nil, err
	}
	return f.edgesBy(ids, func(d dependency.Dependency) kernel.ULID { return d.Stack.ID })[ids[0]], nil
}

func (f *fakeStore) Downstream(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) ([]stacksapi.Dependency, error) {
	if err := f.fail["Downstream"]; err != nil {
		return nil, err
	}
	return f.edgesBy(ids, func(d dependency.Dependency) kernel.ULID { return d.DependsOn.ID })[ids[0]], nil
}

// fakeStacks holds stacks by slug; a non-nil err fails every read.
type fakeStacks struct {
	bySlug map[string]core.Stack
	err    error
	idsErr error
}

func (f *fakeStacks) Stack(_ context.Context, _ kernel.AccountID, slug string) (core.Stack, error) {
	if f.err != nil {
		return core.Stack{}, f.err
	}
	st, ok := f.bySlug[slug]
	if !ok {
		return core.Stack{}, stacksapi.ErrNotFound
	}
	return st, nil
}

func (f *fakeStacks) ByIDs(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID]stacksapi.Stack, error) {
	if f.idsErr != nil {
		return nil, f.idsErr
	}
	out := map[kernel.ULID]stacksapi.Stack{}
	for _, st := range f.bySlug {
		out[st.ID] = st.Stack
	}
	return out, nil
}

// fakeAuthz allows the actions of allow in their spaces, and those they
// cover; a non-nil err fails every decision.
type fakeAuthz struct {
	accessapi.Authorizer
	allow map[accessapi.Action]map[kernel.ULID]bool
	err   error
}

func (f *fakeAuthz) Authorize(_ context.Context, _ kernel.Principal, a accessapi.Action, space kernel.ULID) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	for held, spaces := range f.allow {
		if spaces[space] && slices.Contains(accessapi.WithCovered([]accessapi.Action{held}), a) {
			return true, nil
		}
	}
	return false, nil
}

// fakeChecker answers every expression with err.
type fakeChecker struct{ err error }

func (f fakeChecker) Check(expr.Request) (expr.Check, error) { return expr.Check{}, f.err }

// graph is a service over fakes with the stacks app, net and base, in the
// space mine, which the caller may read and administer, and vault, in a
// space the caller may not read.
type graph struct {
	svc    *dependency.Service
	store  *fakeStore
	stacks *fakeStacks
	authz  *fakeAuthz
	p      kernel.Principal
	mine   kernel.ULID
}

func newGraph(t *testing.T) *graph {
	t.Helper()
	acct := kernel.AccountID{ULID: kernel.NewULID()}
	mine, hidden := kernel.NewULID(), kernel.NewULID()
	stack := func(slug string, space kernel.ULID) core.Stack {
		var st core.Stack
		st.ID, st.Account, st.Slug, st.Name, st.Space = kernel.NewULID(), acct, slug, slug, space
		return st
	}
	g := &graph{
		store: newFakeStore(),
		stacks: &fakeStacks{bySlug: map[string]core.Stack{
			"app": stack("app", mine), "net": stack("net", mine), "vault": stack("vault", hidden),
			"base": stack("base", mine),
		}},
		authz: &fakeAuthz{allow: map[accessapi.Action]map[kernel.ULID]bool{
			accessapi.ActionSpaceRead:  {mine: true},
			accessapi.ActionSpaceAdmin: {mine: true},
		}},
		p:    kernel.Principal{Kind: kernel.PrincipalAPIKey, ActorID: kernel.NewULID(), AccountID: acct, Login: "ops"},
		mine: mine,
	}
	g.svc = dependency.New(dependency.Deps{Store: g.store, DB: fakeDB{}, Stacks: g.stacks, Authz: g.authz})
	g.svc.BindExpressions(fakeChecker{})
	return g
}

func at(int) string { return "" }

// edge creates the dependency of stack on upstream directly in the store,
// as a past create would have.
func (g *graph) edge(t *testing.T, stack, upstream string) dependency.Dependency {
	t.Helper()
	d := dependency.Dependency{
		Dependency: stacksapi.Dependency{
			ID: kernel.NewULID(), Stack: g.stacks.bySlug[stack].Stack,
			DependsOn: g.stacks.bySlug[upstream].Stack, References: []stacksapi.Reference{},
		},
		Account: g.p.AccountID, Version: 1,
	}
	g.store.deps[d.ID] = d
	return d
}

// TestUnitCreateRefusals creates dependencies the graph refuses, each
// answered as the API needs it: an unknown or unreadable stack as one the
// account lacks, a stack being deleted, a stack deleted between its read
// and the insert, and a cycle whose stacks cannot be named.
func TestUnitCreateRefusals(t *testing.T) {
	t.Parallel()
	g := newGraph(t)
	ctx := t.Context()
	if _, err := g.svc.Create(ctx, g.p, []dependency.Input{{Stack: "app", DependsOn: "vault"}}, at); !errorAs[*dependency.NoStack](err) ||
		!strings.Contains(err.Error(), `"vault"`) {
		t.Errorf("a hidden upstream = %v, want a missing stack", err)
	}
	deleting := g.stacks.bySlug["net"]
	deleting.Deleting = true
	g.stacks.bySlug["net"] = deleting
	if _, err := g.svc.Create(ctx, g.p, []dependency.Input{{Stack: "app", DependsOn: "net"}}, at); !errorAs[*dependency.Deleting](err) ||
		!strings.Contains(err.Error(), "net is being deleted") {
		t.Errorf("an upstream being deleted = %v", err)
	}
	deleting.Deleting = false
	g.stacks.bySlug["net"] = deleting

	g.store.createErr = stacksapi.ErrNotFound
	if _, err := g.svc.Create(ctx, g.p, []dependency.Input{{Stack: "app", DependsOn: "net"}}, at); !errorAs[*dependency.NoStack](err) {
		t.Errorf("an upstream deleted before the insert = %v", err)
	}
	g.store.createErr = &dependency.Exists{}
	if _, err := g.svc.Create(ctx, g.p, []dependency.Input{{Stack: "app", DependsOn: "net"}}, at); !errorAs[*dependency.Exists](err) ||
		err.Error() != "stacks: Stack app already depends on net." {
		t.Errorf("a duplicate = %v", err)
	}
	g.store.createErr = nil

	g.edge(t, "net", "app")
	g.stacks.idsErr = errBoom
	if _, err := g.svc.Create(ctx, g.p, []dependency.Input{{Stack: "app", DependsOn: "net"}}, at); !errors.Is(err, errBoom) {
		t.Errorf("a cycle whose stacks cannot be read = %v", err)
	}
}

// TestUnitDependantSpaceAdmin changes dependencies as a caller who
// administers the space mine, writes to the space team and only reads the
// space shared: an upstream it only reads takes a dependency, while a
// dependant it writes to or only reads refuses one, its change and its
// references, naming SPACE_ADMIN.
func TestUnitDependantSpaceAdmin(t *testing.T) {
	t.Parallel()
	g := newGraph(t)
	ctx := t.Context()
	team, shared := kernel.NewULID(), kernel.NewULID()
	for slug, space := range map[string]kernel.ULID{"web": team, "dns": shared} {
		var st core.Stack
		st.ID, st.Account, st.Slug, st.Name, st.Space = kernel.NewULID(), g.p.AccountID, slug, slug, space
		g.stacks.bySlug[slug] = st
	}
	g.authz.allow[accessapi.ActionSpaceRead][team] = true
	g.authz.allow[accessapi.ActionSpaceRead][shared] = true
	g.authz.allow[accessapi.ActionStackUpdate] = map[kernel.ULID]bool{g.mine: true, team: true}
	if _, err := g.svc.Create(ctx, g.p, []dependency.Input{{Stack: "app", DependsOn: "dns"}}, at); err != nil {
		t.Errorf("a dependency on a stack the caller only reads = %v", err)
	}
	denied := func(what string, err error) {
		t.Helper()
		if d, ok := errors.AsType[*core.Denied](err); !ok || d.Action != accessapi.ActionSpaceAdmin {
			t.Errorf("%s = %v, want SPACE_ADMIN denied", what, err)
		}
	}
	for _, dependant := range []string{"web", "dns"} {
		_, err := g.svc.Create(ctx, g.p, []dependency.Input{{Stack: dependant, DependsOn: "net"}}, at)
		denied("a create of "+dependant+"'s dependency", err)
		d := g.edge(t, dependant, "net")
		_, err = g.svc.Update(ctx, g.p, d.ID.String(), kernel.Expect{}, true)
		denied("an update of "+dependant+"'s dependency", err)
		_, err = g.svc.AddReferences(ctx, g.p, d.ID.String(), []dependency.ReferenceInput{{OutputName: "o", InputName: "I"}}, at)
		denied("a reference of "+dependant+"'s dependency", err)
	}
}

// TestUnitDependencyActions changes dependencies as callers holding one of
// the two dependency actions on the dependant's space: each decides its
// own operations and none of the other's, and neither makes a stack the
// caller cannot read an upstream.
func TestUnitDependencyActions(t *testing.T) {
	t.Parallel()
	g := newGraph(t)
	ctx := t.Context()
	ref := dependency.ReferenceInput{OutputName: "o", InputName: "I"}
	ops := func() (dependencies, references map[string]error) {
		g.store.deps, g.store.refs, g.store.reads = map[kernel.ULID]dependency.Dependency{}, map[kernel.ULID]dependency.Owned{}, 0
		d := g.edge(t, "net", "base")
		id := kernel.NewULID()
		g.store.refs[id] = dependency.Owned{Reference: stacksapi.Reference{ID: id, OutputName: "o", InputName: "A"}, Dependency: d.ID}
		dependencies, references = map[string]error{}, map[string]error{}
		_, references["add"] = g.svc.AddReferences(ctx, g.p, d.ID.String(), []dependency.ReferenceInput{ref}, at)
		_, references["update"] = g.svc.UpdateReferences(ctx, g.p, []dependency.ReferenceUpdate{{ID: id.String(), ReferenceInput: ref}}, at)
		_, references["delete"] = g.svc.DeleteReferences(ctx, g.p, []string{id.String()})
		_, dependencies["create"] = g.svc.Create(ctx, g.p, []dependency.Input{{Stack: "app", DependsOn: "net"}}, at)
		_, dependencies["read to change"] = g.svc.Get(ctx, g.p, d.ID.String())
		_, dependencies["update"] = g.svc.Update(ctx, g.p, d.ID.String(), kernel.Expect{}, true)
		_, dependencies["delete"] = g.svc.Delete(ctx, g.p, d.ID.String(), kernel.Expect{})
		return dependencies, references
	}
	check := func(what string, errs map[string]error, allowed bool) {
		t.Helper()
		for op, err := range errs {
			if d, ok := errors.AsType[*core.Denied](err); allowed && err != nil || !allowed && (!ok || d.Action != accessapi.ActionSpaceAdmin) {
				t.Errorf("%s: %s = %v, want allowed %t", what, op, err, allowed)
			}
		}
	}
	for _, tc := range []struct {
		hold                     accessapi.Action
		dependencies, references bool
	}{
		{accessapi.ActionStackDependenciesManage, true, false},
		{accessapi.ActionStackDependenciesReferencesManage, false, true},
		{accessapi.ActionSpaceAdmin, true, true},
	} {
		g.authz.allow = map[accessapi.Action]map[kernel.ULID]bool{
			accessapi.ActionSpaceRead: {g.mine: true}, tc.hold: {g.mine: true},
		}
		dependencies, references := ops()
		check(string(tc.hold)+" on dependencies", dependencies, tc.dependencies)
		check(string(tc.hold)+" on references", references, tc.references)
		if !tc.dependencies {
			continue
		}
		if _, err := g.svc.Create(ctx, g.p, []dependency.Input{{Stack: "app", DependsOn: "vault"}}, at); !errorAs[*dependency.NoStack](err) {
			t.Errorf("%s: a hidden upstream = %v", tc.hold, err)
		}
	}
}

// TestUnitFailuresPassThrough makes each port the service calls fail in
// turn, and checks that the failure is what the operation answers, not a
// refusal the caller would act on.
func TestUnitFailuresPassThrough(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		fail string
		op   func(*graph, dependency.Dependency) error
	}{
		"the graph's lock": {"Lock", func(g *graph, _ dependency.Dependency) error {
			_, err := g.svc.Create(t.Context(), g.p, []dependency.Input{{Stack: "net", DependsOn: "app"}}, at)
			return err
		}},
		"the graph's edges": {"Edges", func(g *graph, _ dependency.Dependency) error {
			_, err := g.svc.Create(t.Context(), g.p, []dependency.Input{{Stack: "net", DependsOn: "app"}}, at)
			return err
		}},
		"the create's audit": {"Audit", func(g *graph, _ dependency.Dependency) error {
			_, err := g.svc.Create(t.Context(), g.p, []dependency.Input{{Stack: "net", DependsOn: "base"}}, at)
			return err
		}},
		"a find by upstream": {"Find", func(g *graph, _ dependency.Dependency) error {
			_, err := g.svc.Of(t.Context(), g.p, "app", nil, new("net"))
			return err
		}},
		"an update's write": {"Write", func(g *graph, d dependency.Dependency) error {
			_, err := g.svc.Update(t.Context(), g.p, d.ID.String(), kernel.Expect{}, true)
			return err
		}},
		"a delete": {"Delete", func(g *graph, d dependency.Dependency) error {
			_, err := g.svc.Delete(t.Context(), g.p, d.ID.String(), kernel.Expect{})
			return err
		}},
		"an addition's write": {"Write", func(g *graph, d dependency.Dependency) error {
			_, err := g.svc.AddReferences(t.Context(), g.p, d.ID.String(),
				[]dependency.ReferenceInput{{OutputName: "o", InputName: "I"}}, at)
			return err
		}},
		"an addition": {"AddReferences", func(g *graph, d dependency.Dependency) error {
			_, err := g.svc.AddReferences(t.Context(), g.p, d.ID.String(),
				[]dependency.ReferenceInput{{OutputName: "o", InputName: "I"}}, at)
			return err
		}},
		"a reference read": {"References", func(g *graph, _ dependency.Dependency) error {
			_, err := g.svc.DeleteReferences(t.Context(), g.p, []string{kernel.NewULID().String()})
			return err
		}},
		"a reference read under the locks": {"References again", func(g *graph, d dependency.Dependency) error {
			_, err := g.svc.DeleteReferences(t.Context(), g.p, []string{g.reference(t, d).String()})
			return err
		}},
		"a reference delete": {"DeleteReferences", func(g *graph, d dependency.Dependency) error {
			_, err := g.svc.DeleteReferences(t.Context(), g.p, []string{g.reference(t, d).String()})
			return err
		}},
		"a reference change's write": {"Write", func(g *graph, d dependency.Dependency) error {
			_, err := g.svc.DeleteReferences(t.Context(), g.p, []string{g.reference(t, d).String()})
			return err
		}},
		"a reference change's audit": {"Audit", func(g *graph, d dependency.Dependency) error {
			_, err := g.svc.DeleteReferences(t.Context(), g.p, []string{g.reference(t, d).String()})
			return err
		}},
		"a reference's space": {"References", func(g *graph, _ dependency.Dependency) error {
			_, err := g.svc.ReferenceSpaceOf(t.Context(), g.p.AccountID, kernel.NewULID().String())
			return err
		}},
		"the surface's dependency": {"Get", func(g *graph, d dependency.Dependency) error {
			_, err := g.svc.Surface().Env(t.Context(), g.p, d.ID.String())
			return err
		}},
		"a view's upstreams":    {"DependsOn", views},
		"a view's dependants":   {"DependedOnBy", views},
		"a view's closure up":   {"Upstream", views},
		"a view's closure down": {"Downstream", views},
	} {
		g := newGraph(t)
		d := g.edge(t, "app", "net")
		g.store.fail[c.fail] = errBoom
		if err := c.op(g, d); !errors.Is(err, errBoom) {
			t.Errorf("%s failing = %v, want its failure", name, err)
		}
	}
}

func views(g *graph, d dependency.Dependency) error {
	_, err := g.svc.Views(context.Background(), g.p, []kernel.ULID{d.Stack.ID})
	return err
}

// reference adds a reference to d directly in the store.
func (g *graph) reference(t *testing.T, d dependency.Dependency) kernel.ULID {
	t.Helper()
	id := kernel.NewULID()
	g.store.refs[id] = dependency.Owned{
		Reference:  stacksapi.Reference{ID: id, OutputName: "o", InputName: "I", Type: stacksapi.ReferenceEnvironmentVariable},
		Dependency: d.ID,
	}
	return id
}

// TestUnitDecisionFailures makes the access domain's decision fail, and
// the stacks service's read, and checks that every operation answers the
// failure rather than a refusal.
func TestUnitDecisionFailures(t *testing.T) {
	t.Parallel()
	for name, op := range map[string]func(*graph, dependency.Dependency) error{
		"a create": func(g *graph, _ dependency.Dependency) error {
			_, err := g.svc.Create(t.Context(), g.p, []dependency.Input{{Stack: "net", DependsOn: "app"}}, at)
			return err
		},
		"a read": func(g *graph, d dependency.Dependency) error {
			_, err := g.svc.Of(t.Context(), g.p, "app", new(d.ID.String()), nil)
			return err
		},
		"an update": func(g *graph, d dependency.Dependency) error {
			_, err := g.svc.Update(t.Context(), g.p, d.ID.String(), kernel.Expect{}, true)
			return err
		},
		"a view": views,
		"a surface": func(g *graph, d dependency.Dependency) error {
			_, err := g.svc.Surface().Env(t.Context(), g.p, d.ID.String())
			return err
		},
	} {
		g := newGraph(t)
		d := g.edge(t, "app", "net")
		g.authz.err = errBoom
		if err := op(g, d); !errors.Is(err, errBoom) {
			t.Errorf("%s with a failing decision = %v", name, err)
		}
		g = newGraph(t)
		d = g.edge(t, "app", "net")
		g.stacks.err = errBoom
		if name == "a view" || name == "a surface" || name == "an update" {
			continue
		}
		if err := op(g, d); !errors.Is(err, errBoom) {
			t.Errorf("%s with a failing stack read = %v", name, err)
		}
	}
}

// TestUnitHiddenDependencies reads and changes a dependency whose upstream
// lives in a space the caller cannot read: each answers it as missing,
// and the caller's update right on the dependant does not reveal it.
func TestUnitHiddenDependencies(t *testing.T) {
	t.Parallel()
	g := newGraph(t)
	ctx := t.Context()
	d := g.edge(t, "app", "vault")
	if _, err := g.svc.Get(ctx, g.p, d.ID.String()); !errors.Is(err, dependency.ErrNoDependency) {
		t.Errorf("Get = %v", err)
	}
	if _, err := g.svc.Update(ctx, g.p, d.ID.String(), kernel.Expect{}, true); !errors.Is(err, dependency.ErrNoDependency) {
		t.Errorf("Update = %v", err)
	}
	if _, err := g.svc.Of(ctx, g.p, "app", nil, new("vault")); !errors.Is(err, dependency.ErrNoDependency) {
		t.Errorf("Of by a hidden upstream = %v", err)
	}
	if _, err := g.svc.Of(ctx, g.p, "app", new(d.ID.String()), nil); !errors.Is(err, dependency.ErrNoDependency) {
		t.Errorf("Of by ID = %v", err)
	}
	v, err := g.svc.Views(ctx, g.p, []kernel.ULID{d.Stack.ID})
	if err != nil || len(v[d.Stack.ID].DependsOn) != 0 || len(v[d.Stack.ID].FullGraph) != 0 {
		t.Errorf("the view = %+v, %v; want the dependency left out", v, err)
	}
	ref := g.reference(t, d)
	_, err = g.svc.DeleteReferences(ctx, g.p, []string{ref.String()})
	if !errors.Is(err, dependency.ErrNoDependency) {
		t.Errorf("deleting a hidden dependency's reference = %v", err)
	}
	if _, err := g.svc.Surface().Env(ctx, g.p, d.ID.String()); !errors.Is(err, expr.ErrNoContext) {
		t.Errorf("the surface's context = %v", err)
	}
	if _, err := g.svc.Update(ctx, g.p, "nope", kernel.Expect{}, true); !errors.Is(err, dependency.ErrNoDependency) {
		t.Errorf("Update of a malformed ID = %v", err)
	}
}

// TestUnitReferenceRefusals refuses references a concurrent delete takes
// between the service's two reads, expressions the checker cannot check,
// and keeps a store's failure apart from a taken input name.
func TestUnitReferenceRefusals(t *testing.T) {
	t.Parallel()
	g := newGraph(t)
	ctx := t.Context()
	d := g.edge(t, "app", "net")
	ref := g.reference(t, d)
	g.store.vanish[ref] = true
	_, err := g.svc.UpdateReferences(ctx, g.p, []dependency.ReferenceUpdate{{
		ID: ref.String(), ReferenceInput: dependency.ReferenceInput{OutputName: "o", InputName: "I"},
	}}, at)
	if e, ok := errors.AsType[*dependency.NoReference](err); !ok || !strings.Contains(e.Error(), ref.String()) {
		t.Errorf("a reference deleted under the locks = %v", err)
	}

	g.svc.BindExpressions(fakeChecker{err: errBoom})
	_, err = g.svc.AddReferences(ctx, g.p, d.ID.String(),
		[]dependency.ReferenceInput{{OutputName: "o", InputName: "X", Expression: new("value")}}, at)
	if !errors.Is(err, errBoom) {
		t.Errorf("an expression the checker fails on = %v", err)
	}
	g.svc.BindExpressions(fakeChecker{})

	g.store.fail["AddReferences"] = &dependency.Exists{Detail: "X"}
	_, err = g.svc.AddReferences(ctx, g.p, d.ID.String(), []dependency.ReferenceInput{{OutputName: "o", InputName: "X"}}, at)
	if err == nil || err.Error() != "stacks: The dependency of app on net already maps the input X." {
		t.Errorf("a taken input name = %v", err)
	}
}

// TestUnitAuditActors records changes by a run and by a caller without a
// login, each named on the trail as the audit trail names them.
func TestUnitAuditActors(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		p    func(kernel.Principal) kernel.Principal
		user func(kernel.Principal) string
		run  bool
	}{
		"a run": {
			func(p kernel.Principal) kernel.Principal { p.Kind, p.Login = kernel.PrincipalRun, ""; return p },
			func(kernel.Principal) string { return "infraweave" }, true,
		},
		"a caller without a login": {
			func(p kernel.Principal) kernel.Principal { p.Login = ""; return p },
			func(p kernel.Principal) string { return p.ActorID.String() }, false,
		},
	} {
		g := newGraph(t)
		d := g.edge(t, "app", "net")
		p := c.p(g.p)
		if _, err := g.svc.Update(t.Context(), p, d.ID.String(), kernel.Expect{}, true); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		a := g.store.audits[0].Actor
		if a.Username != c.user(p) || (a.Run != kernel.ULID{}) != c.run {
			t.Errorf("%s is audited as %+v", name, a)
		}
	}
}

func errorAs[T error](err error) bool {
	_, ok := errors.AsType[T](err)
	return ok
}
