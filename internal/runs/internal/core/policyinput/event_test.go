package policyinput

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

type eventStore struct {
	snapshotStore
	steps []lifecycle.Step
}

func (s eventStore) Get(context.Context, kernel.AccountID, kernel.ULID) (lifecycle.Run, error) {
	if s.phase == "get" {
		return lifecycle.Run{}, errRead
	}
	return s.run, nil
}

func (s eventStore) Histories(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]lifecycle.Step, error) {
	if s.phase == "histories" {
		return nil, errRead
	}
	return map[kernel.ULID][]lifecycle.Step{s.run.ID: s.steps}, nil
}

func (s eventStore) TriggerChain(context.Context, lifecycle.Run) ([]policyapi.TriggerFacts, error) {
	if s.phase == "chain" {
		return nil, errRead
	}
	return nil, nil
}

func (s eventStore) Changes(context.Context, lifecycle.Run) (string, bool, error) {
	if s.phase == "changes" {
		return "", false, errRead
	}
	return "", false, nil
}

func TestUnitAnEventsRunIsAsItWasAtItsTransition(t *testing.T) {
	at := time.Unix(1000, 0).UTC()
	store := eventStore{
		snapshotStore: snapshotStore{run: lifecycle.Run{
			ID: kernel.NewULID(), Account: kernel.NewAccountID(), State: kernel.RunStateFinished, UpdatedAt: at.Add(time.Hour),
			Module: &runsapi.Module{ID: kernel.NewULID(), Slug: "vpc"},
		}},
		steps: []lifecycle.Step{
			{Sequence: 1, State: kernel.RunStateQueued, At: at},
			{Sequence: 2, State: kernel.RunStatePreparing, At: at.Add(3 * time.Second), Username: new("alice"), Note: new("go")},
			{Sequence: 3, State: kernel.RunStateFinished, At: at.Add(time.Hour)},
		},
	}
	events := func(s eventStore) Events {
		return Events{Store: s, Metadata: Metadata{Store: s, SpaceFacts: moduleOwners{}, Pools: moduleOwners{}}}
	}
	got, err := events(store).RunAt(t.Context(), store.run.Account, store.run.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.Subject.Run.State != kernel.RunStatePreparing || !got.Subject.Run.UpdatedAt.Equal(at.Add(3*time.Second)) || got.Subject.Module == nil {
		t.Errorf("the run reads as %+v", got.Subject.Run)
	}
	if len(got.History) != 2 || *got.History[1].Note.Value != "go" || *got.History[1].Username.Value != "alice" {
		t.Errorf("history %+v", got.History)
	}
	if len(got.Timing) != 1 || got.Timing[0].State != kernel.RunStateQueued || got.Timing[0].Duration != 3*time.Second {
		t.Errorf("timing %+v", got.Timing)
	}
	if _, err := events(store).RunAt(t.Context(), store.run.Account, store.run.ID, 9); !errors.Is(err, policyapi.ErrNoEventRun) {
		t.Errorf("a transition the run never made: %v", err)
	}
	for _, phase := range []string{"histories", "get", "changes", "chain"} {
		failing := store
		failing.phase = phase
		if _, err := events(failing).RunAt(t.Context(), store.run.Account, store.run.ID, 2); !errors.Is(err, errRead) {
			t.Errorf("%s: %v", phase, err)
		}
	}
	unreadable := events(store)
	unreadable.Metadata.SpaceFacts = moduleOwners{space: errOwner}
	if _, err := unreadable.RunAt(t.Context(), store.run.Account, store.run.ID, 2); !errors.Is(err, errOwner) {
		t.Errorf("an owner that cannot be read: %v", err)
	}
}
