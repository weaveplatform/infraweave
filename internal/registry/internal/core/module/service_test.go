package module_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// update is the replacement of terraform-aws-vpc that keeps it in space
// and names pool, or no pool when pool is empty.
func update(space, pool string) module.UpdateInput {
	in := module.UpdateInput{
		Provider: "GIT", Repository: "terraform-aws-vpc",
		Settings: module.Settings{Branch: "main", Space: space},
	}
	if pool != "" {
		in.Settings.WorkerPool = &pool
	}
	return in
}

// TestUnitModuleSpaceIsResolvedAndConcealed checks that a write names
// a space the caller cannot read, or one deleted under it, as missing, not
// as forbidden, and that an action denied in a space it can read is
// refused with the action's name.
func TestUnitModuleSpaceIsResolvedAndConcealed(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		edit func(*fixture)
		want func(error) bool
	}{
		"unreadable": {
			edit: func(f *fixture) { f.access.deny[accessapi.ActionSpaceRead] = true },
			want: func(err error) bool { m, ok := errors.AsType[*module.Missing](err); return ok && m.Kind == "space" },
		},
		"deleted": {
			edit: func(f *fixture) { f.access.gone = []kernel.ULID{f.team} },
			want: func(err error) bool { m, ok := errors.AsType[*module.Missing](err); return ok && m.ID == "team" },
		},
		"create denied": {
			edit: func(f *fixture) { f.access.deny[accessapi.ActionModuleCreate] = true },
			want: func(err error) bool {
				d, ok := errors.AsType[*module.Denied](err)
				return ok && d.Action == accessapi.ActionModuleCreate &&
					d.Error() == "you may not perform MODULE_CREATE here"
			},
		},
	} {
		f := newFixture(t)
		c.edit(f)
		_, err := f.svc.Create(t.Context(), f.p, module.CreateInput{
			Provider: "GIT", Repository: "terraform-aws-vpc", Settings: module.Settings{Space: "team"},
		})
		if !c.want(err) || len(f.store.rows) != 0 {
			t.Errorf("Create with the space %s = %v", name, err)
		}
	}
	f := newFixture(t)
	_, err := f.svc.Module(t.Context(), f.p.AccountID, "absent")
	if m, ok := errors.AsType[*module.Missing](err); !ok || m.Error() != `registry: no module "absent"` {
		t.Errorf("Module(absent) = %v", err)
	}
}

// TestUnitModuleMoveNeedsStackUpdateOrManage checks that a module moves
// to a space where the caller holds STACK_UPDATE, or STACK_MANAGE alone,
// and is refused, naming STACK_MANAGE, where it holds neither.
func TestUnitModuleMoveNeedsStackUpdateOrManage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.create(t, "vpc", false)
	top := f.p.AccountID.ULID
	f.access.deny[accessapi.ActionStackUpdate] = true
	m, err := f.svc.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, update("root", ""))
	if err != nil || m.Space != top {
		t.Fatalf("Update to root with STACK_MANAGE = %+v, %v", m, err)
	}
	f.access.deny[accessapi.ActionStackManage] = true
	_, err = f.svc.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, update("team", ""))
	if d, ok := errors.AsType[*module.Denied](err); !ok || d.Action != accessapi.ActionStackManage {
		t.Errorf("Update to team with neither = %v", err)
	}
	if got := f.store.rows["terraform-aws-vpc"]; got.Space != top {
		t.Errorf("a refused move left the module in %s", got.Space)
	}
}

// TestUnitModuleMoveAsksEveryGuard checks that a move fails with a
// guard's failed read, and that a move no guard objects to passes.
func TestUnitModuleMoveAsksEveryGuard(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.create(t, "vpc", false)
	f.svc.Guard(guard{}, guard{err: errDown})
	if _, err := f.svc.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, update("root", "")); !errors.Is(err, errDown) {
		t.Errorf("Update with a guard down = %v", err)
	}
	f.svc.Guard(guard{}, guard{})
	if m, err := f.svc.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, update("root", "")); err != nil || m.Space != f.p.AccountID.ULID {
		t.Errorf("Update no guard objects to = %+v, %v", m, err)
	}
}

// TestUnitModuleWorkerPoolMustBeReachable checks that a pool the module's
// space does not reach is refused at the field that names it: in
// Spacelift's words when the account holds the pool, as not found when it
// does not, when it is no ULID, or when no workers domain is bound; and
// that a failed read of the pool fails the write.
func TestUnitModuleWorkerPoolMustBeReachable(t *testing.T) {
	t.Parallel()
	noAccess := "stack/module space has no access to the space that the worker pool belongs to"
	for name, c := range map[string]struct {
		edit   func(*fixture)
		pool   func(*fixture) string
		reason string
		err    error
	}{
		"held elsewhere": {
			edit:   func(f *fixture) { f.pools.held = nil },
			pool:   func(f *fixture) string { return f.pool.String() },
			reason: kernel.ReasonRule,
		},
		"unknown": {
			edit:   func(*fixture) {},
			pool:   func(*fixture) string { return kernel.NewULID().String() },
			reason: kernel.ReasonNotFound,
		},
		"no ULID": {
			edit:   func(*fixture) {},
			pool:   func(*fixture) string { return "pool" },
			reason: kernel.ReasonNotFound,
		},
		"hold down": {
			edit: func(f *fixture) { f.pools.holdErr = errDown },
			pool: func(f *fixture) string { return f.pool.String() },
			err:  errDown,
		},
		"metadata down": {
			edit: func(f *fixture) { f.pools.held, f.pools.metaErr = nil, errDown },
			pool: func(f *fixture) string { return f.pool.String() },
			err:  errDown,
		},
	} {
		f := newFixture(t)
		c.edit(f)
		_, err := f.svc.Create(t.Context(), f.p, module.CreateInput{
			Provider: "GIT", Repository: "terraform-aws-vpc",
			Settings: module.Settings{Space: "team", WorkerPool: new(c.pool(f))},
		})
		if c.err != nil {
			if !errors.Is(err, c.err) {
				t.Errorf("Create with the pool %s = %v", name, err)
			}
			continue
		}
		inv, ok := errors.AsType[*kernel.Invalid](err)
		if !ok || len(inv.Errors) != 1 || inv.Errors[0].Reason != c.reason ||
			inv.Errors[0].Pointer != "/updateInput/workerPool" ||
			(c.reason == kernel.ReasonRule) != (inv.Detail == noAccess) {
			t.Errorf("Create with the pool %s = %v", name, err)
		}
	}
	for name, edit := range map[string]func(*module.Deps){
		"no workers domain": func(d *module.Deps) { d.Pools, d.PoolMetadata = nil, nil },
		"no pool metadata":  func(d *module.Deps) { d.PoolMetadata = nil },
	} {
		f := newFixture(t, edit)
		f.pools.held = nil
		_, err := f.svc.Create(t.Context(), f.p, module.CreateInput{
			Provider: "GIT", Repository: "terraform-aws-vpc",
			Settings: module.Settings{Space: "team", WorkerPool: new(f.pool.String())},
		})
		if inv, ok := errors.AsType[*kernel.Invalid](err); !ok || inv.Errors[0].Reason != kernel.ReasonNotFound {
			t.Errorf("Create with %s = %v", name, err)
		}
	}
}

// TestUnitPoolInUseListsTheModulesThatNameIt checks that a pool's delete
// weighs each module that names it, with its space.
func TestUnitPoolInUseListsTheModulesThatNameIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.create(t, "vpc", true)
	f.create(t, "net", false)
	uses, err := f.svc.PoolInUse(t.Context(), f.p.AccountID, f.pool)
	want := []workersapi.PoolUse{{Stack: "terraform-aws-vpc", Space: f.team}}
	if err != nil || !reflect.DeepEqual(uses, want) {
		t.Errorf("PoolInUse = %+v, %v; want %+v", uses, err, want)
	}
	f.store.fail["ByPool"] = true
	if _, err := f.svc.PoolInUse(t.Context(), f.p.AccountID, f.pool); !errors.Is(err, errDown) {
		t.Errorf("PoolInUse with the store down = %v", err)
	}
}

// TestUnitModuleIDIsSharedWithStacks checks that a module never takes an
// ID a stack holds, that the create fails when the stacks domain's fence
// cannot be taken, and that a stack's create learns of a module's ID.
func TestUnitModuleIDIsSharedWithStacks(t *testing.T) {
	t.Parallel()
	create := module.CreateInput{Provider: "GIT", Repository: "terraform-aws-vpc", Settings: module.Settings{Space: "team"}}
	f := newFixture(t, func(d *module.Deps) { d.StackIDs = stackIDs{taken: []string{"terraform-aws-vpc"}} })
	_, err := f.svc.Create(t.Context(), f.p, create)
	if h, ok := errors.AsType[*module.IDHeldByStack](err); !ok || !strings.Contains(h.Error(), `"terraform-aws-vpc"`) {
		t.Errorf("Create of a stack's ID = %v", err)
	}
	f = newFixture(t, func(d *module.Deps) { d.StackIDs = stackIDs{err: errDown} })
	if _, err := f.svc.Create(t.Context(), f.p, create); !errors.Is(err, errDown) || len(f.store.rows) != 0 {
		t.Errorf("Create with the stacks domain down = %v", err)
	}
	f = newFixture(t, func(d *module.Deps) { d.StackIDs = nil })
	f.create(t, "vpc", false)
	f.store.fail["BySlug"] = true
	if held, err := f.svc.Held(t.Context(), f.p.AccountID, "terraform-aws-vpc"); !errors.Is(err, errDown) || held {
		t.Errorf("Held with the store down = %t, %v", held, err)
	}
}

// TestUnitModuleWritesFailWithTheirSteps checks that each module write
// fails, not passes or refuses, when a step it takes fails: reading the
// space or the module, deciding the caller's rights, writing the row, or
// telling the domains that hear of module writes.
func TestUnitModuleWritesFailWithTheirSteps(t *testing.T) {
	t.Parallel()
	writes := map[string]func(*fixture) error{
		"Create": func(f *fixture) error {
			_, err := f.svc.Create(t.Context(), f.p, module.CreateInput{
				Provider: "GIT", Repository: "terraform-aws-net", Settings: module.Settings{Space: "team"},
			})
			return err
		},
		"Update": func(f *fixture) error {
			_, err := f.svc.Update(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{}, update("root", ""))
			return err
		},
		"SetDisabled": func(f *fixture) error {
			_, err := f.svc.SetDisabled(t.Context(), f.p, "terraform-aws-vpc", true)
			return err
		},
		"Delete": func(f *fixture) error {
			_, err := f.svc.Delete(t.Context(), f.p, "terraform-aws-vpc", kernel.Expect{})
			return err
		},
	}
	steps := map[string]struct {
		fail   func(*fixture)
		writes []string
	}{
		"space find": {func(f *fixture) { f.access.fail["Find"] = true }, []string{"Create", "Update"}},
		"space hold": {func(f *fixture) { f.access.fail["Hold"] = true }, []string{"Create", "Update"}},
		"authorize":  {func(f *fixture) { f.access.fail["Authorize"] = true }, []string{"Create", "Update"}},
		"read":       {func(f *fixture) { f.store.fail["BySlug"] = true }, []string{"Update", "SetDisabled", "Delete"}},
		"create":     {func(f *fixture) { f.store.fail["Create"] = true }, []string{"Create"}},
		"write":      {func(f *fixture) { f.store.fail["Write"] = true }, []string{"Update", "SetDisabled"}},
		"delete":     {func(f *fixture) { f.store.fail["Delete"] = true }, []string{"Delete"}},
		"changes": {
			func(f *fixture) { f.svc = module.New(withChanges(f.deps, changes{err: errDown})) },
			[]string{"Create", "Update", "SetDisabled", "Delete"},
		},
	}
	for step, s := range steps {
		for _, w := range s.writes {
			f := newFixture(t)
			f.create(t, "vpc", false)
			s.fail(f)
			if err := writes[w](f); !errors.Is(err, errDown) {
				t.Errorf("%s with the %s down = %v", w, step, err)
			}
		}
	}
	f := newFixture(t)
	for _, w := range []string{"Update", "SetDisabled", "Delete"} {
		if err := writes[w](f); !isMissingModule(err) {
			t.Errorf("%s of a module the account lacks = %v", w, err)
		}
	}
}

func withChanges(d module.Deps, c ...module.Changes) module.Deps {
	d.Changes = c
	return d
}

func isMissingModule(err error) bool {
	m, ok := errors.AsType[*module.Missing](err)
	return ok && m.Kind == "module"
}

// TestUnitModuleSearchScope checks that a search and a suggestion are
// asked in the spaces the caller reads, with each pool the account's
// modules name by its name, leaving out a pool the workers domain no
// longer knows; and that each fails with a failed read of the scope.
func TestUnitModuleSearchScope(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.create(t, "vpc", true)
	gone := kernel.NewULID()
	f.pools.held = append(f.pools.held, gone)
	f.create(t, "net", false)
	m := f.store.rows["terraform-aws-net"]
	m.WorkerPool = &gone
	f.store.rows[m.Slug] = m
	if _, err := f.svc.Search(t.Context(), f.p, search.Input{}); err != nil {
		t.Fatal(err)
	}
	want := []port.PoolName{{ID: f.pool, Name: "team-pool"}}
	if !reflect.DeepEqual(f.store.scope.Pools, want) || len(f.store.scope.Reachable) != 2 || len(f.store.scope.Spaces) != 2 {
		t.Errorf("Search scope = %+v; want the pools %+v", f.store.scope, want)
	}
	f = newFixture(t, func(d *module.Deps) { d.PoolMetadata = nil })
	f.create(t, "vpc", true)
	if _, err := f.svc.Suggest(t.Context(), f.p, search.SuggestionsInput{}); err != nil || f.store.scope.Pools != nil {
		t.Errorf("Suggest without pool metadata = %v, scope pools %+v", err, f.store.scope.Pools)
	}
	for name, fail := range map[string]func(*fixture){
		"reachable": func(f *fixture) { f.access.fail["Reachable"] = true },
		"tree":      func(f *fixture) { f.access.fail["Tree"] = true },
		"pool IDs":  func(f *fixture) { f.store.fail["PoolIDs"] = true },
		"metadata":  func(f *fixture) { f.pools.metaErr = errDown },
	} {
		f := newFixture(t)
		f.create(t, "vpc", true)
		fail(f)
		if _, err := f.svc.Search(t.Context(), f.p, search.Input{}); !errors.Is(err, errDown) {
			t.Errorf("Search with the %s down = %v", name, err)
		}
		if _, err := f.svc.Suggest(t.Context(), f.p, search.SuggestionsInput{}); !errors.Is(err, errDown) {
			t.Errorf("Suggest with the %s down = %v", name, err)
		}
	}
}

// TestUnitModuleAttachmentTargets checks that the configuration and the
// policies domains find no module the account lacks, that every module
// read of theirs fails with the store, and that the hand attachments name
// each module once however many attachments it has.
func TestUnitModuleAttachmentTargets(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctxs, pols := f.svc.ContextAttachments(), f.svc.PolicyAttachments()
	acct := f.p.AccountID
	if _, err := ctxs.Target(t.Context(), acct, "absent"); !errors.Is(err, configapi.ErrNoModule) {
		t.Errorf("context Target(absent) = %v", err)
	}
	if _, err := pols.Target(t.Context(), acct, "absent"); !errors.Is(err, policyapi.ErrNoModule) {
		t.Errorf("policy Target(absent) = %v", err)
	}
	vpc := f.create(t, "vpc", false)
	net := f.create(t, "net", false)
	a, b := kernel.NewULID(), kernel.NewULID()
	f.store.pairs = []port.Pair{{Module: vpc.ID, Entity: a}, {Module: vpc.ID, Entity: b}, {Module: net.ID, Entity: a}}
	hand, err := ctxs.HandAttached(t.Context(), acct)
	if err != nil || len(hand) != 3 || hand[1].Module.Slug != "terraform-aws-vpc" || hand[2].Module.Slug != "terraform-aws-net" || f.store.byID != 2 {
		t.Errorf("context HandAttached = %+v, %v after %d module reads", hand, err, f.store.byID)
	}
	if hand, err := pols.HandAttached(t.Context(), acct); err != nil || len(hand) != 3 || hand[2].Entity != a {
		t.Errorf("policy HandAttached = %+v, %v", hand, err)
	}

	for method, calls := range map[string][]func(context.Context) error{
		"HandAttached": {
			func(ctx context.Context) error { _, err := ctxs.HandAttached(ctx, acct); return err },
			func(ctx context.Context) error { _, err := pols.HandAttached(ctx, acct); return err },
		},
		"ByID": {
			func(ctx context.Context) error { _, err := ctxs.HandAttached(ctx, acct); return err },
		},
		"InSpaces": {
			func(ctx context.Context) error { _, err := ctxs.Labelled(ctx, acct, []kernel.ULID{f.team}); return err },
			func(ctx context.Context) error { _, err := pols.Labelled(ctx, acct, []kernel.ULID{f.team}); return err },
		},
		"ModuleContexts": {
			func(ctx context.Context) error { _, _, err := f.svc.Configuration(ctx, acct, vpc.ID); return err },
		},
		"Elements": {
			func(ctx context.Context) error { _, _, err := f.svc.Configuration(ctx, acct, vpc.ID); return err },
		},
	} {
		f.store.fail = map[string]bool{method: true}
		for i, call := range calls {
			if err := call(t.Context()); !errors.Is(err, errDown) {
				t.Errorf("call %d with %s down = %v", i, method, err)
			}
		}
	}
}
