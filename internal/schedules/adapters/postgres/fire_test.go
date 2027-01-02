package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/schedules/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/schedules/core/schedule"
)

// TestAccFiringStore checks the firing reads and writes: Due locks the
// due rows earliest first and another transaction passes over them;
// Advance moves each row, to null for a fired timestamp; Firing opens a
// run's variables; Fired records the fire time and moves the next one
// only when asked; and a write clears the fire time.
func TestAccFiringStore(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	s := postgres.New(db, keyring(t, db))
	acct, stack := kernel.NewAccountID(), kernel.NewULID()
	now := time.Now().UTC().Truncate(time.Second)
	mk := func(next time.Time, env []runsapi.Variable) schedule.Schedule {
		sc := schedule.Schedule{
			Account: acct, ID: kernel.NewULID(), Stack: stack, Kind: schedule.Run,
			Cron: []string{"* * * * *"}, Timezone: "UTC", NextFire: &next, CreatedAt: now, UpdatedAt: now,
			Version: 1,
		}
		if env != nil {
			sc.RuntimeConfig, sc.Environment = json.RawMessage(`{}`), env
		}
		if err := s.Create(ctx, sc); err != nil {
			t.Fatal(err)
		}
		return sc
	}
	early := mk(now.Add(-time.Hour), []runsapi.Variable{{Name: "A", Value: "secret"}})
	late := mk(now.Add(-time.Minute), nil)
	mk(now.Add(time.Hour), nil)

	locked := make(chan struct{})
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		_ = tx.Do(ctx, db, tx.Options{}, func(ctx context.Context) error {
			due, err := s.Due(ctx, now, 1)
			if err != nil || len(due) != 1 || due[0].ID != early.ID || due[0].Environment != nil {
				t.Errorf("due = %+v, %v", due, err)
			}
			close(locked)
			<-release
			return nil
		})
	})
	<-locked
	err := tx.Do(ctx, db, tx.Options{}, func(ctx context.Context) error {
		due, err := s.Due(ctx, now, 10)
		if err != nil || len(due) != 1 || due[0].ID != late.ID {
			t.Errorf("past a locked row: %+v, %v", due, err)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	wg.Wait()

	next := now.Add(time.Minute)
	if err := s.Advance(ctx, []schedule.Next{{Account: acct, ID: early.ID, At: &next}, {Account: acct, ID: late.ID}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, acct, early.ID, false); !got.NextFire.Equal(next) {
		t.Errorf("advanced to %v", got.NextFire)
	}
	if got, _ := s.Get(ctx, acct, late.ID, false); got.NextFire != nil {
		t.Errorf("a fired timestamp moves to %v", got.NextFire)
	}

	err = tx.Do(ctx, db, tx.Options{}, func(ctx context.Context) error {
		got, err := s.Firing(ctx, acct, early.ID)
		if err != nil || len(got.Environment) != 1 || got.Environment[0] != (runsapi.Variable{Name: "A", Value: "secret"}) {
			t.Errorf("firing = %+v, %v", got, err)
		}
		if got, err := s.Firing(ctx, acct, late.ID); err != nil || got.Environment != nil {
			t.Errorf("firing without variables = %+v, %v", got, err)
		}
		_, err = s.Firing(ctx, kernel.NewAccountID(), early.ID)
		if !errors.Is(err, schedule.ErrNotFound) {
			t.Errorf("another account's firing = %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	fired := now.Add(-time.Hour)
	if err := s.Fired(ctx, acct, early.ID, fired, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, acct, early.ID, false); !got.FiredAt.Equal(fired) || !got.NextFire.Equal(next) {
		t.Errorf("fired %+v", got)
	}
	later := now.Add(15 * time.Minute)
	if err := s.Fired(ctx, acct, late.ID, fired, &later); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, acct, late.ID, false); !got.NextFire.Equal(later) {
		t.Errorf("postponed to %v", got.NextFire)
	}
	early.Version = 2
	if err := s.Write(ctx, early, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, acct, early.ID, false); got.FiredAt != nil {
		t.Errorf("a write keeps fired at %v", got.FiredAt)
	}
}

// TestAccFiringStoreFails checks that each firing statement on a closed
// pool reports itself, and that a sealed environment that does not open
// fails Firing.
func TestAccFiringStoreFails(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	keys := keyring(t, db)
	acct, id := kernel.NewAccountID(), kernel.NewULID()
	now := time.Now().UTC()
	sc := schedule.Schedule{
		Account: acct, ID: id, Stack: kernel.NewULID(), Kind: schedule.Run, Timestamp: &now, NextFire: &now,
		RuntimeConfig: json.RawMessage(`{}`), Environment: []runsapi.Variable{{Name: "A", Value: "b"}},
		CreatedAt: now, UpdatedAt: now, Version: 1,
	}
	if err := postgres.New(db, keys).Create(ctx, sc); err != nil {
		t.Fatal(err)
	}
	if _, err := postgres.New(db, failing{}).Firing(ctx, acct, id); !errors.Is(err, errSeal) {
		t.Errorf("firing with no key = %v", err)
	}
	closed := pool(t)
	closed.Close()
	s := postgres.New(closed, keys)
	if _, err := s.Due(ctx, now, 1); err == nil {
		t.Error("due on a closed pool")
	}
	if err := s.Advance(ctx, []schedule.Next{{Account: acct, ID: id}}); err == nil {
		t.Error("advance on a closed pool")
	}
	if _, err := s.Firing(ctx, acct, id); err == nil {
		t.Error("firing on a closed pool")
	}
	if err := s.Fired(ctx, acct, id, now, nil); err == nil {
		t.Error("fired on a closed pool")
	}
}

// TestAccConcurrentTickers runs two scheduler replicas' tickers over one
// database at once, each ticking several times: every due schedule
// enqueues exactly one fire job, keyed by its ID and fire time, and moves
// on; a row found due again at the same fire time, as after a crash
// between the enqueue and a ticker's commit, enqueues no second job.
func TestAccConcurrentTickers(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	s := postgres.New(db, keyring(t, db))
	acct := kernel.NewAccountID()
	now := time.Now().UTC().Truncate(time.Second)
	const schedules = 2*cron.Batch + 30
	for i := range schedules {
		due := now.Add(-time.Duration(i+1) * time.Minute)
		sc := schedule.Schedule{
			Account: acct, ID: kernel.NewULID(), Stack: kernel.NewULID(), Kind: schedule.Task, Command: "make",
			NextFire: &due, CreatedAt: now, UpdatedAt: now, Version: 1,
		}
		if i%2 == 0 {
			sc.Cron, sc.Timezone = []string{"*/5 * * * *"}, "Europe/London"
		} else {
			sc.Timestamp = &due
		}
		if err := s.Create(ctx, sc); err != nil {
			t.Fatal(err)
		}
	}
	svc := schedule.New(schedule.Deps{Store: s, DB: db, Jobs: queue.New(db), Now: func() time.Time { return now }})
	log := slog.New(slog.DiscardHandler)
	var wg sync.WaitGroup
	for range 2 {
		ticker := cron.NewTicker(db, time.Second, log, svc.Source())
		for range 3 {
			wg.Go(func() {
				if err := ticker.Tick(ctx); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	count := func() (jobs, keys int) {
		t.Helper()
		if err := db.QueryRow(ctx, `SELECT count(*), count(DISTINCT unique_key) FROM jobs
			WHERE kind = $1 AND account_id = $2`, schedule.FireKind.Name, acct).Scan(&jobs, &keys); err != nil {
			t.Fatal(err)
		}
		return jobs, keys
	}
	if jobs, keys := count(); jobs != schedules || keys != schedules {
		t.Fatalf("%d fire jobs under %d keys, want %d", jobs, keys, schedules)
	}
	var due, cronNext int
	if err := db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE next_fire_at <= $1),
		count(*) FILTER (WHERE next_fire_at > $1 AND cron_schedule IS NOT NULL)
		FROM scheduled_jobs`, now).Scan(&due, &cronNext); err != nil {
		t.Fatal(err)
	}
	if due != 0 || cronNext != schedules/2 {
		t.Errorf("%d still due, %d cron schedules moved on", due, cronNext)
	}

	if _, err := db.Exec(ctx, `UPDATE scheduled_jobs SET next_fire_at = timestamp_schedule
		WHERE timestamp_schedule IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	if err := cron.NewTicker(db, time.Second, log, svc.Source()).Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if jobs, _ := count(); jobs != schedules {
		t.Errorf("a fire time found due again enqueued again: %d jobs", jobs)
	}
}
