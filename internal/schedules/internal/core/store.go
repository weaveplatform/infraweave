package core

import (
	"context"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ErrNotFound reports a schedule the account lacks.
var ErrNotFound = errors.New("schedules: not found")

// Store is what the service needs of the schedules' storage. Every method
// joins the transaction its context carries.
type Store interface {
	// Create writes a new schedule, sealing its Environment.
	Create(ctx context.Context, s Schedule) error
	// Write replaces the schedule's fields, sets its version and clears
	// its FiredAt; its sealed environment is kept when keepEnvironment is
	// set, and replaced by s.Environment otherwise.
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
	// Due locks up to limit schedules whose next fire time is at or
	// before now, earliest first, FOR UPDATE SKIP LOCKED so a row another
	// transaction holds is passed over, and reads them without their
	// Environment.
	Due(ctx context.Context, now time.Time, limit int) ([]Schedule, error)
	// Advance sets each schedule's next fire time.
	Advance(ctx context.Context, next []Next) error
	// Firing reads acct's schedule id locked FOR UPDATE, with its
	// Environment opened; ErrNotFound when acct lacks it.
	Firing(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (Schedule, error)
	// Fired records at as the schedule's FiredAt and, when next is set,
	// moves its next fire time to next.
	Fired(ctx context.Context, acct kernel.AccountID, id kernel.ULID, at time.Time, next *time.Time) error
}

// Next is a schedule's next fire time, nil when it fires no more.
type Next struct {
	Account kernel.AccountID
	ID      kernel.ULID
	At      *time.Time
}
