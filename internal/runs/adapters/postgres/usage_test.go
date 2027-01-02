package postgres_test

import (
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/adapters/postgres"
)

// TestAccSpent reads a run that queues before midnight, plans after it and
// finishes, beside one that is still planning, whose state has no end, and
// one of another account.
func TestAccSpent(t *testing.T) {
	db := pool(t)
	store := postgres.New(db, nil)
	acct, other := kernel.NewAccountID(), kernel.NewAccountID()
	stack, module, workers := kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	midnight := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	type step struct {
		state kernel.RunState
		at    time.Duration
	}
	add := func(acct kernel.AccountID, typ kernel.RunType, stack, module, pool *kernel.ULID, steps ...step) kernel.ULID {
		t.Helper()
		id := kernel.NewULID()
		if _, err := db.Exec(t.Context(), `INSERT INTO runs (account_id, id, stack_id, module_id, module,
				worker_pool_id, type, state, commit, triggered_by)
			VALUES ($1, $2, $3, $4, CASE WHEN $4::uuid IS NULL THEN NULL
				ELSE '{"name":"Network","slug":"terraform-aws-network"}'::jsonb END, $5, $6, 'QUEUED', '{"hash":"abc"}', 'alice')`,
			acct, id, stack, module, pool, typ); err != nil {
			t.Fatal(err)
		}
		for i, s := range steps {
			if _, err := db.Exec(t.Context(), `INSERT INTO run_state_transitions
				(account_id, run_id, sequence, state, timestamp, terminal) VALUES ($1, $2, $3, $4, $5, $6)`,
				acct, id, 2*i+1, s.state, midnight.Add(s.at), s.state.Terminal()); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	over := add(acct, kernel.RunTypeTracked, &stack, nil, &workers,
		step{kernel.RunStateQueued, -time.Minute}, step{kernel.RunStatePlanning, 2 * time.Minute},
		step{kernel.RunStateFinished, 2*time.Minute + 1500*time.Millisecond})
	tested := add(acct, kernel.RunTypeTesting, nil, &module, nil,
		step{kernel.RunStatePlanning, time.Hour}, step{kernel.RunStateApplying, time.Hour + time.Second})
	add(other, kernel.RunTypeTracked, &stack, nil, nil,
		step{kernel.RunStatePlanning, 0}, step{kernel.RunStateFinished, time.Hour})

	day := func(from, to time.Duration) map[kernel.RunState]time.Duration {
		t.Helper()
		got, err := store.Spent(t.Context(), acct, midnight.Add(from), midnight.Add(to))
		if err != nil {
			t.Fatal(err)
		}
		out := map[kernel.RunState]time.Duration{}
		for _, v := range got {
			if v.Private != (v.Type == kernel.RunTypeTracked) || !v.Day.Equal(v.Day.Truncate(24*time.Hour)) {
				t.Errorf("spent = %+v, want the tracked run alone private and a midnight", v)
			}
			out[v.State] += v.For
		}
		return out
	}
	if got := day(-24*time.Hour, 0); len(got) != 1 || got[kernel.RunStateQueued] != 3*time.Minute {
		t.Errorf("the day it queued = %v, want the whole 3 minutes", got)
	}
	if got := day(0, 24*time.Hour); len(got) != 1 || got[kernel.RunStatePlanning] != 2500*time.Millisecond {
		t.Errorf("the day they planned = %v, want 2.5 s of planning alone", got)
	}

	rows, err := store.RunsSpent(t.Context(), acct, midnight, midnight.Add(24*time.Hour))
	if err != nil || len(rows) != 2 {
		t.Fatalf("the runs = %+v, %v, want two", rows, err)
	}
	if r := rows[0]; r.Run != over || r.Stack == nil || *r.Stack != stack || r.Pool == nil || *r.Pool != workers ||
		r.Module != nil || r.For != 1500*time.Millisecond || !r.At.Equal(midnight.Add(2*time.Minute)) {
		t.Errorf("the stack's run = %+v", r)
	}
	if r := rows[1]; r.Run != tested || r.Module == nil || *r.Module != module || r.Stack != nil || r.Pool != nil ||
		r.Name != "Network" || r.Slug != "terraform-aws-network" || r.Type != kernel.RunTypeTesting {
		t.Errorf("the module's run = %+v", r)
	}

	db.Close()
	if _, err := store.Spent(t.Context(), acct, midnight, midnight); err == nil {
		t.Error("Spent read a closed database")
	}
	if _, err := store.RunsSpent(t.Context(), acct, midnight, midnight); err == nil {
		t.Error("RunsSpent read a closed database")
	}
}
