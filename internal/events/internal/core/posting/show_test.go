package posting_test

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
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

func TestUnitAPersonSeesTheRunAsItsMessageShowsIt(t *testing.T) {
	w, s := newWorld()
	w.card.State, w.card.Delta = kernel.RunStateUnconfirmed, &kernel.PlanDelta{Add: 1}
	account := kernel.NewAccountID()
	if err := s.Show(t.Context(), account, "C1", "ts-9", w.card.ID, true); err != nil {
		t.Fatal(err)
	}
	for channel, planned := range map[string]runmessage.Planned{"C1": runmessage.Shown, "C2": runmessage.Hidden} {
		c, err := s.Look(t.Context(), account, channel, w.card.ID)
		if err != nil || c.Run == nil || c.Run.State != string(kernel.RunStateUnconfirmed) || c.Run.Planned != planned {
			t.Errorf("in %s the person sees %+v, %v", channel, c.Run, err)
		}
	}
	if _, err := s.Look(t.Context(), account, "C1", kernel.NewULID()); err == nil {
		t.Error("a run that is gone is seen")
	}
	w.fail, w.err = "hold", errStop
	if _, err := s.Look(t.Context(), account, "C1", w.card.ID); !errors.Is(err, errStop) {
		t.Errorf("a store that is away = %v", err)
	}
}

// TestUnitACopyOfAMessageIsNotFollowed presses the button of a message that
// somebody copied to a channel that shows no run.
func TestUnitACopyOfAMessageIsNotFollowed(t *testing.T) {
	w, s := newWorld()
	w.card.State = kernel.RunStateUnconfirmed
	account := kernel.NewAccountID()
	w.fail, w.err = "edit", posting.ErrDeleted
	if err := s.Show(t.Context(), account, "C2", "copy", w.card.ID, true); err == nil {
		t.Error("a copy is changed")
	}
	if len(w.rows) != 0 {
		t.Errorf("remembered %+v", w.rows)
	}
}
