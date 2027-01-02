package runfacts

import (
	"context"
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// store answers blockers, outputs, the run that found each stack
// drifted, a stack's drifted resources, runs' stacks, runs, each stack's
// unended runs and which runs have not ended, and records each read and
// delete, failing with err.
type store struct {
	drifted  map[kernel.ULID]kernel.ULID
	waiting  map[kernel.ULID]bool
	records  map[kernel.ULID]stacksapi.RunRecord
	marks    []runsapi.DriftedResource
	blockers map[kernel.ULID]stacksapi.Blocker
	outputs  map[kernel.ULID][]stacksapi.Output
	stacks   map[kernel.ULID]kernel.ULID
	runs     map[kernel.ULID]Run
	unended  map[kernel.ULID][]runsapi.UnendedRun
	err      error
	reads    int
	deleted  []kernel.ULID
}

func (s *store) Unended(_ context.Context, _ kernel.AccountID, stack kernel.ULID) ([]runsapi.UnendedRun, error) {
	return s.unended[stack], s.err
}

func (s *store) NotEnded(_ context.Context, _ kernel.AccountID, runs []kernel.ULID) ([]kernel.ULID, error) {
	s.reads++
	var out []kernel.ULID
	for _, r := range runs {
		if run, ok := s.runs[r]; ok && !run.State.Terminal() {
			out = append(out, r)
		}
	}
	return out, s.err
}

func (s *store) RunOf(_ context.Context, run kernel.ULID) (Run, bool, error) {
	r, ok := s.runs[run]
	return r, ok, s.err
}

func (s *store) StackOf(_ context.Context, _ kernel.AccountID, run kernel.ULID) (kernel.ULID, bool, error) {
	stack, ok := s.stacks[run]
	return stack, ok, s.err
}

func (s *store) Blockers(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.Blocker, error) {
	s.reads++
	return s.blockers, s.err
}

func (s *store) Outputs(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]stacksapi.Output, error) {
	s.reads++
	return s.outputs, s.err
}

func (s *store) Drifted(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]kernel.ULID, error) {
	s.reads++
	return s.drifted, s.err
}

func (s *store) NeedApproval(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]bool, error) {
	s.reads++
	return s.waiting, s.err
}

func (s *store) RunRecords(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.RunRecord, error) {
	s.reads++
	return s.records, s.err
}

func (s *store) DriftedResources(context.Context, kernel.AccountID, kernel.ULID) ([]runsapi.DriftedResource, error) {
	return s.marks, s.err
}

func (s *store) DeleteStack(_ context.Context, _ kernel.AccountID, stack kernel.ULID) error {
	s.deleted = append(s.deleted, stack)
	return s.err
}

// TestUnitService checks that the service answers the store's blockers,
// outputs and drift, reading nothing for no stacks, a stack's drifted
// resources, runs' stacks, a stack's
// unended runs and which runs have not ended, reading nothing for no
// runs, that a move loses nothing, and that a delete deletes the stack's
// runs.
func TestUnitService(t *testing.T) {
	ctx := t.Context()
	stack, run := kernel.NewULID(), kernel.NewULID()
	st := &store{
		blockers: map[kernel.ULID]stacksapi.Blocker{stack: {Run: run}},
		outputs:  map[kernel.ULID][]stacksapi.Output{stack: {{Name: "web"}}},
		drifted:  map[kernel.ULID]kernel.ULID{stack: run},
		waiting:  map[kernel.ULID]bool{stack: true},
		records:  map[kernel.ULID]stacksapi.RunRecord{stack: {StateSetBy: &run}},
		marks:    []runsapi.DriftedResource{{Address: "local_file.x", Run: run}},
		stacks:   map[kernel.ULID]kernel.ULID{run: stack},
		runs: map[kernel.ULID]Run{
			run:   {State: kernel.RunStateQueued},
			stack: {State: kernel.RunStateFinished},
		},
		unended: map[kernel.ULID][]runsapi.UnendedRun{stack: {{
			ID: run, Type: kernel.RunTypeTracked, State: kernel.RunStateQueued,
		}}},
	}
	s := New(st)
	acct := kernel.NewAccountID()
	if got, err := s.Blockers(ctx, acct, nil); err != nil || got == nil || len(got) != 0 ||
		st.reads != 0 {
		t.Errorf("Blockers of no stacks = %v, %v after %d reads", got, err, st.reads)
	}
	if got, err := s.Blockers(
		ctx,
		acct,
		[]kernel.ULID{stack},
	); err != nil ||
		got[stack].Run != run {
		t.Errorf("Blockers = %v, %v", got, err)
	}
	reads := st.reads
	if got, err := s.Outputs(ctx, acct, nil); err != nil || got == nil || len(got) != 0 ||
		st.reads != reads {
		t.Errorf("Outputs of no stacks = %v, %v after %d reads", got, err, st.reads-reads)
	}
	if got, err := s.Outputs(ctx, acct, []kernel.ULID{stack}); err != nil ||
		len(got[stack]) != 1 || got[stack][0].Name != "web" {
		t.Errorf("Outputs = %v, %v", got, err)
	}
	reads = st.reads
	if got, err := s.Drifted(ctx, acct, nil); err != nil || got == nil || len(got) != 0 ||
		st.reads != reads {
		t.Errorf("Drifted of no stacks = %v, %v after %d reads", got, err, st.reads-reads)
	}
	if got, err := s.Drifted(ctx, acct, []kernel.ULID{stack}); err != nil || got[stack] != run {
		t.Errorf("Drifted = %v, %v", got, err)
	}
	reads = st.reads
	if got, err := s.NeedApproval(ctx, acct, nil); err != nil || got == nil || len(got) != 0 || st.reads != reads {
		t.Errorf("NeedApproval of no stacks = %v, %v after %d reads", got, err, st.reads-reads)
	}
	if got, err := s.NeedApproval(ctx, acct, []kernel.ULID{stack}); err != nil || !got[stack] {
		t.Errorf("NeedApproval = %v, %v", got, err)
	}
	reads = st.reads
	if got, err := s.RunRecords(ctx, acct, nil); err != nil || got == nil || len(got) != 0 || st.reads != reads {
		t.Errorf("RunRecords of no stacks = %v, %v after %d reads", got, err, st.reads-reads)
	}
	if got, err := s.RunRecords(ctx, acct, []kernel.ULID{stack}); err != nil || got[stack].StateSetBy == nil ||
		*got[stack].StateSetBy != run {
		t.Errorf("RunRecords = %v, %v", got, err)
	}
	if got, err := s.DriftedResources(ctx, acct, stack); err != nil || len(got) != 1 ||
		got[0].Address != "local_file.x" || got[0].Run != run {
		t.Errorf("DriftedResources = %+v, %v", got, err)
	}
	if got, err := s.RunStack(ctx, acct, run); err != nil || got != stack {
		t.Errorf("RunStack = %v, %v", got, err)
	}
	if _, err := s.RunStack(ctx, acct, stack); !errors.Is(err, stacksapi.ErrNotFound) {
		t.Errorf("RunStack of no run = %v", err)
	}
	if got, err := s.Unended(ctx, acct, stack); err != nil || len(got) != 1 || got[0].ID != run ||
		got[0].Type != kernel.RunTypeTracked {
		t.Errorf("Unended = %+v, %v", got, err)
	}
	reads = st.reads
	if got, err := s.NotEnded(ctx, acct, nil); err != nil || got != nil || st.reads != reads {
		t.Errorf("NotEnded of no runs = %v, %v after %d reads", got, err, st.reads-reads)
	}
	if got, err := s.NotEnded(ctx, acct, []kernel.ULID{stack, run}); err != nil ||
		len(got) != 1 || got[0] != run {
		t.Errorf("NotEnded = %v, %v", got, err)
	}
	if lost, err := s.LostOnMove(ctx, stacksapi.StackMove{}); err != nil || lost != nil {
		t.Errorf("LostOnMove = %v, %v", lost, err)
	}
	gone := stacksapi.Stack{ID: stack, Account: acct}
	if err := s.Deleting(ctx, gone); err != nil || len(st.deleted) != 1 || st.deleted[0] != stack {
		t.Errorf("Deleting = %v, deleting %v", err, st.deleted)
	}
	st.err = errors.New("down")
	if err := s.Deleting(ctx, gone); !errors.Is(err, st.err) {
		t.Errorf("Deleting on a failing store = %v", err)
	}
	if _, err := s.RunStack(ctx, acct, run); !errors.Is(err, st.err) {
		t.Errorf("RunStack on a failing store = %v", err)
	}
}

// TestUnitStateAccessTable checks each run state's grant on its stack's
// state, the run's account on every grant and its trigger on every grant
// of a lock, one granting nothing for every terminal state and another
// stack, and the zero grant for an unknown run and a failing store. The
// grant is the state's alone, so every run type that reaches a state gets
// the same grant.
//
// ref: decision 0010 § "Who may call what"
func TestUnitStateAccessTable(t *testing.T) {
	ctx := t.Context()
	acct, stack := kernel.NewAccountID(), kernel.NewULID()
	shared := runsapi.StateGrant{
		Account: acct, Stack: stack, Read: true, Lock: runsapi.StateLockShared,
		TriggeredBy: "alice",
	}
	exclusive := runsapi.StateGrant{
		Account: acct, Stack: stack, Read: true, Lock: runsapi.StateLockExclusive, Write: true,
		TriggeredBy: "alice",
	}
	none := runsapi.StateGrant{Account: acct, Stack: stack}
	want := map[kernel.RunState]runsapi.StateGrant{
		kernel.RunStateInitializing: shared,
		kernel.RunStatePlanning:     shared,
		kernel.RunStateApplying:     exclusive,
		kernel.RunStateDestroying:   exclusive,
		kernel.RunStatePerforming:   exclusive,
	}
	st := &store{runs: map[kernel.ULID]Run{}}
	s := New(st)
	for _, state := range kernel.RunStates() {
		run := kernel.NewULID()
		st.runs[run] = Run{Account: acct, Stack: stack, State: state, TriggeredBy: "alice"}
		w, ok := want[state]
		if !ok {
			w = none
		}
		if got, err := s.Access(ctx, run, stack); err != nil || got != w {
			t.Errorf("Access in %s = %+v, %v; want %+v", state, got, err, w)
		}
		if state.Terminal() && w != none {
			t.Errorf("terminal %s grants %+v", state, w)
		}
		read := none
		read.Read = w.Read
		if got, err := s.Access(ctx, run, kernel.NewULID()); err != nil || got != read {
			t.Errorf("Access in %s to another stack = %+v, %v; want %+v", state, got, err, read)
		}
	}
	if got, err := s.Access(ctx, kernel.NewULID(), stack); err != nil ||
		got != (runsapi.StateGrant{}) {
		t.Errorf("Access of an unknown run = %+v, %v", got, err)
	}
	st.err = errors.New("down")
	if got, err := s.Access(ctx, kernel.NewULID(), stack); !errors.Is(err, st.err) ||
		got != (runsapi.StateGrant{}) {
		t.Errorf("Access on a failing store = %+v, %v", got, err)
	}
}
