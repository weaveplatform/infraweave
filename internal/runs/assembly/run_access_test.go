package assembly

import (
	"context"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// TestAccARunsTokenIsLiveFromInitializingThroughDestroying checks the
// states in which a run's in-run API token authenticates, for a stack's
// run and a module's run alike: from INITIALIZING through DESTROYING
// while the run works, and never while it waits or once it has ended.
//
// ref: Spacelift as observed, 2026-12-19; decision 0006 § "In-run API token"
func TestAccARunsTokenIsLiveFromInitializingThroughDestroying(t *testing.T) {
	w := newTestRuns(t)
	stack := oneStack{settings: stacksapi.Settings{
		Stack: stacksapi.Stack{
			ID: kernel.NewULID(), Account: w.acct, Slug: "network", Name: "Network", Space: kernel.NewULID(),
		},
		WorkerPool: w.module.WorkerPool,
	}}
	w.domain = New(Deps{
		DB: w.db, Keys: w.keys, Spaces: heldSpaces{}, ClaimSpaces: heldSpaces{},
		ClaimStacks: stack, Stacks: stack, Events: w.updates, Jobs: w.jobs, Now: w.clock,
		Settings: DefaultSettings(),
	})
	var tracked runsapi.CreatedRun
	if err := w.in(t, func(ctx context.Context) error {
		var err error
		tracked, err = w.domain.Creator().Create(ctx, runsapi.CreateRequest{
			Account: w.acct, Stack: stack.settings.ID, Type: kernel.RunTypeTracked,
			TriggeredBy: "alice", Mode: runsapi.None,
			Commit: runsapi.Commit{Hash: "abc", Message: "m", AuthorName: "Alice", Timestamp: w.clock()},
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	runs := map[string]kernel.ULID{"a stack's run": tracked.ID, "a module's run": w.create(t)}
	states := map[kernel.RunState]bool{
		kernel.RunStateInitializing: true, kernel.RunStatePlanning: true, kernel.RunStateApplying: true,
		kernel.RunStateDestroying: true, kernel.RunStatePerforming: true,
		kernel.RunStateQueued: false, kernel.RunStateReady: false, kernel.RunStatePreparing: false,
		kernel.RunStateUnconfirmed: false, kernel.RunStateFinished: false, kernel.RunStateFailed: false,
		kernel.RunStateCanceled: false, kernel.RunStateDiscarded: false, kernel.RunStateStopped: false,
		kernel.RunStateSkipped: false,
	}
	for name, run := range runs {
		for state, want := range states {
			if _, err := w.db.Exec(t.Context(), `UPDATE runs SET state = $1 WHERE id = $2`, string(state), run); err != nil {
				t.Fatal(err)
			}
			got, err := w.domain.RunAccess().RunAccess(t.Context(), w.acct, run)
			if err != nil {
				t.Fatalf("%s in %s: %v", name, state, err)
			}
			if got.Live != want {
				t.Errorf("%s in %s: Live %v, want %v", name, state, got.Live, want)
			}
		}
	}
}
