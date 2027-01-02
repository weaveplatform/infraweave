package runfacts

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Store is the runs domain's storage port.
type Store interface {
	// Blockers reads which run holds the run lock of each of acct's
	// stacks, keyed by stack ID, with its delta while it waits in
	// UNCONFIRMED; a stack whose lock no run holds is absent.
	Blockers(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]stacksapi.Blocker, error)
	// Outputs reads the outputs of each of acct's stacks, by name, keyed
	// by stack ID, with the value of each that is not sensitive; a stack
	// with none is absent.
	Outputs(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID][]stacksapi.Output, error)
	// Drifted reads the drift detection run that found each of acct's
	// stacks drifted, keyed by stack ID; a stack that is not drifted is
	// absent.
	Drifted(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]kernel.ULID, error)
	// NeedApproval reads which of acct's stacks have a run that waits for
	// an approval, or a tracked run rejected for want of one.
	NeedApproval(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]bool, error)
	// RunRecords reads what the runs of each of acct's stacks did to it,
	// keyed by stack ID; a stack no run changed the state of is absent.
	RunRecords(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]stacksapi.RunRecord, error)
	// DriftedResources reads the resources of acct's stack that are
	// marked drifted, in the order of their addresses.
	DriftedResources(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]runsapi.DriftedResource, error)
	// StackOf reads the stack of acct's run, false when acct lacks it.
	StackOf(ctx context.Context, acct kernel.AccountID, run kernel.ULID) (kernel.ULID, bool, error)
	// RunOf reads run's account, stack, state and trigger, whichever
	// account has it, without locking its row; false when no account
	// does.
	RunOf(ctx context.Context, run kernel.ULID) (Run, bool, error)
	// DeleteStack deletes acct's stack's runs with their transitions,
	// and its run lock, tracked run, outputs and drift, in the context's
	// transaction.
	DeleteStack(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error
	// Unended reads acct's stack's runs that have not ended, oldest
	// first, with their types and states, in the context's transaction.
	Unended(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]runsapi.UnendedRun, error)
	// NotEnded reads those of acct's runs that have not ended, in the
	// order of their IDs, in the context's transaction.
	NotEnded(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) ([]kernel.ULID, error)
}

// Run is a run as Access reads it: TriggeredBy is the login or trigger
// that created it.
type Run struct {
	Account     kernel.AccountID
	Stack       kernel.ULID
	State       kernel.RunState
	TriggeredBy string
	// Module is true for a module's run, whose Stack is zero.
	Module bool
}

// Service is the runs domain's core: the stacksapi.StackStatus the stack
// view reads, the stacksapi.StackGuard a stack's move and delete ask, and
// the runsapi.StateAccess, runsapi.StackRuns and runsapi.RunEnds the state
// domain asks, and the runsapi.DriftedResources the resources domain
// reads.
type Service struct{ store Store }

// New returns the service over store.
func New(store Store) *Service { return &Service{store: store} }

// Blockers answers the run that holds each of acct's stacks' run lock,
// the run blocking it.
func (s *Service) Blockers(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]stacksapi.Blocker, error) {
	if len(stacks) == 0 {
		return map[kernel.ULID]stacksapi.Blocker{}, nil
	}
	return s.store.Blockers(ctx, acct, stacks) //nolint:wrapcheck // the store names the read
}

// Outputs answers the outputs of each of acct's stacks' last applied
// run, with no value for a sensitive output.
//
// ref: decision 0008 § "Logs and artifacts"
func (s *Service) Outputs(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID][]stacksapi.Output, error) {
	if len(stacks) == 0 {
		return map[kernel.ULID][]stacksapi.Output{}, nil
	}
	return s.store.Outputs(ctx, acct, stacks) //nolint:wrapcheck // the store names the read
}

// Drifted answers the drift detection run that found each of acct's
// stacks drifted, which the stack's view shows while any of its
// resources is marked drifted.
func (s *Service) Drifted(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]kernel.ULID, error) {
	if len(stacks) == 0 {
		return map[kernel.ULID]kernel.ULID{}, nil
	}
	return s.store.Drifted(ctx, acct, stacks) //nolint:wrapcheck // the store names the read
}

// NeedApproval answers which of acct's stacks need an approval: one of
// their runs waits for it, or their tracked run was rejected and still
// lacks it.
//
// ref: Spacelift as observed, 2026-12-23
func (s *Service) NeedApproval(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]bool, error) {
	if len(stacks) == 0 {
		return map[kernel.ULID]bool{}, nil
	}
	return s.store.NeedApproval(ctx, acct, stacks) //nolint:wrapcheck // the store names the read
}

// RunRecords answers what the runs of each of acct's stacks did to it.
func (s *Service) RunRecords(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]stacksapi.RunRecord, error) {
	if len(stacks) == 0 {
		return map[kernel.ULID]stacksapi.RunRecord{}, nil
	}
	return s.store.RunRecords(ctx, acct, stacks) //nolint:wrapcheck // the store names the read
}

// DriftedResources answers the resources of acct's stack that are marked
// drifted, in the order of their addresses.
func (s *Service) DriftedResources(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]runsapi.DriftedResource, error) {
	return s.store.DriftedResources(ctx, acct, stack) //nolint:wrapcheck // the store names the read
}

// RunStack answers the stack of acct's run; stacksapi.ErrNotFound when
// acct lacks the run.
func (s *Service) RunStack(ctx context.Context, acct kernel.AccountID, run kernel.ULID) (kernel.ULID, error) {
	stack, ok, err := s.store.StackOf(ctx, acct, run)
	if err != nil {
		return kernel.ULID{}, err //nolint:wrapcheck // the store names the read
	}
	if !ok {
		return kernel.ULID{}, fmt.Errorf("%w: run %s", stacksapi.ErrNotFound, run)
	}
	return stack, nil
}

// LostOnMove answers nothing: a stack's runs belong to the stack, not to
// its space, so a move keeps them all.
func (s *Service) LostOnMove(context.Context, stacksapi.StackMove) ([]string, error) {
	return nil, nil
}

// Deleting deletes the stack's runs, with their transitions, and its run
// lock, tracked run, outputs and drift, in the delete's transaction, after the
// stack's row is locked, so a run written under a hold that committed
// first goes too.
func (s *Service) Deleting(ctx context.Context, st stacksapi.Stack) error {
	//nolint:wrapcheck // the store names the delete
	return s.store.DeleteStack(ctx, st.Account, st.ID)
}

// grants are the run states that grant their run access to its stack's
// state: reading and a shared lock while the run plans, and writing under
// an exclusive lock while it applies, destroys or performs a task. Every
// other state, terminal or not, grants nothing.
//
// ref: decision 0010 § "Who may call what"
var grants = map[kernel.RunState]runsapi.StateGrant{
	kernel.RunStateInitializing: {Read: true, Lock: runsapi.StateLockShared},
	kernel.RunStatePlanning:     {Read: true, Lock: runsapi.StateLockShared},
	kernel.RunStateApplying:     {Read: true, Lock: runsapi.StateLockExclusive, Write: true},
	kernel.RunStateDestroying:   {Read: true, Lock: runsapi.StateLockExclusive, Write: true},
	kernel.RunStatePerforming:   {Read: true, Lock: runsapi.StateLockExclusive, Write: true},
}

// Access answers run's grant on stack's state from the state it reads the
// run in: the zero grant when no account has the run, grants' entry for
// its state on its own stack, and that entry's Read alone on another,
// each naming the run's account and stack, and one with a lock naming who
// triggered the run.
func (s *Service) Access(ctx context.Context, run, stack kernel.ULID) (runsapi.StateGrant, error) {
	r, ok, err := s.store.RunOf(ctx, run)
	if err != nil || !ok {
		return runsapi.StateGrant{}, err //nolint:wrapcheck // the store names the read
	}
	g := grants[r.State]
	if r.Module || r.Stack != stack {
		// A module's run has no stack of its own, so every stack's state
		// is another's to it.
		g = runsapi.StateGrant{Read: g.Read}
	}
	g.Account, g.Stack = r.Account, r.Stack
	if g.Lock != runsapi.StateLockNone {
		g.TriggeredBy = r.TriggeredBy
	}
	return g, nil
}

// Unended answers acct's stack's runs that have not ended, oldest first,
// with their types and states.
func (s *Service) Unended(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]runsapi.UnendedRun, error) {
	return s.store.Unended(ctx, acct, stack) //nolint:wrapcheck // the store names the read
}

// NotEnded answers those of acct's runs that have not ended, in the order
// of their IDs, reading nothing for no runs.
func (s *Service) NotEnded(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) ([]kernel.ULID, error) {
	if len(runs) == 0 {
		return nil, nil
	}
	return s.store.NotEnded(ctx, acct, runs) //nolint:wrapcheck // the store names the read
}
