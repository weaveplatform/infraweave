package lifecycle_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// oneRun is a store of one run; every write but its move is accepted
// unseen.
type oneRun struct {
	lifecycle.Store
	run lifecycle.Run
}

func (s *oneRun) Lock(context.Context, kernel.AccountID, kernel.ULID) (lifecycle.Run, error) {
	return s.run, nil
}

func (s *oneRun) Move(_ context.Context, _ lifecycle.Run, step lifecycle.Step) error {
	s.run.State, s.run.Version = step.State, step.Sequence
	return nil
}

func (*oneRun) Track(context.Context, lifecycle.Run) error { return nil }

func (*oneRun) Unlock(context.Context, kernel.AccountID, kernel.ULID) (bool, error) {
	return false, nil
}

func (*oneRun) Projection(context.Context, kernel.AccountID, kernel.ULID, []kernel.StackState) (kernel.StackState, bool, error) {
	return kernel.StackStateNone, false, nil
}

// The stacks domain, the outbox, the queue and the database, each of which
// accepts what a move writes.
type (
	anyStack struct{ stacksapi.Stacks }
	anyEvent struct{}
	anyJob   struct{}
	anyDB    struct{}
	anyTx    struct{ pgx.Tx }
)

func (anyStack) Get(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Stack, error) {
	return stacksapi.Stack{}, nil
}

func (anyStack) SetRunState(context.Context, kernel.AccountID, kernel.ULID, kernel.StackState, bool) error {
	return nil
}

func (anyStack) Destroyed(context.Context, kernel.AccountID, kernel.ULID, bool) error { return nil }

func (anyEvent) Append(_ context.Context, ev outbox.Event) (outbox.Event, error) { return ev, nil }

func (anyJob) EnqueueTx(context.Context, queue.Kind, any, ...queue.Option) (int64, error) {
	return 0, nil
}

func (anyDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return anyTx{}, nil }
func (anyTx) Commit(context.Context) error                           { return nil }
func (anyTx) Rollback(context.Context) error                         { return nil }

// moduleEnds is a runsapi.RunModules that keeps the ends it hears and
// fails with err.
type moduleEnds struct {
	runsapi.RunModules
	heard []moduleEnd
	err   error
}

type moduleEnd struct {
	acct       kernel.AccountID
	stack, run kernel.ULID
	finished   bool
}

func (m *moduleEnds) Ended(_ context.Context, acct kernel.AccountID, stack, run kernel.ULID, finished bool) error {
	m.heard = append(m.heard, moduleEnd{acct, stack, run, finished})
	return m.err
}

// move takes a stack's run of type typ along e by d, with every guard
// checked, and tells heard of its end.
func move(t *testing.T, typ kernel.RunType, e machine.Edge, d machine.Driver, heard *moduleEnds) (lifecycle.Run, error) {
	t.Helper()
	s := &oneRun{run: lifecycle.Run{
		Account: kernel.NewAccountID(), Stack: kernel.NewULID(), ID: kernel.NewULID(), Type: typ, State: e.From, Version: 1,
	}}
	l := lifecycle.New(lifecycle.Deps{Store: s, Stacks: anyStack{}, Events: anyEvent{}, Jobs: anyJob{}})
	l.BindModules(heard)
	return s.run, tx.Do(t.Context(), anyDB{}, tx.Options{}, func(ctx context.Context) error {
		_, err := l.Transition(ctx, lifecycle.Request{
			Account: s.run.Account, Run: s.run.ID, Version: 1, To: e.To, Driver: d, Checked: e.Guards,
		})
		return err
	})
}

// TestUnitEveryEndOfATrackedRunIsToldToTheModulesDomain takes every edge
// of the machine by every driver and checks that the domain that owns
// modules hears once of each that ends a stack's tracked run, finished or
// not, and of no other: what a stack consumes follows a run however it
// ends, so an end left untold would leave the stack a consumer of
// versions it never took.
func TestUnitEveryEndOfATrackedRunIsToldToTheModulesDomain(t *testing.T) {
	t.Parallel()
	ends := map[kernel.RunState]bool{}
	for _, e := range machine.Edges() {
		if e.From == machine.Created {
			continue
		}
		for _, typ := range e.Types {
			for _, d := range e.Drivers {
				heard := &moduleEnds{}
				run, err := move(t, typ, e, d, heard)
				if err != nil {
					t.Fatalf("%s: a %s run by %s: %v", e.ID, typ, d, err)
				}
				told := typ == kernel.RunTypeTracked && e.To.Terminal()
				if !told {
					if len(heard.heard) != 0 {
						t.Errorf("%s: a %s run's %s to %s told %+v", e.ID, typ, e.From, e.To, heard.heard)
					}
					continue
				}
				ends[e.To] = true
				want := moduleEnd{run.Account, run.Stack, run.ID, e.To == kernel.RunStateFinished}
				if len(heard.heard) != 1 || heard.heard[0] != want {
					t.Errorf("%s: %s to %s by %s told %+v, want %+v", e.ID, e.From, e.To, d, heard.heard, want)
				}
			}
		}
	}
	for _, s := range []kernel.RunState{
		kernel.RunStateFinished, kernel.RunStateFailed, kernel.RunStateDiscarded, kernel.RunStateCanceled,
		kernel.RunStateStopped,
	} {
		if !ends[s] {
			t.Errorf("no edge ends a tracked run in %s", s)
		}
	}
}

// TestUnitAnEndTheModulesDomainRefusesIsNotTaken checks that a record that
// fails fails the move, so its transaction rolls the end back with it.
func TestUnitAnEndTheModulesDomainRefusesIsNotTaken(t *testing.T) {
	t.Parallel()
	down := errors.New("down")
	e, ok := machine.Allowed(kernel.RunTypeTracked, kernel.RunStateUnconfirmed, kernel.RunStateDiscarded, machine.DriverAPI)
	if !ok {
		t.Fatal("no user discards an UNCONFIRMED run")
	}
	if _, err := move(t, kernel.RunTypeTracked, e, machine.DriverAPI, &moduleEnds{err: down}); !errors.Is(err, down) {
		t.Errorf("the move = %v, want the record's failure", err)
	}
}
