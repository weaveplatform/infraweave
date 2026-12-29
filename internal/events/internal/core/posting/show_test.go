package posting_test

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

func TestUnitAButtonShowsAndHidesTheChanges(t *testing.T) {
	w, s := newWorld()
	w.card.State, w.card.Delta = kernel.RunStateUnconfirmed, &kernel.PlanDelta{Add: 1}
	account := kernel.NewAccountID()
	row := name(posting.Key{Account: account, Channel: "C1", Run: w.card.ID})
	for i, shown := range []bool{true, true, false} {
		if err := s.Show(t.Context(), account, "C1", "ts-9", w.card.ID, shown); err != nil {
			t.Fatal(err)
		}
		if got := w.rows[row]; got.Shown != shown || got.ID != "ts-9" {
			t.Errorf("press %d leaves %+v", i, got)
		}
	}
	// The second press finds the changes shown already.
	if len(w.sent) != 2 || w.sent[0].on != "ts-9" || w.sent[0].c.Run.Planned == w.sent[1].c.Run.Planned {
		t.Errorf("sent %+v", w.sent)
	}
	if err := s.Show(t.Context(), account, "C1", "ts-9", kernel.NewULID(), true); err == nil {
		t.Error("a run that is gone is shown")
	}
	w.fail, w.err = "edit", posting.ErrDeleted
	if err := s.Show(t.Context(), account, "C1", "ts-9", w.card.ID, true); err == nil {
		t.Error("a deleted message is shown")
	} else if skip, ok := errors.AsType[*port.Skip](err); !ok || skip.Reason == "" {
		t.Errorf("a deleted message = %v", err)
	}
}
