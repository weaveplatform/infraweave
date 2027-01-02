package shipping

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
)

// Job sends what a Line has waiting. A Line has at most one job, which
// Sweep enqueues again as long as there is more.
var Job = queue.Kind{Name: "audit.ship", Queue: queue.Default, Policy: queue.Ignore}

// SweepJob is the task that runs Sweep, every SweepEvery.
var SweepJob = queue.Kind{Name: "audit.sweep", Queue: queue.Maintenance, Policy: queue.Ignore}

// SweepEvery is how long an entry waits at most for a job to send it.
const SweepEvery = 5 * time.Second

// The kinds of receiver.
const (
	ToWebhook     = "webhook"
	ToDestination = "destination"
)

// Line is an account's trail on its way to one receiver.
type Line struct {
	Account  kernel.AccountID `json:"account"`
	Receiver kernel.ULID      `json:"receiver"`
	Kind     string           `json:"kind"`
}

// Cursor is how far a Line has come: the place of the last item sent or
// given up, and the failed attempts at the next. RetryAt is zero when there
// are none.
type Cursor struct {
	Position int64
	Attempts int
	RetryAt  time.Time
}

// Item is an entry, or the payload of a run's state change, with its place
// among those of its account. ID is the delivery's.
type Item struct {
	Position int64
	ID       kernel.ULID
	At       time.Time
	Entry    *kernel.AuditEntry
	Run      json.RawMessage
}

// Store keeps the cursors and places the items. Advance and Defer change a
// cursor that is still at from, and answer false for another, whose line
// another server has moved or a caller has ended.
type Store interface {
	// Due lists the lines with items to send whose wait is over at now.
	Due(ctx context.Context, now time.Time) ([]Line, error)
	// Cursor answers false for a line that has ended.
	Cursor(ctx context.Context, l Line) (Cursor, bool, error)
	// Place gives the account's items without a place the next ones, in the
	// order they were written. It needs a transaction.
	Place(ctx context.Context, account kernel.AccountID) error
	// Items are up to limit of the account's items after the place after.
	Items(ctx context.Context, account kernel.AccountID, after int64, runs bool, limit int) ([]Item, error)
	// Advance moves l's cursor to the place to, with no failed attempts.
	Advance(ctx context.Context, l Line, from, to int64) (bool, error)
	// Defer records the failed attempts at the item after from.
	Defer(ctx context.Context, l Line, from int64, attempts int, until time.Time) (bool, error)
}

// Receiver opens the receivers of a kind. Open answers nil for one that is
// gone or takes nothing now.
type Receiver interface {
	Open(ctx context.Context, l Line) (Outlet, error)
}

// Outlet takes items in batches of up to Batch.
type Outlet interface {
	Batch() int
	// Runs says whether it takes run state changes.
	Runs() bool
	// Send sends items once. An error is a failure on this side, which is no
	// attempt.
	Send(ctx context.Context, items []Item) (Result, error)
	// Failed decides, in the transaction that records the attempt, what
	// follows the attempts'th failure in a row to send items.
	Failed(ctx context.Context, items []Item, attempts int, r Result) (Next, error)
}

// Result is what sending a batch came to. Failure is nil when the receiver
// took it. Record keeps the attempt, nil when there is nothing to keep, and
// Wait is how long the receiver asked to wait.
type Result struct {
	Failure error
	Record  func(context.Context) error
	Wait    time.Duration
	// Hopeless is a batch no attempt can send.
	Hopeless bool
}

// Next is what follows a failure.
type Next int

// The answers of Outlet.Failed: try the batch again after a wait, go on
// after it, or stop because the receiver takes nothing any more.
const (
	Retry Next = iota
	Skip
	Stop
)

// Metrics takes how long after it was written an item arrived.
type Metrics interface {
	Shipped(ctx context.Context, lag time.Duration)
}

// Deps are the shipper's. Allowed reports whether an account has an audit
// trail: without one nothing ships and the items wait.
type Deps struct {
	Store     Store
	Receivers map[string]Receiver
	Allowed   func(context.Context, kernel.AccountID) (bool, error)
	Enqueue   func(context.Context, Line) error
	Atomic    func(context.Context, func(context.Context) error) error
	Metrics   Metrics
	Now       func() time.Time
	Log       *slog.Logger
}

// Service ships.
type Service struct{ d Deps }

// New constructs the shipper on d. Its clock defaults to the process clock
// and its log to none.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Service{d: d}
}

// Sweep enqueues a job for every line that is due.
func (s *Service) Sweep(ctx context.Context) error {
	lines, err := s.d.Store.Due(ctx, s.d.Now())
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	for _, l := range lines {
		err = errors.Join(err, s.d.Atomic(ctx, func(ctx context.Context) error { return s.d.Enqueue(ctx, l) }))
	}
	return err
}

// turn is how long one job keeps sending, well under its timeout. The next
// sweep goes on.
const turn = time.Minute

// Ship sends what the line of job has waiting.
func (s *Service) Ship(ctx context.Context, job queue.Job) error {
	var l Line
	if err := json.Unmarshal(job.Payload, &l); err != nil {
		return queue.Permanent(fmt.Errorf("decode the line to ship: %w", err)) //nolint:wrapcheck // no retry can decode it
	}
	receiver, ok := s.d.Receivers[l.Kind]
	if !ok {
		return queue.Permanent(fmt.Errorf("no receiver is a %q", l.Kind)) //nolint:err113,wrapcheck // as above
	}
	allowed, err := s.d.Allowed(ctx, l.Account)
	if err != nil {
		return fmt.Errorf("read the audit trail's entitlement: %w", err)
	}
	if !allowed {
		return nil
	}
	started := time.Now()
	for more := true; more && time.Since(started) < turn; {
		if more, err = s.batch(ctx, receiver, l); err != nil {
			return err
		}
	}
	return nil
}

// batch sends l's next batch and answers whether another may follow at once.
// The receiver is opened for each, so that a change of its settings counts
// from the next batch.
func (s *Service) batch(ctx context.Context, receiver Receiver, l Line) (bool, error) {
	cursor, ok, err := s.d.Store.Cursor(ctx, l)
	if err != nil || !ok || cursor.RetryAt.After(s.d.Now()) {
		return false, err //nolint:wrapcheck // the store names the read
	}
	out, err := receiver.Open(ctx, l)
	if err != nil || out == nil {
		return false, err //nolint:wrapcheck // the receiver names the read
	}
	if err := s.d.Atomic(ctx, func(ctx context.Context) error { return s.d.Store.Place(ctx, l.Account) }); err != nil {
		return false, err //nolint:wrapcheck // the store names the write
	}
	items, err := s.d.Store.Items(ctx, l.Account, cursor.Position, out.Runs(), out.Batch())
	if err != nil || len(items) == 0 {
		return false, err //nolint:wrapcheck // the store names the read
	}
	res, err := out.Send(ctx, items)
	if err != nil {
		return false, err //nolint:wrapcheck // the receiver names the failure
	}
	if res.Failure != nil && ctx.Err() != nil {
		// The server is stopping, which is no failure of the receiver's.
		return false, fmt.Errorf("the request was interrupted: %w", ctx.Err())
	}
	return s.settle(ctx, out, l, cursor, items, res)
}

// settle records what sending items came to and moves the cursor.
func (s *Service) settle(ctx context.Context, out Outlet, l Line, cursor Cursor, items []Item, res Result) (bool, error) {
	var moved bool
	last := items[len(items)-1].Position
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		if res.Record != nil {
			if err := res.Record(ctx); err != nil {
				return err
			}
		}
		if res.Failure == nil {
			var err error
			moved, err = s.d.Store.Advance(ctx, l, cursor.Position, last)
			return err //nolint:wrapcheck // the store names the write
		}
		attempts := cursor.Attempts + 1
		next, err := out.Failed(ctx, items, attempts, res)
		switch {
		case err != nil:
			return err //nolint:wrapcheck // the receiver names the write
		case next == Skip:
			moved, err = s.d.Store.Advance(ctx, l, cursor.Position, last)
			return err //nolint:wrapcheck // the store names the write
		case next == Retry:
			_, err = s.d.Store.Defer(ctx, l, cursor.Position, attempts, s.d.Now().Add(wait(attempts, res.Wait)))
			return err //nolint:wrapcheck // as above
		}
		return nil
	})
	if err != nil {
		return false, err //nolint:wrapcheck // each step names itself
	}
	if res.Failure != nil {
		s.d.Log.InfoContext(ctx, "audit entries not delivered", "account", l.Account, "receiver", l.Receiver, "attempt", cursor.Attempts+1, "error", res.Failure)
		return moved, nil
	}
	now := s.d.Now()
	for _, item := range items {
		s.d.Metrics.Shipped(ctx, now.Sub(item.At))
	}
	return moved, nil
}

// The wait after the first failed attempt, which doubles to the longest.
//
// ref: decision 0015 § "Audit trail"
const (
	firstWait   = 10 * time.Second
	longestWait = time.Hour
)

// wait is the wait after attempts failed attempts: what the receiver asked
// for, or its place in the schedule.
func wait(attempts int, asked time.Duration) time.Duration {
	if asked > 0 {
		return min(asked, longestWait)
	}
	// An hour is reached long before the shift could overflow.
	return min(firstWait<<min(attempts-1, 10), longestWait)
}
