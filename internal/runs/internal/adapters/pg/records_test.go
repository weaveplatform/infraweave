package pg_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// planning creates a run of typ and moves it to PLANNING, a second a
// state.
func (w *world) planning(t *testing.T, typ kernel.RunType, commit string) lifecycle.Run {
	t.Helper()
	run := mustCreate(t, w, typ, commit)
	run = w.later(t, run, kernel.RunStateReady, machine.DriverScheduler,
		machine.GuardStackLockFree, machine.GuardApproved, machine.GuardUpstreamFinished,
		machine.GuardExternalSettled, machine.GuardStackEnabled)
	w.takeLock(t, run)
	run = w.later(t, run, kernel.RunStatePreparing, machine.DriverWorkerClaim)
	run = w.later(t, run, kernel.RunStateInitializing, machine.DriverWorkerReport)
	return w.later(t, run, kernel.RunStatePlanning, machine.DriverWorkerReport)
}

// later moves run to state a second after the last move.
func (w *world) later(t *testing.T, run lifecycle.Run, to kernel.RunState, by machine.Driver, checked ...machine.Guard) lifecycle.Run {
	t.Helper()
	w.now = w.now.Add(time.Second)
	return w.mustMove(t, run, to, by, checked...)
}

// TestAccRunRecords follows a stack's run record through its runs: empty
// before a run changes its state; the tracked run and when it changed the
// state while each one runs; lastApplyAt kept from the last apply; a
// failed destroy run only while it is the last to change the state and
// only once it planned; and the destroy run that finished, until a
// tracked run waits or applies again.
func TestAccRunRecords(t *testing.T) {
	w := newWorld(t)
	want := func(when string, want stacksapi.RunRecord) {
		t.Helper()
		all, err := w.store.RunRecords(t.Context(), w.acct, []kernel.ULID{w.stack, kernel.NewULID()})
		if err != nil {
			t.Fatal(err)
		}
		got, ok := all[w.stack]
		if none := reflect.DeepEqual(want, stacksapi.RunRecord{}); none == ok || len(all) > 1 {
			t.Fatalf("%s: records = %+v, want none %v", when, all, none)
		}
		for _, at := range []**time.Time{&got.StateSetAt, &got.LastApplyAt, &want.StateSetAt, &want.LastApplyAt} {
			if *at != nil {
				*at = new((*at).UTC().Truncate(time.Microsecond))
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: record = %+v, want %+v", when, got, want)
		}
	}
	want("no run", stacksapi.RunRecord{})
	queued := mustCreate(t, w, kernel.RunTypeTracked, "queued")
	want("a queued run", stacksapi.RunRecord{})
	w.later(t, queued, kernel.RunStateCanceled, machine.DriverAPI)
	want("a canceled run", stacksapi.RunRecord{})

	run := w.planning(t, kernel.RunTypeTracked, "first")
	want("a planning run", stacksapi.RunRecord{StateSetAt: new(w.now), StateSetBy: new(run.ID)})
	run = w.later(t, run, kernel.RunStateApplying, machine.DriverDecision)
	applied := w.now
	run = w.later(t, run, kernel.RunStateFinished, machine.DriverWorkerReport)
	want("an applied run", stacksapi.RunRecord{StateSetAt: new(w.now), StateSetBy: new(run.ID), LastApplyAt: &applied})

	unplanned := w.planning(t, kernel.RunTypeDestroy, "unplanned")
	w.later(t, unplanned, kernel.RunStateFailed, machine.DriverLiveness)
	want("a destroy run that failed before it planned", stacksapi.RunRecord{
		StateSetAt: new(w.now), StateSetBy: new(unplanned.ID), LastApplyAt: &applied,
	})
	denied := w.planning(t, kernel.RunTypeDestroy, "denied")
	w.plan(t, denied)
	w.later(t, denied, kernel.RunStateFailed, machine.DriverDecision)
	want("a destroy run that failed after it planned", stacksapi.RunRecord{
		StateSetAt: new(w.now), StateSetBy: new(denied.ID), LastApplyAt: &applied, FailedDestroy: new(denied.ID),
	})
	idle := w.planning(t, kernel.RunTypeTracked, "idle")
	want("a run after the failed destroy", stacksapi.RunRecord{
		StateSetAt: new(w.now), StateSetBy: new(idle.ID), LastApplyAt: &applied,
	})
	w.later(t, idle, kernel.RunStateFinished, machine.DriverDecision)

	destroy := w.planning(t, kernel.RunTypeDestroy, "destroy")
	w.plan(t, destroy)
	destroy = w.later(t, destroy, kernel.RunStateDestroying, machine.DriverDecision)
	w.later(t, destroy, kernel.RunStateFinished, machine.DriverWorkerReport)
	destroyed := stacksapi.RunRecord{
		StateSetAt: new(w.now), StateSetBy: new(destroy.ID), LastApplyAt: &applied, Destroyed: new(destroy.ID),
	}
	want("a finished destroy run", destroyed)
	again := mustCreate(t, w, kernel.RunTypeTracked, "again")
	pending := destroyed
	pending.Destroyed = nil
	want("a tracked run waiting after the destroy", pending)
	again = w.later(t, again, kernel.RunStateDiscarded, machine.DriverAPI)
	want("the waiting run discarded", stacksapi.RunRecord{
		StateSetAt: new(w.now), StateSetBy: new(again.ID), LastApplyAt: &applied, Destroyed: new(destroy.ID),
	})
	run = w.planning(t, kernel.RunTypeTracked, "recreate")
	run = w.later(t, run, kernel.RunStateApplying, machine.DriverDecision)
	applied = w.now
	run = w.later(t, run, kernel.RunStateFailed, machine.DriverWorkerReport)
	want("an apply after the destroy", stacksapi.RunRecord{
		StateSetAt: new(w.now), StateSetBy: new(run.ID), LastApplyAt: &applied,
	})

	if got, err := w.store.RunRecords(t.Context(), kernel.NewAccountID(), []kernel.ULID{w.stack}); err != nil || len(got) != 0 {
		t.Errorf("another account's records = %+v, %v", got, err)
	}
	w.db.Close()
	if _, err := w.store.RunRecords(t.Context(), w.acct, []kernel.ULID{w.stack}); err == nil {
		t.Error("records of a closed pool were answered")
	}
}

// plan keeps the delta of run's plan, as its planning report does.
func (w *world) plan(t *testing.T, run lifecycle.Run) {
	t.Helper()
	if err := w.in(t, func(ctx context.Context) error {
		return w.store.SetDelta(ctx, run, kernel.PlanDelta{Delete: 1})
	}); err != nil {
		t.Fatal(err)
	}
}
