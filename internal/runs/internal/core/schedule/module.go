package schedule

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/external"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
)

// ScheduleModule walks acct's module's QUEUED runs oldest first in the
// transaction ctx carries, after holding the module's space. A module
// has no stack lock to wait for, no upstream run and no disabled state,
// so of T2's guards its runs wait on the module's approval policies and
// on their external dependencies: its test runs become ready side by
// side, limited only by the workers that take them, and its tasks one at
// a time, each once it takes the module's run lock, as a stack's tasks
// take the stack's.
//
// ref: report 15 § 5.1
// ref: decision 0008 § "From QUEUED to READY"
func (s *Scheduler) ScheduleModule(ctx context.Context, acct kernel.AccountID, module kernel.ULID) error {
	return s.scheduleModule(ctx, acct, module, nil, nil)
}

func (s *Scheduler) scheduleModule(ctx context.Context, acct kernel.AccountID, module kernel.ULID, evaluated *lifecycle.Run, result *policyapi.Evaluation) error {
	if !tx.In(ctx) {
		return lifecycle.ErrNoTransaction
	}
	runs, err := s.d.Store.QueuedOfModule(ctx, acct, module)
	if err != nil || len(runs) == 0 {
		return err //nolint:wrapcheck // the store names the read
	}
	if s.d.Spaces != nil {
		if err := s.d.Spaces.Hold(ctx, acct, runs[0].Module.Space); err != nil {
			return fmt.Errorf("runs: hold scheduling space: %w", err)
		}
	}
	ids := make([]kernel.ULID, len(runs))
	for i, run := range runs {
		ids[i] = run.ID
	}
	externals, err := s.d.Store.ExternalDependencies(ctx, acct, ids)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	held := false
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
			held = held || run.Type.Blocking()
			continue
		}
		if run.Type.Blocking() {
			if held {
				continue
			}
			held = true
			ok, err := s.d.Store.TakeModuleLock(ctx, run)
			if err != nil {
				return err //nolint:wrapcheck // the store names the write
			}
			if !ok {
				continue
			}
		}
		if _, err := s.d.Lifecycle.Transition(ctx, lifecycle.Request{
			Account: acct, Run: run.ID, Version: run.Version, To: kernel.RunStateReady,
			Driver: machine.DriverScheduler, Checked: gates,
		}); err != nil {
			return err //nolint:wrapcheck // the lifecycle names the move
		}
	}
	return nil
}
