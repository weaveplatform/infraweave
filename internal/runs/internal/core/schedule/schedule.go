package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/external"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Store is the scheduler's storage port. Each method joins the transaction
// its context carries.
type Store interface {
	// Queued reads acct's stack's QUEUED runs, oldest first.
	Queued(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]lifecycle.Run, error)
	// TakeLock makes run hold its stack's run lock when no run holds it,
	// and reports whether it does.
	TakeLock(ctx context.Context, run lifecycle.Run) (bool, error)
	// ExternalDependencies reads the external dependencies each of acct's
	// runs carries.
	ExternalDependencies(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID][]external.Dependency, error)
}

// Queue completes the scheduling job and enqueues another, each in the
// transaction ctx carries.
type Queue interface {
	lifecycle.Jobs
	CompleteTx(ctx context.Context, j queue.Job) error
}

// Deps are what the scheduler reads and writes through.
type Deps struct {
	DB        tx.Beginner
	Store     Store
	Stacks    stacksapi.Stacks
	Lifecycle *lifecycle.Lifecycle
	Queue     Queue
	Spaces    accessapi.Spaces
}

// Scheduler moves a stack's queued runs to READY.
//
// ref: decision 0008 § "From QUEUED to READY"
type Scheduler struct{ d Deps }

// New returns the scheduler over d.
func New(d Deps) *Scheduler { return &Scheduler{d: d} }

// Consumer is the outbox consumer that schedules a stack once it is
// unlocked or enabled.
const Consumer = "runs.schedule"

// gates are the guards of T2 the scheduler checks. The upstream gate passes
// until stack dependencies hold runs; approval is evaluated, and external
// dependencies read, in the same transaction.
var gates = []machine.Guard{
	machine.GuardStackLockFree, machine.GuardApproved, machine.GuardUpstreamFinished,
	machine.GuardExternalSettled, machine.GuardStackEnabled,
}

// Handle runs a lifecycle.ScheduleKind job: it schedules the job's stack
// and completes the job in one transaction. A payload that does not decode
// never will, so its job dies at once.
func (s *Scheduler) Handle(ctx context.Context, j queue.Job) error {
	var p lifecycle.Schedule
	if err := json.Unmarshal(j.Payload, &p); err != nil {
		//nolint:wrapcheck // marks it
		return queue.Permanent(fmt.Errorf("runs: %s %d: %w", j.Kind, j.ID, err))
	}
	//nolint:wrapcheck // each step names itself
	return tx.Do(ctx, s.d.DB, tx.Options{Serializable: true}, func(ctx context.Context) error {
		if err := s.Schedule(ctx, kernel.AccountID{ULID: j.Account}, p.Stack); err != nil {
			return err
		}
		return s.d.Queue.CompleteTx(ctx, j)
	})
}

// Schedule walks acct's stack's QUEUED runs oldest first in the
// transaction ctx carries, after locking the stack's row, so two walks of
// one stack, or a walk and a creation, never interleave. A disabled stack
// keeps every run waiting, and a deleted one has none. Each other run
// takes T2 to READY, a blocking run only once it takes the stack's run
// lock; a run that cannot stays QUEUED, its blocker the lock's holder.
func (s *Scheduler) Schedule(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error {
	return s.schedule(ctx, acct, stack, nil, nil)
}

// ScheduleEvaluated consumes a review's freshly computed result in the SAME
// transaction. Re-evaluating it here would let its newly written flags change
// the decision a second time for one review action.
func (s *Scheduler) ScheduleEvaluated(ctx context.Context, run lifecycle.Run, result policyapi.Evaluation) error {
	return s.schedule(ctx, run.Account, run.Stack, &run, &result)
}

func (s *Scheduler) schedule(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, evaluated *lifecycle.Run, result *policyapi.Evaluation) error {
	if !tx.In(ctx) {
		return lifecycle.ErrNoTransaction
	}
	var space kernel.ULID
	if s.d.Spaces != nil {
		st, err := s.d.Stacks.Get(ctx, acct, stack)
		if errors.Is(err, stacksapi.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("runs: read scheduling owner: %w", err)
		}
		space = st.Space
		if err := s.d.Spaces.Hold(ctx, acct, space); err != nil {
			return fmt.Errorf("runs: hold scheduling space: %w", err)
		}
	}
	st, err := s.d.Stacks.LockForRun(ctx, acct, stack)
	switch {
	case errors.Is(err, stacksapi.ErrNotFound):
		return nil
	case err != nil:
		return err //nolint:wrapcheck // the stacks domain names the read
	case st.Disabled:
		if evaluated != nil {
			return s.d.Lifecycle.Refresh(ctx, *evaluated) //nolint:wrapcheck // the owner names the failing operation
		}
		return nil
	}
	if s.d.Spaces != nil && st.Space != space {
		return fmt.Errorf("runs: scheduling stack changed space: %w", kernel.ErrUnavailable)
	}
	runs, err := s.d.Store.Queued(ctx, acct, stack)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	if len(runs) == 0 {
		return nil
	}
	ids := make([]kernel.ULID, len(runs))
	for i, run := range runs {
		ids[i] = run.ID
	}
	externals, err := s.d.Store.ExternalDependencies(ctx, acct, ids)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	locked, held := false, false
	for _, run := range runs {
		failed, settled := external.Hold(externals[run.ID])
		if failed != "" {
			if _, err := s.d.Lifecycle.Transition(ctx, lifecycle.Request{
				Account: acct, Run: run.ID, Version: run.Version, To: kernel.RunStateFailed,
				Driver: machine.DriverScheduler,
				Note:   fmt.Sprintf("external dependency %q failed", failed),
			}); err != nil {
				return err //nolint:wrapcheck // the lifecycle names the move
			}
			continue
		}
		approved, err := s.approved(ctx, run, evaluated, result)
		if err != nil {
			return err
		}
		if !approved {
			continue
		}
		if !settled {
			// A blocking run waiting on its external dependencies keeps
			// its place: later blocking runs wait behind it.
			held = held || run.Type.Blocking()
			continue
		}
		if run.Type.Blocking() {
			if held {
				continue
			}
			ok, err := s.d.Store.TakeLock(ctx, run)
			if err != nil {
				return err //nolint:wrapcheck // the store names the write
			}
			held = true
			if !ok {
				continue
			}
			locked = true
		}
		if _, err := s.d.Lifecycle.Transition(ctx, lifecycle.Request{
			Account: acct, Run: run.ID, Version: run.Version, To: kernel.RunStateReady,
			Driver: machine.DriverScheduler, Checked: gates,
		}); err != nil {
			return err //nolint:wrapcheck // the lifecycle names the move
		}
	}
	if locked {
		return s.d.Lifecycle.Project(ctx, acct, stack) //nolint:wrapcheck // as above
	}
	return nil
}

// approved applies run's approval decision, the review's result when
// evaluated is run as it is now, else a fresh evaluation, and reports
// whether run stays QUEUED approved; a run the decision moved, or one not
// yet approved, which it refreshes, waits.
func (s *Scheduler) approved(ctx context.Context, run lifecycle.Run, evaluated *lifecycle.Run, result *policyapi.Evaluation) (bool, error) {
	var decision policyapi.Evaluation
	if evaluated != nil && evaluated.ID == run.ID && evaluated.Version == run.Version && evaluated.State == run.State {
		decision = *result
	} else {
		var err error
		decision, err = s.d.Lifecycle.EvaluateApproval(ctx, run)
		if err != nil {
			return false, err //nolint:wrapcheck // the owner names the failing operation
		}
	}
	moved, err := s.d.Lifecycle.ApplyApproval(ctx, run, decision)
	if err != nil {
		return false, err //nolint:wrapcheck // the owner names the failing operation
	}
	if moved.Version != run.Version {
		return false, nil
	}
	if !lifecycle.Approved(decision) {
		//nolint:wrapcheck // the owner names the failing operation
		return false, s.d.Lifecycle.Refresh(ctx, run)
	}
	return true, nil
}

// StackChanged is the outbox handler that enqueues a stack's scheduling
// when a stacksapi.Changed unlocks or enables it, completing its job in
// the same transaction; a document that does not decode never will, so
// its job dies at once.
func (s *Scheduler) StackChanged(ctx context.Context, ev outbox.Event, j queue.Job) error {
	var ch stacksapi.Changed
	if err := json.Unmarshal(ev.Document, &ch); err != nil {
		//nolint:wrapcheck // marks it
		return queue.Permanent(fmt.Errorf("runs: %s %s: %w", ev.Kind, ev.ID, err))
	}
	if ch.Change != stacksapi.ChangeUnlocked && ch.Change != stacksapi.ChangeEnabled {
		return nil
	}
	//nolint:wrapcheck // each step names itself
	return tx.Do(ctx, s.d.DB, tx.Options{}, func(ctx context.Context) error {
		if _, err := s.d.Queue.EnqueueTx(ctx, lifecycle.ScheduleKind,
			lifecycle.Schedule{Stack: ch.Stack}, queue.Account(ev.Account),
			queue.UniqueKey("stack:"+ch.Stack.String())); err != nil {
			return err
		}
		return s.d.Queue.CompleteTx(ctx, j)
	})
}
