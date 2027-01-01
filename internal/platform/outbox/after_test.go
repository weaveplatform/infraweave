package outbox_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

var finished = []outbox.Match{{Kind: "run.finished", Document: json.RawMessage(`{"state":"FINISHED"}`)}}

func (h *harness) placed(t *testing.T, account, id kernel.ULID) outbox.Place {
	t.Helper()
	var at outbox.Place
	eventually(t, "the event's place", func() bool {
		p, ok, err := h.o.Locate(t.Context(), account, id)
		if err != nil {
			t.Fatal(err)
		}
		at = p
		return ok
	})
	return at
}

// TestAccEventsAfterAPlace checks that a reader that goes on after a place gets
// an event whose change committed late, though its ID is lower than the
// place's, and only the account's events a match selects.
func TestAccEventsAfterAPlace(t *testing.T) {
	h := open(t)
	h.run()
	account := kernel.NewULID()
	if head, err := h.o.Head(t.Context(), account); err != nil || head != (outbox.Place{}) {
		t.Fatalf("the head of an account with no events is %+v, %v", head, err)
	}

	var late, early outbox.Event
	err := tx.Do(t.Context(), h.pool, tx.Options{}, func(ctx context.Context) error {
		var err error
		if late, err = h.o.Append(ctx, event(account)); err != nil {
			return err
		}
		early, err = h.appendIn(t, event(account), nil) //nolint:contextcheck // the second event commits in its own transaction, not the first's
		h.placed(t, account, early.ID)                  //nolint:contextcheck // as above
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if late.ID.String() >= early.ID.String() {
		t.Fatalf("the late event's ID %s is not below %s", late.ID, early.ID)
	}
	failed := event(account)
	failed.Document = json.RawMessage(`{"state":"FAILED"}`)
	lateAt := h.placed(t, account, late.ID)
	other, err := h.appendIn(t, failed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.appendIn(t, event(kernel.NewULID()), nil); err != nil {
		t.Fatal(err)
	}
	head := h.placed(t, account, other.ID)

	read, through, err := h.o.After(t.Context(), account, h.placed(t, account, early.ID), finished, 10)
	if err != nil || len(read) != 1 || read[0].ID != late.ID || read[0].Position != lateAt.Position || read[0].Space != "root" || through != head {
		t.Errorf("after the early event: %+v, through %+v, %v; want the late one, through %+v", read, through, err, head)
	}
	read, through, err = h.o.After(t.Context(), account, outbox.Place{}, finished, 1)
	if err != nil || len(read) != 1 || read[0].ID != early.ID || through.ID != early.ID || through.Position != read[0].Position {
		t.Errorf("the first event: %+v, through %+v, %v", read, through, err)
	}
	if read, through, err = h.o.After(t.Context(), account, head, finished, 10); err != nil || len(read) != 0 || through != head {
		t.Errorf("after the head: %+v, through %+v, %v", read, through, err)
	}
}

// TestAccEventsArePlacedInTheOrderTheyAppear checks that a reader misses no
// event whose fan-out commits after that of an event placed later.
func TestAccEventsArePlacedInTheOrderTheyAppear(t *testing.T) {
	h := open(t)
	h.exec(t, `CREATE FUNCTION wait_before_commit() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN PERFORM pg_sleep(1); RETURN NEW; END $$`)
	h.exec(t, `CREATE TRIGGER wait_before_commit AFTER UPDATE ON events
FOR EACH ROW WHEN (NEW.sequence = 99) EXECUTE FUNCTION wait_before_commit()`)
	h.run()
	account := kernel.NewULID()
	slow := event(account)
	slow.Sequence = 99
	first, err := h.appendIn(t, slow, nil)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the first fan-out to take its place", func() bool {
		return h.count(t, `SELECT count(*) FROM pg_stat_activity WHERE wait_event = 'PgSleep'`) == 1
	})
	second, err := h.appendIn(t, event(account), nil)
	if err != nil {
		t.Fatal(err)
	}
	var at outbox.Place
	var got []kernel.ULID
	eventually(t, "both events", func() bool {
		// Counted before the read: an event placed between the two would
		// otherwise end the wait unread.
		placed := h.count(t, `SELECT count(*) FROM events WHERE position IS NULL`) == 0
		read, through, err := h.o.After(t.Context(), account, at, finished, 10)
		if err != nil {
			t.Fatal(err)
		}
		at = through
		for _, e := range read {
			got = append(got, e.ID)
		}
		return placed && len(read) == 0
	})
	if want := []kernel.ULID{first.ID, second.ID}; !slices.Equal(got, want) {
		t.Errorf("read %v, want %v", got, want)
	}
}

// TestUnitEventsAfterUnreachable checks that each read reports an unreachable
// database as unavailable.
func TestUnitEventsAfterUnreachable(t *testing.T) {
	pool, err := pgxpool.New(t.Context(), "postgres://iw:iw@127.0.0.1:1/iw?connect_timeout=5")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	o := outbox.New(pool, queue.New(pool), kinds(t))
	account := kernel.NewULID()
	_, head := o.Head(t.Context(), account)
	_, _, locate := o.Locate(t.Context(), account, kernel.NewULID())
	_, _, after := o.After(t.Context(), account, outbox.Place{}, finished, 1)
	for name, err := range map[string]error{"Head": head, "Locate": locate, "After": after} {
		if !errors.Is(err, kernel.ErrUnavailable) {
			t.Errorf("%s: %v, want kernel.ErrUnavailable", name, err)
		}
	}
}
