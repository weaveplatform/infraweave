package schedule

import (
	"context"
	"errors"
	"fmt"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// ModuleLocks reads the module run locks the scheduler's walk takes.
type ModuleLocks interface {
	// HoldsModuleLock reports whether run holds its module's run lock.
	HoldsModuleLock(ctx context.Context, run lifecycle.Run) (bool, error)
}

// OwnerFence preserves space -> stack -> run order without waiting on busy
// targets. CandidateAttempt releases a partial fence before another target.
// A module's run has no stack to fence: its module's space alone is held,
// and a blocking one is claimed only while it holds its module's run lock.
type OwnerFence struct {
	Spaces  accessapi.ClaimSpaces
	Stacks  stacksapi.ClaimTargets
	Modules ModuleLocks
}

// HoldClaim validates the same stack owner before and after the fences.
func (f OwnerFence) HoldClaim(ctx context.Context, run lifecycle.Run) (bool, error) {
	if f.Spaces == nil || f.Stacks == nil {
		return false, kernel.ErrUnavailable
	}
	if run.Module != nil {
		return f.holdModule(ctx, run)
	}
	owner, err := f.Stacks.Get(ctx, run.Account, run.Stack)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("runs: read claim owner: %w", err)
	}
	held, err := f.Spaces.TryHold(ctx, run.Account, owner.Space)
	if err != nil || !held {
		return false, err //nolint:wrapcheck // the owner names the fence
	}
	current, held, err := f.Stacks.TryLockForRun(ctx, run.Account, run.Stack)
	if err != nil || !held {
		return false, err //nolint:wrapcheck // the owner names the fence
	}
	return current.Space == owner.Space, nil
}

// holdModule holds the space of the module run belongs to, as its
// creation carried it, and for a blocking run checks that it holds its
// module's run lock.
func (f OwnerFence) holdModule(ctx context.Context, run lifecycle.Run) (bool, error) {
	if f.Modules == nil {
		return false, kernel.ErrUnavailable
	}
	held, err := f.Spaces.TryHold(ctx, run.Account, run.Module.Space)
	if err != nil || !held || !run.Type.Blocking() {
		return held, err //nolint:wrapcheck // the owner names the fence
	}
	return f.Modules.HoldsModuleLock(ctx, run) //nolint:wrapcheck // the store names the read
}
