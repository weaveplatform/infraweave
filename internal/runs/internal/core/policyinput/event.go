package policyinput

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// EventStore reads a run and its transitions without a lock.
type EventStore interface {
	Store
	Get(ctx context.Context, account kernel.AccountID, run kernel.ULID) (lifecycle.Run, error)
	Histories(ctx context.Context, account kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]lifecycle.Step, error)
}

// Events is policyapi.EventRuns over the runs domain's own records.
type Events struct {
	Store     EventStore
	Snapshots stacksapi.PolicySnapshots
	Metadata  Metadata
}

// RunAt implements policyapi.EventRuns.
func (e Events) RunAt(ctx context.Context, account kernel.AccountID, id kernel.ULID, sequence int64) (policyapi.RunUpdatedFacts, error) {
	histories, err := e.Store.Histories(ctx, account, []kernel.ULID{id})
	if err != nil {
		return policyapi.RunUpdatedFacts{}, err //nolint:wrapcheck // the store names the read
	}
	var out policyapi.RunUpdatedFacts
	var last *lifecycle.Step
	for _, step := range histories[id] {
		if step.Sequence > sequence {
			break
		}
		if last != nil {
			out.Timing = append(out.Timing, policyapi.StateTimingFacts{State: last.State, Duration: step.At.Sub(last.At)})
		}
		out.History = append(out.History, Transition(step))
		last = &step
	}
	if last == nil || last.Sequence != sequence {
		return policyapi.RunUpdatedFacts{}, fmt.Errorf("%w: transition %d of run %s", policyapi.ErrNoEventRun, sequence, id)
	}
	run, err := e.Store.Get(ctx, account, id)
	if err != nil {
		return policyapi.RunUpdatedFacts{}, err //nolint:wrapcheck // the store names the read
	}
	out.Subject = policyapi.RunInputFacts{Account: account, Type: policyapi.Notification, At: last.At}
	vendor, err := e.Metadata.Owner(ctx, run, e.Snapshots, &out.Subject)
	if err != nil {
		return policyapi.RunUpdatedFacts{}, err
	}
	changes, err := e.Metadata.Changes(ctx, run, vendor)
	if err != nil {
		return policyapi.RunUpdatedFacts{}, err
	}
	snapshot, err := snapshotOf(ctx, e.Store, run, nil)
	if err != nil {
		return policyapi.RunUpdatedFacts{}, err
	}
	snapshot.Run.State, snapshot.Run.UpdatedAt = last.State, last.At
	out.Subject.Run = Facts(snapshot, snapshot.Environment, changes)
	return out, nil
}

// Transition is step as a policy input's states_history tells it.
func Transition(step lifecycle.Step) policyapi.TransitionFacts {
	out := policyapi.TransitionFacts{State: step.State}
	if step.Note != nil {
		out.Note = known(*step.Note)
	}
	if step.Username != nil {
		out.Username = known(*step.Username)
	}
	return out
}

var _ policyapi.EventRuns = Events{}
