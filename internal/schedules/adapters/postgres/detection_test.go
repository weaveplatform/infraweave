package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/schedules/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/schedules/core/schedule"
)

// TestAccDetections writes, reads, replaces, fires and deletes drift
// detection configurations: one per stack, a replace clearing the fire
// time it acted on, the due ones locked earliest first and advanced, a
// fire recording its run and a reconciliation replacing it, and a stack's
// delete and an account's purge removing its own alone.
func TestAccDetections(t *testing.T) {
	ctx := t.Context()
	db := pool(t)
	s := postgres.New(db, keyring(t, db))
	acct, other := kernel.NewAccountID(), kernel.NewAccountID()
	web, api, far := kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	now := time.Now().UTC().Truncate(time.Microsecond)
	d := schedule.Detection{
		Account: acct, Stack: web, Cron: []string{"*/5 * * * *", "0 2 * * *"}, Timezone: "Europe/Riga",
		Reconcile: true, NextFire: at(100), CreatedAt: now, UpdatedAt: now, Version: 1,
	}
	if err := s.CreateDetection(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateDetection(ctx, d); !errors.Is(err, schedule.ErrDetectionExists) {
		t.Errorf("a second create = %v", err)
	}
	for _, x := range []schedule.Detection{
		{
			Account: acct, Stack: api, Cron: []string{"* * * * *"}, Timezone: "UTC", IgnoreState: true, NextFire: at(50),
			CreatedAt: now, UpdatedAt: now, Version: 1,
		},
		{
			Account: other, Stack: far, Cron: []string{"* * * * *"}, Timezone: "UTC", NextFire: at(5_000),
			CreatedAt: now, UpdatedAt: now, Version: 1,
		},
	} {
		if err := s.CreateDetection(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.GetDetection(ctx, acct, web, false)
	if err != nil || len(got.Cron) != 2 || got.Timezone != "Europe/Riga" || !got.Reconcile || got.IgnoreState ||
		got.NextFire.Unix() != 100 || got.FiredAt != nil || got.Run != nil || !got.CreatedAt.Equal(now) ||
		got.Version != 1 {
		t.Errorf("get = %+v, %v", got, err)
	}
	if _, err := s.GetDetection(ctx, other, web, true); !errors.Is(err, schedule.ErrNotFound) {
		t.Errorf("another account's = %v", err)
	}
	of, err := s.DetectionsOf(ctx, acct, []kernel.ULID{web, api, far})
	if err != nil || len(of) != 2 || !of[api].IgnoreState {
		t.Errorf("of = %+v, %v", of, err)
	}
	run := kernel.NewULID()
	err = tx.Do(ctx, db, tx.Options{}, func(ctx context.Context) error {
		due, err := s.DueDetections(ctx, time.Unix(1_000, 0), 10)
		if err != nil {
			return err
		}
		if len(due) != 2 || due[0].Stack != api || due[1].Stack != web {
			t.Errorf("due = %+v", due)
		}
		if err := s.AdvanceDetections(ctx, []schedule.Next{
			{Account: acct, ID: api, At: at(2_000)}, {Account: acct, ID: web},
		}); err != nil {
			return err
		}
		return s.DetectionFired(ctx, acct, web, time.Unix(100, 0), &run)
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetDetection(ctx, acct, web, false)
	if got.NextFire != nil || got.FiredAt.Unix() != 100 || *got.Run != run {
		t.Errorf("fired = %+v", got)
	}
	if err := s.DetectionFired(ctx, acct, web, time.Unix(200, 0), nil); err != nil {
		t.Fatal(err)
	}
	reconcile := kernel.NewULID()
	if err := s.DetectionRun(ctx, acct, web, reconcile); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetDetection(ctx, acct, web, false)
	if got.FiredAt.Unix() != 200 || *got.Run != reconcile {
		t.Errorf("reconciled = %+v", got)
	}
	got.Cron, got.Reconcile, got.NextFire, got.Version = []string{"0 0 * * *"}, false, at(300), 2
	if err := s.WriteDetection(ctx, got); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetDetection(ctx, acct, web, false)
	if got.Cron[0] != "0 0 * * *" || got.Reconcile || got.FiredAt != nil || got.Version != 2 || *got.Run != reconcile {
		t.Errorf("written = %+v", got)
	}
	if _, err := db.Exec(ctx, `INSERT INTO drift_detection (account_id, stack_id, schedule, timezone)
		VALUES ($1, $2, '{}', 'UTC')`, acct, kernel.NewULID()); err == nil {
		t.Error("a configuration without a schedule was written")
	}
	if err := s.DeleteDetection(ctx, acct, web); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetDetection(ctx, acct, web, false); !errors.Is(err, schedule.ErrNotFound) {
		t.Errorf("deleted = %v", err)
	}
	if done, err := s.Purge(ctx, acct, 10); err != nil || done {
		t.Errorf("a purge with a configuration left: %t, %v", done, err)
	}
	if done, err := s.Purge(ctx, acct, 10); err != nil || !done {
		t.Errorf("a purge with nothing left: %t, %v", done, err)
	}
	if _, err := s.GetDetection(ctx, other, far, false); err != nil {
		t.Errorf("another account's purged: %v", err)
	}
}

// TestAccDetectionsUnavailable checks that every read and write on a
// closed pool fails, and not as a missing row or an existing one.
func TestAccDetectionsUnavailable(t *testing.T) {
	db := pool(t)
	s := postgres.New(db, keyring(t, db))
	db.Close()
	ctx := context.Background()
	acct, id := kernel.NewAccountID(), kernel.NewULID()
	d := schedule.Detection{Account: acct, Stack: id, Cron: []string{"* * * * *"}, Timezone: "UTC"}
	for name, err := range map[string]error{
		"CreateDetection": s.CreateDetection(ctx, d),
		"WriteDetection":  s.WriteDetection(ctx, d),
		"GetDetection":    func() error { _, err := s.GetDetection(ctx, acct, id, true); return err }(),
		"DeleteDetection": s.DeleteDetection(ctx, acct, id),
		"DetectionsOf":    func() error { _, err := s.DetectionsOf(ctx, acct, []kernel.ULID{id}); return err }(),
		"DueDetections":   func() error { _, err := s.DueDetections(ctx, time.Now(), 1); return err }(),
		"Advance":         s.AdvanceDetections(ctx, []schedule.Next{{Account: acct, ID: id}}),
		"Fired":           s.DetectionFired(ctx, acct, id, time.Now(), nil),
		"Run":             s.DetectionRun(ctx, acct, id, id),
	} {
		if err == nil || errors.Is(err, schedule.ErrNotFound) || errors.Is(err, schedule.ErrDetectionExists) {
			t.Errorf("%s on a closed pool = %v", name, err)
		}
	}
}
