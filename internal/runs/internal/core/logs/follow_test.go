package logs_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/logs"
)

func (s *store) After(_ context.Context, _ kernel.AccountID, _ kernel.ULID, version int64) (logs.Transition, bool, error) {
	next := logs.Transition{Version: 1 << 40}
	for v, state := range s.states {
		if v > version && v < next.Version {
			next = logs.Transition{Version: v, State: state, At: s.entered}
		}
	}
	return next, next.State != "", s.err("After")
}

// follow reads steps from at until one has nothing, or the log ends, which it
// writes as "end".
func (w *world) follow(t *testing.T, at logs.Place) ([]string, logs.Place) {
	t.Helper()
	var out []string
	for range 100 {
		step, err := w.svc.Follow(t.Context(), w.p, w.s.run.ID.String(), at, false)
		if err != nil {
			t.Fatal(err)
		}
		at = step.Next
		switch {
		case step.Entered != nil:
			out = append(out, fmt.Sprintf("%s %d", step.Entered.State, step.Entered.Version))
		case step.Page != nil && step.Page.Deleted:
			out = append(out, "deleted")
		case step.Page != nil:
			out = append(out, text(*step.Page))
		case step.Ended:
			return append(out, "end"), at
		default:
			return out, at
		}
	}
	t.Fatal("the log never pauses")
	return nil, at
}

// TestUnitFollowReadsTheWholeLogOnce checks that a follower gets every state
// and line in order, waits at a chunk still to come, goes on from where it
// was, and gets the end once the run's last state has no more.
func TestUnitFollowReadsTheWholeLogOnce(t *testing.T) {
	w := newWorld()
	w.chunk(5, 0, "a\n", 0)
	w.chunk(5, 2, "c\n", 0)
	w.chunk(7, 0, "x\n", 0)
	w.chunk(7, 2, "z\n", 0)
	got, at := w.follow(t, logs.Place{})
	want := []string{"INITIALIZING 4", "PLANNING 5", "a@0," + logs.Missing + "@0,c@2", "CONFIRMED 6", "APPLYING 7", "x@0"}
	if !slices.Equal(got, want) || at != (logs.Place{State: kernel.RunStateApplying, Version: 7, Seq: 1}) {
		t.Fatalf("followed %q to %+v, want %q", got, at, want)
	}
	w.chunk(7, 1, "y\n", 0)
	got, at = w.follow(t, at)
	if !slices.Equal(got, []string{"y@1,z@2"}) {
		t.Errorf("went on with %q", got)
	}
	w.s.states[8] = kernel.RunStateFinished
	w.s.run.State, w.s.run.Version = kernel.RunStateFinished, 8
	got, at = w.follow(t, at)
	if !slices.Equal(got, []string{"FINISHED 8", "end"}) {
		t.Errorf("ended with %q", got)
	}
	if again, _ := w.follow(t, at); !slices.Equal(again, []string{"end"}) {
		t.Errorf("after the end: %q", again)
	}
}

// TestUnitFollowSaysThatALogWasDeleted checks that each state whose log was
// deleted says so once.
func TestUnitFollowSaysThatALogWasDeleted(t *testing.T) {
	w := newWorld()
	w.s.states = map[int64]kernel.RunState{5: kernel.RunStatePlanning, 6: kernel.RunStateFinished}
	w.s.run.State, w.s.run.Version = kernel.RunStateFinished, 6
	gone := time.Unix(at, 0)
	w.s.run.LogsDeletedAt = &gone
	got, _ := w.follow(t, logs.Place{})
	if want := []string{"PLANNING 5", "deleted", "FINISHED 6", "deleted", "end"}; !slices.Equal(got, want) {
		t.Errorf("followed %q, want %q", got, want)
	}
}

// TestUnitFollowRefuses checks a place the run never was in, a run the account
// lacks, and each read that fails.
func TestUnitFollowRefuses(t *testing.T) {
	w := newWorld()
	id := w.s.run.ID.String()
	if _, err := w.svc.Follow(t.Context(), w.p, id, logs.Place{State: kernel.RunStateApplying, Version: 5}, false); !errors.Is(err, logs.ErrPlace) {
		t.Errorf("another state's place: %v", err)
	}
	if _, err := w.svc.Follow(t.Context(), w.p, "nope", logs.Place{}, false); err == nil {
		t.Error("an unknown run was followed")
	}
	planning := logs.Place{State: kernel.RunStatePlanning, Version: 5}
	for method, from := range map[string]logs.Place{"Get": {}, "After": {}, "Chunks": planning} {
		w.s.fail = method
		if _, err := w.svc.Follow(t.Context(), w.p, id, from, false); !errors.Is(err, errDown) {
			t.Errorf("with a failing %s: %v", method, err)
		}
	}
}
