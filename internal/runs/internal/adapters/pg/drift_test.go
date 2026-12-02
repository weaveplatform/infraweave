package pg_test

import (
	"context"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// driftTables are the tables that hold a stack's drift.
var driftTables = []string{"stack_drift", "stack_drifted_resources"}

// TestAccDrift marks a stack and its resources drifted from a drift
// detection run: the stack names the run that found drift last, an
// address already marked keeps its first time and run, and one no longer
// drifted loses its mark. An apply clears the marks of the addresses it
// changed and the stack's drift with the last of them, a run that found
// no drift clears them all, and neither touches another stack's. Deleting
// the stack and purging the account remove what is left.
func TestAccDrift(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	s := pg.New(db, nil)
	acct, other := kernel.NewAccountID(), kernel.NewAccountID()
	stack, beside := kernel.NewULID(), kernel.NewULID()
	run := func(acct kernel.AccountID, stack kernel.ULID) lifecycle.Run {
		return lifecycle.Run{Account: acct, ID: insertRun(t, db, acct, stack, false), Stack: stack}
	}
	first, second := run(acct, stack), run(acct, stack)
	neighbour, foreign := run(acct, beside), run(other, stack)
	t1 := time.Unix(1_700_000_000, 0).UTC()
	t2 := t1.Add(time.Hour)

	marks := func(acct kernel.AccountID, stack kernel.ULID) []runsapi.DriftedResource {
		t.Helper()
		got, err := s.DriftedResources(ctx, acct, stack)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	same := func(got []runsapi.DriftedResource, want ...runsapi.DriftedResource) bool {
		if len(got) != len(want) {
			return false
		}
		for i, w := range want {
			if got[i].Address != w.Address || !got[i].DriftedAt.Equal(w.DriftedAt) || got[i].Run != w.Run {
				return false
			}
		}
		return true
	}
	drifted := func(stacks ...kernel.ULID) map[kernel.ULID]kernel.ULID {
		t.Helper()
		got, err := s.Drifted(ctx, acct, stacks)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	inTx := func(fn func(ctx context.Context) error) {
		t.Helper()
		if err := tx.Do(ctx, db, tx.Options{}, fn); err != nil {
			t.Fatal(err)
		}
	}

	if got := marks(acct, stack); got == nil || len(got) != 0 || len(drifted(stack, beside)) != 0 {
		t.Errorf("a stack no run found drifted: marks %+v, drift %v", got, drifted(stack))
	}
	inTx(func(ctx context.Context) error {
		if err := s.ReplaceDrift(ctx, first, []string{"b.one", "a.one", "b.one"}, t1); err != nil {
			return err
		}
		if err := s.ReplaceDrift(ctx, neighbour, []string{"a.one"}, t1); err != nil {
			return err
		}
		return s.ReplaceDrift(ctx, foreign, []string{"a.one"}, t1)
	})
	if got := marks(acct, stack); !same(got,
		runsapi.DriftedResource{Address: "a.one", DriftedAt: t1, Run: first.ID},
		runsapi.DriftedResource{Address: "b.one", DriftedAt: t1, Run: first.ID}) {
		t.Errorf("the first detection's marks = %+v", got)
	}
	if got := drifted(stack, beside, kernel.NewULID()); len(got) != 2 || got[stack] != first.ID ||
		got[beside] != neighbour.ID {
		t.Errorf("the drifted stacks = %v", got)
	}

	// A later detection keeps b.one's first time, marks c.one and drops
	// a.one, and the stack names the later run.
	inTx(func(ctx context.Context) error {
		return s.ReplaceDrift(ctx, second, []string{"b.one", "c.one"}, t2)
	})
	if got := marks(acct, stack); !same(got,
		runsapi.DriftedResource{Address: "b.one", DriftedAt: t1, Run: first.ID},
		runsapi.DriftedResource{Address: "c.one", DriftedAt: t2, Run: second.ID}) {
		t.Errorf("the second detection's marks = %+v", got)
	}
	if got := drifted(stack); got[stack] != second.ID {
		t.Errorf("the stack's detecting run = %v, want %s", got, second.ID)
	}

	// An apply that changed c.one and an address that is not marked.
	inTx(func(ctx context.Context) error {
		return s.ClearDrifted(ctx, second, []string{"c.one", "z.one"})
	})
	if got := marks(acct, stack); !same(got,
		runsapi.DriftedResource{Address: "b.one", DriftedAt: t1, Run: first.ID}) ||
		drifted(stack)[stack] != second.ID {
		t.Errorf("after an apply changed c.one: marks %+v, drift %v", got, drifted(stack))
	}
	inTx(func(ctx context.Context) error {
		if err := s.ClearDrifted(ctx, second, []string{"b.one"}); err != nil {
			return err
		}
		// A stack that is not drifted has nothing to clear.
		return s.ClearDrifted(ctx, second, []string{"b.one"})
	})
	if got := marks(acct, stack); len(got) != 0 || len(drifted(stack)) != 0 {
		t.Errorf("after an apply changed the last mark: marks %+v, drift %v", got, drifted(stack))
	}
	if got := marks(acct, beside); len(got) != 1 || drifted(beside)[beside] != neighbour.ID {
		t.Errorf("the stack beside it: marks %+v, drift %v", got, drifted(beside))
	}

	// A detection that found none clears a drifted stack.
	inTx(func(ctx context.Context) error {
		if err := s.ReplaceDrift(ctx, first, []string{"a.one", "b.one"}, t1); err != nil {
			return err
		}
		return s.ReplaceDrift(ctx, second, nil, t2)
	})
	if got := marks(acct, stack); len(got) != 0 || len(drifted(stack)) != 0 {
		t.Errorf("after a detection found none: marks %+v, drift %v", got, drifted(stack))
	}

	inTx(func(ctx context.Context) error {
		return s.ReplaceDrift(ctx, first, []string{"a.one", "b.one"}, t1)
	})
	inTx(func(ctx context.Context) error { return s.DeleteStack(ctx, acct, stack) })
	for _, table := range driftTables {
		// The stack beside it keeps its one row.
		if n := count(t, db, table, acct); n != 1 {
			t.Errorf("%d rows of %s after the stack's delete, want 1", n, table)
		}
	}
	for {
		done, err := s.Purge(ctx, acct, 10)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
	}
	for _, table := range driftTables {
		if n, m := count(t, db, table, acct), count(t, db, table, other); n != 0 || m != 1 {
			t.Errorf("%s after the purge: %d rows, another account's %d, want 0 and 1", table, n, m)
		}
	}

	db.Close()
	if err := s.ReplaceDrift(context.Background(), first, []string{"a.one"}, t1); err == nil {
		t.Error("ReplaceDrift on a closed pool succeeded")
	}
	if err := s.ReplaceDrift(context.Background(), first, nil, t1); err == nil {
		t.Error("ReplaceDrift of none on a closed pool succeeded")
	}
	if err := s.ClearDrifted(context.Background(), first, []string{"a.one"}); err == nil {
		t.Error("ClearDrifted on a closed pool succeeded")
	}
	if _, err := s.Drifted(context.Background(), acct, []kernel.ULID{stack}); err == nil {
		t.Error("Drifted on a closed pool succeeded")
	}
	if _, err := s.DriftedResources(context.Background(), acct, stack); err == nil {
		t.Error("DriftedResources on a closed pool succeeded")
	}
}
