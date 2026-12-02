package pg_test

import (
	"context"
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/dependencies"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/schedule"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// brokenChain is a chain that fails, over a store that fails the read
// fail names.
type brokenChain struct {
	*pg.Store
	fail string
}

func (brokenChain) Follow(context.Context, []lifecycle.Run) error { return errInjected }

func (brokenChain) Waiting(context.Context, lifecycle.Run) ([]kernel.ULID, error) {
	return nil, errInjected
}

func (brokenChain) Gates(context.Context, kernel.AccountID, []lifecycle.Run) (map[kernel.ULID]dependencies.Gate, error) {
	return nil, errInjected
}

func (b brokenChain) Upstreams(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]dependencies.Link, error) {
	if b.fail == "Upstreams" {
		return nil, errInjected
	}
	return b.Store.Upstreams(ctx, acct, runs)
}

func (b brokenChain) Downstreams(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]dependencies.Link, error) {
	if b.fail == "Downstreams" {
		return nil, errInjected
	}
	return b.Store.Downstreams(ctx, acct, runs)
}

// goneStack answers stack as one the account no longer has.
type goneStack struct {
	*fakeStacks
	stack kernel.ULID
}

func (g goneStack) Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error) {
	if id == g.stack {
		return stacksapi.Stack{}, stacksapi.ErrNotFound
	}
	return g.fakeStacks.Get(ctx, acct, id)
}

// TestAccDependencyChainFailures fails a creation whose chain fails, an
// end whose waiting runs cannot be read, a walk whose gates cannot be
// read, and a view whose chain or its stacks cannot be read; a run on a
// stack that is gone is left out of a view.
func TestAccDependencyChainFailures(t *testing.T) {
	c := newChained(t, "app")
	c.depend("app", "network")
	root, _, err := c.create(t, kernel.RunTypeTracked, "a")
	if err != nil {
		t.Fatal(err)
	}
	app := c.runsOn(t, "app")[0]

	a := c.access()
	p := kernel.Principal{AccountID: c.acct, Login: "alice"}
	var stacks stacksapi.Stacks = c.world.stacks
	views := func(chains read.ChainStore, run lifecycle.Run) ([]read.View, error) {
		reader := read.New(read.Deps{DB: c.db, Store: c.store, Stacks: stacks, Spaces: a, Authz: a, Chains: chains})
		var out []read.View
		err := c.in(t, func(ctx context.Context) error {
			var err error
			out, err = reader.Views(ctx, p, run)
			return err
		})
		return out, err
	}
	for _, fail := range []string{"Upstreams", "Downstreams"} {
		if _, err := views(brokenChain{c.store, fail}, app); !errors.Is(err, errInjected) {
			t.Errorf("a view whose %s fail: %v", fail, err)
		}
	}
	c.world.stacks.err["Get"] = errInjected
	if _, err := views(c.store, app); !errors.Is(err, errInjected) {
		t.Errorf("a view whose stack read fails: %v", err)
	}
	delete(c.world.stacks.err, "Get")
	a.err["Authorize"] = errInjected
	if _, err := views(c.store, app); !errors.Is(err, errInjected) {
		t.Errorf("a view whose authorization fails: %v", err)
	}
	delete(a.err, "Authorize")
	stacks = goneStack{c.world.stacks, c.stacks["app"]}
	if vs, err := views(c.store, root); err != nil || len(vs[0].Chain.DependedOnBy) != 0 {
		t.Errorf("a gone stack's run shows as %+v, %v", vs, err)
	}

	c.lc.BindChain(brokenChain{Store: c.store})
	if _, _, err := c.create(t, kernel.RunTypeTracked, "b"); !errors.Is(err, errInjected) {
		t.Errorf("a creation whose chain fails: %v", err)
	}
	if _, err := c.move(t, root, kernel.RunStateCanceled, machine.DriverAPI); !errors.Is(err, errInjected) {
		t.Errorf("an end whose waiting runs fail: %v", err)
	}
	broken := schedule.New(schedule.Deps{
		DB: c.db, Store: c.store, Stacks: c.world.stacks, Lifecycle: c.lc, Queue: c.jobs,
		Upstreams: brokenChain{Store: c.store},
	})
	err = c.in(t, func(ctx context.Context) error { return broken.Schedule(ctx, c.acct, c.stacks["app"]) })
	if !errors.Is(err, errInjected) {
		t.Errorf("a walk whose gates fail: %v", err)
	}
}
