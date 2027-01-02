package pg_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/shipping"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// trailed is an account whose audit webhook takes runs and ships from now on.
func trailed(t *testing.T) (*fixture, webhooks.Webhook, shipping.Line) {
	t.Helper()
	f := open(t)
	f.store = pg.New(f.pool, keyring(t, f.pool))
	w := webhooks.Webhook{
		ID: kernel.NewULID(), Account: kernel.NewAccountID(), Endpoint: "https://hooks.example.com", Enabled: true, Audit: true, Runs: true,
		Labels: []string{}, Headers: []string{}, CreatedAt: then, UpdatedAt: then, Version: 1,
	}
	f.audit(t, audited(w.Account, "before", then))
	f.do(t, func(ctx context.Context) error {
		return errors.Join(f.store.CreateWebhook(ctx, w, value("signing-secret")), f.store.StartAudit(ctx, w))
	})
	return f, w, shipping.Line{Account: w.Account, Receiver: w.ID, Kind: shipping.ToWebhook}
}

func (f *fixture) do(t *testing.T, run func(context.Context) error) {
	t.Helper()
	if err := f.atomic(t, run); err != nil {
		t.Fatal(err)
	}
}

// waiting are the actions after l's cursor, with "run" for a run's state
// change.
func (f *fixture) waiting(t *testing.T, l shipping.Line, runs bool, limit int) ([]string, []shipping.Item) {
	t.Helper()
	f.do(t, func(ctx context.Context) error { return f.store.Place(ctx, l.Account) })
	c, ok, err := f.store.Cursor(t.Context(), l)
	if err != nil || !ok {
		t.Fatalf("cursor %+v, %t, %v", c, ok, err)
	}
	items, err := f.store.Items(t.Context(), l.Account, c.Position, runs, limit)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, item := range items {
		if item.Entry == nil {
			out = append(out, "run")
		} else {
			out = append(out, item.Entry.Action)
		}
	}
	return out, items
}

func (f *fixture) due(t *testing.T, now time.Time) []shipping.Line {
	t.Helper()
	out, err := f.store.Due(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAccAnAuditTrailShipsFromItsCursor(t *testing.T) {
	f, w, l := trailed(t)
	if got := f.due(t, then); len(got) != 0 {
		t.Errorf("a new webhook is due for %+v", got)
	}
	change := shipping.Item{ID: kernel.NewULID(), At: then.Add(2 * time.Second), Run: json.RawMessage(`{"state": "READY"}`)}
	f.audit(t, audited(w.Account, "third", then.Add(3*time.Second)), audited(w.Account, "first", then.Add(time.Second)), audited(kernel.NewAccountID(), "other", then))
	for range 2 {
		if err := f.store.KeepRun(t.Context(), w.Account, change); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.due(t, then); !slices.Equal(got, []shipping.Line{l}) {
		t.Errorf("due %+v", got)
	}
	got, items := f.waiting(t, l, true, 10)
	if !slices.Equal(got, []string{"first", "run", "third"}) || items[1].ID != change.ID || string(items[1].Run) != `{"state": "READY"}` || !items[1].At.Equal(change.At) {
		t.Fatalf("waiting %v: %+v", got, items)
	}
	if got, _ := f.waiting(t, l, true, 2); !slices.Equal(got, []string{"first", "run"}) {
		t.Errorf("the next two are %v", got)
	}
	if got, _ := f.waiting(t, l, false, 10); !slices.Equal(got, []string{"first", "third"}) {
		t.Errorf("without runs %v", got)
	}
	var moved, stale bool
	f.do(t, func(ctx context.Context) error {
		c, _, err := f.store.Cursor(ctx, l)
		if err != nil {
			return err
		}
		if _, err := f.store.Defer(ctx, l, c.Position, 3, then.Add(time.Minute)); err != nil {
			return err
		}
		return nil
	})
	if c, _, err := f.store.Cursor(t.Context(), l); err != nil || c.Attempts != 3 || !c.RetryAt.Equal(then.Add(time.Minute)) {
		t.Errorf("deferred to %+v, %v", c, err)
	}
	if early, late := f.due(t, then), f.due(t, then.Add(time.Minute)); len(early) != 0 || len(late) != 1 {
		t.Errorf("due %d before its wait ends and %d after", len(early), len(late))
	}
	f.do(t, func(ctx context.Context) error {
		c, _, err := f.store.Cursor(ctx, l)
		if err != nil {
			return err
		}
		if moved, err = f.store.Advance(ctx, l, c.Position, items[1].Position); err != nil {
			return err
		}
		stale, err = f.store.Advance(ctx, l, c.Position, items[2].Position)
		return err
	})
	if got, _ := f.waiting(t, l, true, 10); !moved || stale || !slices.Equal(got, []string{"third"}) {
		t.Errorf("moved %t, then %t; waiting %v", moved, stale, got)
	}
	if n := f.count(t, `SELECT count(*) FROM audit_run_state_changes`); n != 0 {
		t.Errorf("%d shipped run state changes are kept", n)
	}
}

// An entry that commits after a later one shipped still ships.
func TestAccAnEntryThatCommitsLateIsNotPassedOver(t *testing.T) {
	f, w, l := trailed(t)
	slow, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := slow.Exec(t.Context(), `
INSERT INTO audit_trail_entries (account_id, id, actor_username, action, event_type, affected_type, affected_id, created_at)
VALUES ($1, $2, 'oidc::alice', 'early', 'UPDATE', 'STACK', 's', $3)`, w.Account, kernel.NewULID(), then.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	f.audit(t, audited(w.Account, "late", then.Add(2*time.Second)))
	got, items := f.waiting(t, l, true, 10)
	if !slices.Equal(got, []string{"late"}) {
		t.Fatalf("waiting %v", got)
	}
	f.do(t, func(ctx context.Context) error {
		c, _, err := f.store.Cursor(ctx, l)
		if err != nil {
			return err
		}
		_, err = f.store.Advance(ctx, l, c.Position, items[0].Position)
		return err
	})
	if err := slow.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.waiting(t, l, true, 10); !slices.Equal(got, []string{"early"}) {
		t.Errorf("waiting %v", got)
	}
}

func TestAccAnAuditWebhookIsKeptApart(t *testing.T) {
	f, w, l := trailed(t)
	got, err := f.store.AuditWebhook(t.Context(), w.Account, webhooks.NoLock)
	if err != nil || got.ID != w.ID || !got.Audit || !got.Runs || !got.Space.IsZero() {
		t.Errorf("read %+v, %v", got, err)
	}
	if n, err := f.store.CountNamedWebhooks(t.Context(), w.Account); err != nil || n != 0 {
		t.Errorf("counted %d named webhooks, %v", n, err)
	}
	ep, err := f.store.AuditEndpoint(t.Context(), w.Account)
	if err != nil || ep.ID != w.ID || !ep.Runs || string(ep.Secret.Reveal()) != "signing-secret" {
		t.Errorf("read the endpoint %+v, %v", ep, err)
	}
	change := shipping.Item{ID: kernel.NewULID(), At: then, Run: json.RawMessage(`{}`)}
	if wants, err := f.store.WantsRuns(t.Context(), w.Account); err != nil || !wants {
		t.Errorf("wants runs %t, %v", wants, err)
	}
	if err := f.store.KeepRun(t.Context(), w.Account, change); err != nil {
		t.Fatal(err)
	}
	// A webhook that no longer takes runs forgets those that waited, and the
	// attempts that failed at its former settings.
	f.do(t, func(ctx context.Context) error {
		locked, err := f.store.AuditWebhook(ctx, w.Account, webhooks.Update)
		if err != nil {
			return err
		}
		c, _, err := f.store.Cursor(ctx, l)
		if err != nil {
			return err
		}
		if _, err := f.store.Defer(ctx, l, c.Position, 2, then.Add(time.Hour)); err != nil {
			return err
		}
		locked.Runs, locked.Endpoint = false, "https://other.example.com"
		return errors.Join(f.store.WriteWebhook(ctx, locked, nil), f.store.RetryAudit(ctx, locked))
	})
	if c, _, err := f.store.Cursor(t.Context(), l); err != nil || c.Attempts != 0 || !c.RetryAt.IsZero() {
		t.Errorf("the cursor is %+v, %v", c, err)
	}
	if err := f.store.KeepRun(t.Context(), w.Account, change); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT count(*) FROM audit_run_state_changes`); n != 0 {
		t.Errorf("%d run state changes are kept", n)
	}
	f.do(t, func(ctx context.Context) error {
		return errors.Join(f.store.StopAudit(ctx, w), f.store.DeleteWebhook(ctx, w.Account, w.ID))
	})
	if _, ok, err := f.store.Cursor(t.Context(), l); ok || err != nil {
		t.Errorf("a deleted webhook has a cursor: %t, %v", ok, err)
	}
	if _, err := f.store.AuditWebhook(t.Context(), w.Account, webhooks.NoLock); !errors.Is(err, webhooks.ErrNotFound) {
		t.Errorf("a deleted webhook reads %v", err)
	}
}

func TestAccShippingStoreFailures(t *testing.T) {
	f, w, l := trailed(t)
	ctx := t.Context()
	writes := map[string]func(context.Context) error{
		"place":   func(ctx context.Context) error { return f.store.Place(ctx, w.Account) },
		"advance": func(ctx context.Context) error { _, err := f.store.Advance(ctx, l, 0, 1); return err },
		"defer":   func(ctx context.Context) error { _, err := f.store.Defer(ctx, l, 0, 1, then); return err },
		"lock": func(ctx context.Context) error {
			_, err := f.store.AuditWebhook(ctx, w.Account, webhooks.Update)
			return err
		},
		"start": func(ctx context.Context) error { return f.store.StartAudit(ctx, w) },
		"stop":  func(ctx context.Context) error { return f.store.StopAudit(ctx, w) },
		"retry": func(ctx context.Context) error { return f.store.RetryAudit(ctx, w) },
	}
	for name, write := range writes {
		if err := write(ctx); !errors.Is(err, queue.ErrNoTransaction) {
			t.Errorf("%s outside a transaction: %v", name, err)
		}
		if err := tx.Do(ctx, f.pool, tx.Options{}, func(ctx context.Context) error {
			if _, err := tx.Q(ctx, f.pool).Exec(ctx, `SET LOCAL statement_timeout = 0; SELECT 1/0`); err == nil {
				t.Error("the transaction did not fail")
			}
			return write(ctx)
		}); err == nil {
			t.Errorf("%s in a failed transaction succeeds", name)
		}
	}
	f.pool.Close()
	for name, read := range map[string]func() error{
		"due":    func() error { _, err := f.store.Due(ctx, then); return err },
		"cursor": func() error { _, _, err := f.store.Cursor(ctx, l); return err },
		"items":  func() error { _, err := f.store.Items(ctx, w.Account, 0, true, 1); return err },
		"wants":  func() error { _, err := f.store.WantsRuns(ctx, w.Account); return err },
		"keep":   func() error { return f.store.KeepRun(ctx, w.Account, shipping.Item{Run: json.RawMessage(`{}`)}) },
	} {
		if err := read(); err == nil {
			t.Errorf("%s succeeds without a database", name)
		}
	}
}
