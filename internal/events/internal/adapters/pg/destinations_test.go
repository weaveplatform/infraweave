package pg_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/destinations"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/shipping"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

func collectorOf(account kernel.AccountID, at time.Time) destinations.Destination {
	return destinations.Destination{
		ID: kernel.NewULID(), Account: account, Endpoint: "https://otel.example.com", BatchSize: 100, CreatedAt: at, StateChangedAt: at, Version: 1,
		HeaderNames: []string{"x-key"}, Headers: []webhooks.Header{{Name: "x-key", Value: *value("header-secret")}},
	}
}

func TestAccDestinations(t *testing.T) {
	f := open(t)
	f.store = pg.New(f.pool, keyring(t, f.pool))
	account := kernel.NewAccountID()
	second, first := collectorOf(account, then.Add(time.Second)), collectorOf(account, then)
	first.Headers, first.HeaderNames = nil, []string{}
	f.do(t, func(ctx context.Context) error {
		return errors.Join(f.store.CreateDestination(ctx, second), f.store.CreateDestination(ctx, first), f.store.CreateDestination(ctx, collectorOf(kernel.NewAccountID(), then)))
	})
	listed, err := f.store.Destinations(t.Context(), account)
	if err != nil || len(listed) != 2 || listed[0].ID != first.ID || listed[1].ID != second.ID || listed[1].Headers != nil ||
		!slices.Equal(listed[1].HeaderNames, second.HeaderNames) {
		t.Fatalf("listed %+v, %v", listed, err)
	}
	got, err := f.store.Destination(t.Context(), account, second.ID, webhooks.NoLock)
	if err != nil || len(got.Headers) != 1 || string(got.Headers[0].Value.Reveal()) != "header-secret" {
		t.Errorf("read %+v, %v", got, err)
	}
	for _, failed := range []*destinations.Failure{{Status: 401, Message: "no", At: then}, {Message: "nobody answered", At: then}, nil} {
		got.Paused, got.PauseError, got.Rejections, got.Version = destinations.SettingsRejected, failed, 2, got.Version+1
		got.Headers, got.HeaderNames, got.Endpoint = nil, []string{}, "https://other.example.com"
		f.do(t, func(ctx context.Context) error { return f.store.WriteDestination(ctx, got) })
		f.do(t, func(ctx context.Context) error {
			read, err := f.store.Destination(ctx, account, second.ID, webhooks.Update)
			if read.PauseError != nil {
				read.PauseError.At = read.PauseError.At.UTC()
			}
			if err == nil &&
				(!reflect.DeepEqual(read.PauseError, failed) || read.Paused != got.Paused || read.Rejections != 2 || read.Version != got.Version || read.Endpoint != got.Endpoint) {
				t.Errorf("read %+v after %+v was written", read, got)
			}
			return err
		})
	}
	f.do(t, func(ctx context.Context) error { return f.store.Delivered(ctx, account, second.ID, then) })
	if got, err = f.store.Destination(
		t.Context(),
		account,
		second.ID,
		webhooks.NoLock,
	); err != nil || got.Rejections != 0 || got.DeliveredAt == nil ||
		!got.DeliveredAt.Equal(then) {
		t.Errorf("read %+v after a delivery, %v", got, err)
	}
	if _, err := f.store.Destination(t.Context(), kernel.NewAccountID(), second.ID, webhooks.NoLock); !errors.Is(err, destinations.ErrNotFound) {
		t.Errorf("another account reads it: %v", err)
	}
}

// A destination that is held gets nothing and keeps its place.
func TestAccAHeldDestinationKeepsItsPlace(t *testing.T) {
	f := open(t)
	f.store = pg.New(f.pool, keyring(t, f.pool))
	d := collectorOf(kernel.NewAccountID(), then)
	l := shipping.Line{Account: d.Account, Receiver: d.ID, Kind: shipping.ToDestination}
	f.do(t, func(ctx context.Context) error {
		return errors.Join(f.store.CreateDestination(ctx, d), f.store.StartLine(ctx, l))
	})
	f.audit(t, audited(d.Account, "first", then))
	// A run's state change is nothing a destination waits for.
	f.exec(t, `INSERT INTO audit_run_state_changes (account_id, id, payload, created_at) VALUES ($1, $2, '{}', now())`, d.Account, kernel.NewULID())
	if got := f.due(t, then); !slices.Equal(got, []shipping.Line{l}) {
		t.Errorf("due %+v", got)
	}
	f.do(t, func(ctx context.Context) error { return f.store.HoldLine(ctx, l, true) })
	if _, ok, err := f.store.Cursor(t.Context(), l); ok || err != nil || len(f.due(t, then)) != 0 {
		t.Errorf("a held destination has a cursor: %t, %v", ok, err)
	}
	f.do(t, func(ctx context.Context) error { return f.store.HoldLine(ctx, l, false) })
	if got, _ := f.waiting(t, l, false, 10); !slices.Equal(got, []string{"first"}) {
		t.Errorf("waiting %v", got)
	}
	f.do(t, func(ctx context.Context) error {
		c, _, err := f.store.Cursor(ctx, l)
		if err != nil {
			return err
		}
		_, err = f.store.Advance(ctx, l, c.Position, c.Position+1000)
		return err
	})
	if n := f.count(t, `SELECT count(*) FROM audit_run_state_changes`); n != 1 {
		t.Errorf("a destination's delivery leaves %d run state changes", n)
	}
	f.do(t, func(ctx context.Context) error { return f.store.DeleteDestination(ctx, d.Account, d.ID) })
	if n := f.count(t, `SELECT (SELECT count(*) FROM audit_trail_destinations) + (SELECT count(*) FROM audit_ship_cursors)`); n != 0 {
		t.Errorf("a deleted destination leaves %d rows", n)
	}
}

func TestAccDestinationStoreFailures(t *testing.T) {
	f := open(t)
	f.store = pg.New(f.pool, keyring(t, f.pool))
	ctx, d := t.Context(), collectorOf(kernel.NewAccountID(), then)
	l := shipping.Line{Account: d.Account, Receiver: d.ID, Kind: shipping.ToDestination}
	for name, write := range map[string]func(context.Context) error{
		"create":    func(ctx context.Context) error { return f.store.CreateDestination(ctx, d) },
		"write":     func(ctx context.Context) error { return f.store.WriteDestination(ctx, d) },
		"delete":    func(ctx context.Context) error { return f.store.DeleteDestination(ctx, d.Account, d.ID) },
		"delivered": func(ctx context.Context) error { return f.store.Delivered(ctx, d.Account, d.ID, then) },
		"start":     func(ctx context.Context) error { return f.store.StartLine(ctx, l) },
		"hold":      func(ctx context.Context) error { return f.store.HoldLine(ctx, l, true) },
		"lock": func(ctx context.Context) error {
			_, err := f.store.Destination(ctx, d.Account, d.ID, webhooks.Update)
			return err
		},
	} {
		if err := write(ctx); !errors.Is(err, queue.ErrNoTransaction) {
			t.Errorf("%s outside a transaction: %v", name, err)
		}
	}
	f.do(t, func(ctx context.Context) error { return f.store.CreateDestination(ctx, d) })
	// Headers another key sealed, and headers that are none.
	f.exec(t, `UPDATE audit_trail_destinations SET headers_sealed = 'x'`)
	if _, err := f.store.Destination(ctx, d.Account, d.ID, webhooks.NoLock); err == nil {
		t.Error("reads headers it can't open")
	}
	f.pool.Close()
	if _, err := f.store.Destinations(ctx, d.Account); err == nil {
		t.Error("lists without a database")
	}
	if _, err := f.store.Destination(ctx, d.Account, d.ID, webhooks.NoLock); err == nil {
		t.Error("reads without a database")
	}
	if err := tx.Do(ctx, f.pool, tx.Options{}, func(context.Context) error { return nil }); err == nil {
		t.Error("the pool is open")
	}
}
