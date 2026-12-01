package core

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ErrNotFound reports a schedule the account lacks.
var ErrNotFound = errors.New("schedules: not found")

// Store is what the service needs of the schedules' storage. Every method
// joins the transaction its context carries.
type Store interface {
	// Create writes a new schedule, sealing its Environment.
	Create(ctx context.Context, s Schedule) error
	// Write replaces the schedule's fields and sets its version; its
	// sealed environment is kept when keepEnvironment is set, and
	// replaced by s.Environment otherwise.
	Write(ctx context.Context, s Schedule, keepEnvironment bool) error
	// Get reads acct's schedule id, locking its row FOR UPDATE until the
	// transaction ends when lock is set, without its Environment;
	// ErrNotFound when acct lacks it.
	Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID, lock bool) (Schedule, error)
	// Delete deletes acct's schedule id.
	Delete(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error
	// ByStacks reads the schedules of each of stacks, without their
	// Environment, keyed by stack ID, each by creation.
	ByStacks(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID][]Schedule, error)
	// DeleteStack deletes stack's schedules.
	DeleteStack(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error
	// Audit records e on its account's trail.
	Audit(ctx context.Context, e kernel.AuditEntry) error
}
