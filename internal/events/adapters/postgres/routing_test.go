package postgres_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/events/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/events/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

func keyring(t *testing.T, db *pgxpool.Pool) *crypt.Keyring {
	t.Helper()
	p, err := kek.NewLocal(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	k, err := crypt.Load(t.Context(), db, p)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

var errSeal = errors.New("keyring down")

type brokenSealer struct{}

func (brokenSealer) SealColumn(context.Context, crypt.Column, []string, []byte) ([]byte, error) {
	return nil, errSeal
}

func (brokenSealer) OpenColumn(context.Context, crypt.Column, []string, []byte) (crypt.Value, error) {
	return crypt.Value{}, errSeal
}

// routed is a store holding one enqueued delivery of a policy's rule.
func routed(t *testing.T) (*fixture, *postgres.Store, port.Delivery) {
	t.Helper()
	f := open(t)
	store := postgres.New(f.pool, keyring(t, f.pool))
	d := port.Delivery{
		Key:    port.Key{Account: f.event.Account, EventID: f.event.ID, Sink: "inbox", Target: "inbox"},
		Policy: kernel.NewULID(), Rule: json.RawMessage(`{"title":"rule"}`), CreatedAt: then,
	}
	if err := f.atomic(t, func(ctx context.Context) error {
		fresh, err := store.Route(ctx, f.event, then)
		if err != nil || !fresh {
			t.Errorf("the event's first route = %v, %v", fresh, err)
		}
		if _, err := store.Insert(ctx, d); err != nil {
			return err
		}
		return store.Keep(ctx, port.Occurrence{Event: f.event, Input: json.RawMessage(`{"input":1}`)}, []port.Delivery{d})
	}); err != nil {
		t.Fatal(err)
	}
	return f, store, d
}

func TestAccADeliveryCarriesItsEventAndRule(t *testing.T) {
	f, store, d := routed(t)
	m, found, err := store.Message(t.Context(), d.Key)
	if err != nil || !found {
		t.Fatalf("the delivery = %v, %v", found, err)
	}
	if m.Event.ID != f.event.ID || string(m.Input) != `{"input":1}` || string(m.Rule) != `{"title":"rule"}` || m.Policy != d.Policy {
		t.Errorf("the delivery is %+v", m)
	}
	other := d.Key
	other.Target = "other"
	if _, found, err := store.Message(t.Context(), other); found || err != nil {
		t.Errorf("a delivery nobody made = %v, %v", found, err)
	}
}

// The seal names the event, so one event's text can't be passed off as
// another's.
func TestAccARoutedEventOpensOnlyAsItself(t *testing.T) {
	f, store, d := routed(t)
	moved := kernel.NewULID()
	f.exec(t, `UPDATE routed_events SET event_id = $1`, moved)
	f.exec(t, `UPDATE event_deliveries SET event_id = $1`, moved)
	d.EventID = moved
	if m, found, err := store.Message(t.Context(), d.Key); err == nil || found {
		t.Errorf("another event's seal opened as %+v", m)
	}
}

func TestAccRoutingReportsAKeyringOrDatabaseThatFails(t *testing.T) {
	f, store, d := routed(t)
	occurrence := port.Occurrence{Event: f.event}
	broken := postgres.New(f.pool, brokenSealer{})
	if err := broken.Keep(t.Context(), occurrence, nil); !errors.Is(err, errSeal) {
		t.Errorf("keep without a keyring: %v", err)
	}
	if _, _, err := broken.Message(t.Context(), d.Key); !errors.Is(err, errSeal) {
		t.Errorf("read without a keyring: %v", err)
	}
	account := kernel.NewAccountID()
	for name, call := range map[string]func(context.Context) error{
		"route": func(ctx context.Context) error { _, err := store.Route(ctx, f.event, then); return err },
		"settle": func(ctx context.Context) error {
			_, err := store.Settle(ctx, d.Key, port.Delivered, "", then)
			return err
		},
		"hold": func(ctx context.Context) error { _, err := store.Hold(ctx, account); return err },
		"keep": func(ctx context.Context) error { return store.Keep(ctx, occurrence, nil) },
		"save": func(ctx context.Context) error { return store.Save(ctx, account, port.Assessment{}) },
		"read": func(ctx context.Context) error { _, _, err := store.Message(ctx, d.Key); return err },
	} {
		err := f.atomic(t, func(ctx context.Context) error {
			if _, err := tx.Q(ctx, f.pool).Exec(ctx, `SELECT pg_terminate_backend(pg_backend_pid())`); err == nil {
				t.Error("the connection survived its termination")
			}
			return call(ctx)
		})
		if err == nil {
			t.Errorf("%s succeeded on a lost connection", name)
		}
	}
}

func TestUnitRoutingWritesNeedATransaction(t *testing.T) {
	store := postgres.New(nil, nil)
	_, route := store.Route(t.Context(), outbox.Event{}, then)
	_, settle := store.Settle(t.Context(), port.Key{}, port.Delivered, "", then)
	_, hold := store.Hold(t.Context(), kernel.AccountID{})
	for _, err := range []error{route, settle, hold} {
		if !errors.Is(err, queue.ErrNoTransaction) {
			t.Errorf("outside a transaction: %v", err)
		}
	}
}
