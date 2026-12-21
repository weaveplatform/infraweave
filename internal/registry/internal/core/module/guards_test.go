package module_test

import (
	"errors"
	"reflect"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// TestUnitSpaceMoveNamesTheModulesThatLoseTheirPool checks that a space
// move names, by ID and as modules, each module in the moved spaces whose
// worker pool lives in an ancestor it reaches only before the move; a
// module whose pool lives in its own space, or that names none, is kept
// out, and a move of a space that holds no pooled module names nothing.
func TestUnitSpaceMoveNamesTheModulesThatLoseTheirPool(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.p.AccountID
	top := acct.ULID
	other, upper := kernel.NewULID(), kernel.NewULID()
	f.access.nodes = []accessapi.SpaceNode{
		{ID: top, Slug: "root"},
		{ID: upper, Slug: "upper", Parent: top, Inherit: true},
		{ID: f.team, Slug: "team", Parent: upper, Inherit: true},
		{ID: other, Slug: "other", Parent: top},
	}
	f.pools.held = []kernel.ULID{f.pool}
	f.pools.meta[f.pool] = workersapi.PoolMetadata{ID: f.pool, Space: upper, Name: "upper-pool"}
	own := kernel.NewULID()
	f.pools.held = append(f.pools.held, own)
	f.pools.meta[own] = workersapi.PoolMetadata{ID: own, Space: f.team, Name: "team-pool"}

	f.create(t, "zeta", true)
	f.create(t, "alpha", true)
	f.create(t, "bare", false)
	kept := f.create(t, "kept", false)
	pool := own.String()
	if _, err := f.svc.Update(t.Context(), f.p, kept.Slug, kernel.Expect{}, module.UpdateInput{
		Provider: "GIT", Repository: "terraform-aws-kept",
		Settings: module.Settings{Branch: "main", Space: "team", WorkerPool: &pool},
	}); err != nil {
		t.Fatal(err)
	}

	guard := f.svc.SpaceGuard()
	move := accessapi.SpaceMove{Account: acct, Space: f.team, From: []kernel.ULID{upper, top}, To: []kernel.ULID{other, top}}
	lost, err := guard.LostOnMove(t.Context(), move)
	want := []accessapi.LostReach{
		{Stack: "terraform-aws-alpha", Entity: "worker pool upper-pool", Module: true},
		{Stack: "terraform-aws-zeta", Entity: "worker pool upper-pool", Module: true},
	}
	if err != nil || !reflect.DeepEqual(lost, want) {
		t.Errorf("LostOnMove of team under other = %+v, %v; want %+v", lost, err, want)
	}

	stay := accessapi.SpaceMove{Account: acct, Space: f.team, From: []kernel.ULID{upper, top}, To: []kernel.ULID{upper, top}}
	if lost, err := guard.LostOnMove(t.Context(), stay); err != nil || len(lost) != 0 {
		t.Errorf("LostOnMove of team under its own parent = %+v, %v; want none", lost, err)
	}
	if lost, err := guard.LostOnMove(t.Context(), accessapi.SpaceMove{Account: acct, Space: other, To: []kernel.ULID{upper}}); err != nil || lost != nil {
		t.Errorf("LostOnMove of a space without pooled modules = %+v, %v; want none", lost, err)
	}

	if in, err := guard.SpaceInUse(t.Context(), acct, f.team); err != nil || !in {
		t.Errorf("SpaceInUse of team = %t, %v; want true", in, err)
	}
	if in, err := guard.SpaceInUse(t.Context(), acct, other); err != nil || in {
		t.Errorf("SpaceInUse of other = %t, %v; want false", in, err)
	}
}

// TestUnitSpaceMoveWithoutPoolMetadataNamesNothing checks that a registry
// constructed without the workers domain's metadata weighs no pool.
func TestUnitSpaceMoveWithoutPoolMetadataNamesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(d *module.Deps) { d.PoolMetadata = nil })
	f.create(t, "vpc", true)
	lost, err := f.svc.SpaceGuard().LostOnMove(t.Context(), accessapi.SpaceMove{
		Account: f.p.AccountID, Space: f.team, To: []kernel.ULID{kernel.NewULID()},
	})
	if err != nil || lost != nil {
		t.Errorf("LostOnMove = %+v, %v; want none", lost, err)
	}
}

// TestUnitSpaceMoveFailsWithItsReads checks that a space move fails, not
// passes, when the modules, the space tree or a pool cannot be read.
func TestUnitSpaceMoveFailsWithItsReads(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]func(*fixture){
		"modules":  func(f *fixture) { f.store.fail["Pooled"] = true },
		"tree":     func(f *fixture) { f.access.fail["Tree"] = true },
		"metadata": func(f *fixture) { f.pools.metaErr = errDown },
	} {
		f := newFixture(t)
		f.create(t, "vpc", true)
		fail(f)
		_, err := f.svc.SpaceGuard().LostOnMove(t.Context(), accessapi.SpaceMove{
			Account: f.p.AccountID, Space: f.team, To: []kernel.ULID{kernel.NewULID()},
		})
		if !errors.Is(err, errDown) {
			t.Errorf("LostOnMove with the %s down = %v", name, err)
		}
	}
	f := newFixture(t)
	f.store.fail["InSpace"] = true
	if _, err := f.svc.SpaceGuard().SpaceInUse(t.Context(), f.p.AccountID, f.team); !errors.Is(err, errDown) {
		t.Errorf("SpaceInUse with the store down = %v", err)
	}
}

// TestUnitPurgeDeletesEveryModuleInBatches checks that a purge deletes
// batch modules at a time until none is left, and stops at a failing
// batch.
func TestUnitPurgeDeletesEveryModuleInBatches(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		f.create(t, name, false)
	}
	if err := f.svc.Purge(t.Context(), f.p.AccountID, 2); err != nil || len(f.store.rows) != 0 {
		t.Errorf("Purge = %v, leaving %d modules; want none", err, len(f.store.rows))
	}
	f.create(t, "f", false)
	f.store.fail["Purge"] = true
	if err := f.svc.Purge(t.Context(), f.p.AccountID, 2); !errors.Is(err, errDown) || len(f.store.rows) != 1 {
		t.Errorf("Purge with the store down = %v, leaving %d modules", err, len(f.store.rows))
	}
}
