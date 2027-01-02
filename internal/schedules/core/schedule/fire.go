package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// FireKind is the job a due schedule's fire time enqueues on the scheduler
// queue. Its unique key names the schedule and the fire time with policy
// Ignore, so however many tickers find the row due, one job fires it.
//
// ref: decision 0011 § "Scheduling and cron"
var FireKind = queue.Kind{Name: "schedules.fire", Queue: queue.Scheduler, Policy: queue.Ignore}

// Feature is the feature an organization's entitlement must include for
// its schedules to fire; the queue completes the fire job of an account
// without it as skipped, so a downgraded organization's schedules keep
// their times and fire again from the next one after an upgrade.
//
// ref: decision 0021 § "Downgrade and upgrade"
const Feature = "scheduling"

// Postpone is how far a one-shot schedule that cannot fire moves on: a
// scheduled delete of a stack on the public worker pool is kept and its
// next fire time moved 15 minutes on at each pass.
//
// ref: capture C161
const Postpone = 15 * time.Minute

// Fire is a fire job's payload: the schedule and the fire time it was due
// at. The job's account is the schedule's.
type Fire struct {
	Schedule kernel.ULID `json:"schedule"`
	At       time.Time   `json:"at"`
}

// fireKey is the fire job's unique key: the schedule's ID and its fire
// time.
func fireKey(id kernel.ULID, at time.Time) string {
	return id.String() + "@" + at.UTC().Format(time.RFC3339)
}

// Jobs is what firing needs of the queue: enqueueing a fire job in the
// ticker's transaction, and completing one in the transaction that holds
// its writes. *queue.Queue is one.
type Jobs interface {
	EnqueueTx(ctx context.Context, k queue.Kind, payload any, opts ...queue.Option) (int64, error)
	CompleteTx(ctx context.Context, j queue.Job) error
}

// TriggeredBy is what a schedule's runs record as their trigger.
func TriggeredBy(id kernel.ULID) string { return "schedule/" + id.String() }

// Source is the scheduled_jobs table as the scheduler's ticker fires it.
type Source struct{ s *Service }

var _ cron.Source = Source{}

// Source is the service's due schedules as a cron.Source.
func (s *Service) Source() Source { return Source{s} }

// Name labels the source in the ticker's logs.
func (Source) Name() string { return "scheduled_jobs" }

// Fire fires up to limit due schedules in the ticker's transaction on ctx:
// it locks them, enqueues each one's fire job at the fire time it was due,
// and moves each to its first fire time after now, so a schedule that
// missed several times while no ticker ran fires once. A fired timestamp
// fires no more. A stored cron expression or zone this binary no longer
// reads stops its schedule, logged, rather than holding up the batch.
//
// ref: decision 0011 § "Scheduling and cron"
func (src Source) Fire(ctx context.Context, limit int) (int, error) {
	s := src.s
	now := s.now().UTC()
	due, err := s.store.Due(ctx, now, limit)
	if err != nil {
		return 0, err //nolint:wrapcheck // the store names the read
	}
	next := make([]Next, 0, len(due))
	for _, sc := range due {
		at := sc.NextFire.UTC()
		if _, err := s.jobs.EnqueueTx(ctx, FireKind, Fire{Schedule: sc.ID, At: at},
			queue.Account(sc.Account.ULID), queue.UniqueKey(fireKey(sc.ID, at))); err != nil {
			return 0, fmt.Errorf("schedules: fire %s: %w", sc.ID, err)
		}
		n := Next{Account: sc.Account, ID: sc.ID}
		if sc.Cron != nil {
			at, err := following(sc.Cron, sc.Timezone, now)
			if err != nil {
				s.log.Warn("schedule stopped: its timing no longer parses",
					"account", sc.Account, "schedule", sc.ID, "error", err)
			} else {
				n.At = &at
			}
		}
		next = append(next, n)
	}
	if len(next) > 0 {
		if err := s.store.Advance(ctx, next); err != nil {
			return 0, err //nolint:wrapcheck // the store names the write
		}
	}
	return len(due), nil
}

// following is a cron schedule's first fire time after now: the next
// instant of its cron expressions exprs in its zone.
func following(exprs []string, zone string, now time.Time) (time.Time, error) {
	loc, err := Location(zone)
	if err != nil {
		return time.Time{}, err
	}
	schedules := make([]cron.Schedule, 0, len(exprs))
	for _, expr := range exprs {
		c, err := cron.Parse(expr)
		if err != nil {
			return time.Time{}, fmt.Errorf("schedules: %q: %w", expr, err)
		}
		schedules = append(schedules, c)
	}
	return cron.NextOf(schedules, now, loc).UTC(), nil
}

// errPayload is a fire job whose payload names no schedule, fire time or
// account, which no retry mends.
var errPayload = errors.New("schedules: a fire job's payload does not decode")

// errPublicPool refuses a fire on a stack that selects the public worker
// pool, where timed runs never run.
var errPublicPool = errors.New("schedules: the stack runs on the public worker pool")

// Handle is the fire job's handler. In one transaction that ends with
// CompleteTx it locks the schedule's stack, then the schedule, and acts on
// the fire time: a run schedule creates a TRACKED run on the stack's
// tracked commit with its custom runtime configuration, a task schedule
// a TASK of its command, and a delete schedule deletes the stack,
// destroying its resources first when asked. Each run is triggered by
// TriggeredBy. A fire time the schedule already acted on, and a schedule
// or stack deleted since, complete with no effect, so a job that runs
// twice fires once.
//
// A fire refused by the stack completes too, logged: one on the public
// worker pool, a disabled, locked or deleting stack, a stack that tracks
// no commit yet, and a delete the stack refuses. A cron schedule then
// keeps its next time; a one-shot schedule moves Postpone on, so it fires
// once the stack can run it.
//
// ref: decision 0011 § "Scheduling and cron"
// ref: decision 0008 § "Pools"
func (s *Service) Handle(ctx context.Context, j queue.Job) error {
	var f Fire
	if err := json.Unmarshal(j.Payload, &f); err != nil || f.Schedule.IsZero() || f.At.IsZero() || j.Account.IsZero() {
		//nolint:wrapcheck // the queue's verdict, which names the payload
		return queue.Permanent(fmt.Errorf("%w: %s", errPayload, j.Payload))
	}
	acct := kernel.AccountID{ULID: j.Account}
	//nolint:wrapcheck // each step in the transaction names itself
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		sc, err := s.store.Get(ctx, acct, f.Schedule, false)
		if errors.Is(err, ErrNotFound) {
			return s.jobs.CompleteTx(ctx, j)
		}
		if err != nil {
			return err
		}
		// The stack's row is locked before the schedule's, in the order a
		// stack's delete takes them, so the two never wait on each other.
		settings, err := s.stacks.LockForRun(ctx, acct, sc.Stack)
		if errors.Is(err, stacksapi.ErrNotFound) {
			return s.jobs.CompleteTx(ctx, j)
		}
		if err != nil {
			return err
		}
		sc, err = s.store.Firing(ctx, acct, f.Schedule)
		if errors.Is(err, ErrNotFound) {
			return s.jobs.CompleteTx(ctx, j)
		}
		if err != nil {
			return err
		}
		if sc.FiredAt != nil && !sc.FiredAt.Before(f.At) {
			return s.jobs.CompleteTx(ctx, j)
		}
		reason, err := s.fire(ctx, sc, settings)
		if err != nil {
			return err
		}
		var next *time.Time
		if reason != "" {
			log := s.log.With("account", acct, "schedule", sc.ID, "stack", sc.Stack, "kind", sc.Kind)
			if sc.Timestamp != nil {
				at := s.now().UTC().Add(Postpone)
				next = &at
				log = log.With("postponed_to", at)
			}
			log.Info("scheduled fire created nothing", "reason", reason)
		}
		if err := s.store.Fired(ctx, acct, sc.ID, f.At, next); err != nil {
			return err
		}
		return s.jobs.CompleteTx(ctx, j)
	})
}

// fire acts on sc for the stack whose settings, locked, are st, and
// answers why it created nothing when the stack refused, empty when it
// acted.
func (s *Service) fire(ctx context.Context, sc Schedule, st stacksapi.Settings) (string, error) {
	if sc.Kind == Delete {
		if st.WorkerPool == nil {
			return errPublicPool.Error(), nil
		}
		err := s.deletes.DeleteStack(ctx, sc.Account, sc.Stack, sc.DeleteResources, TriggeredBy(sc.ID))
		if refusal, ok := refused(err); ok {
			return refusal, nil
		}
		return "", err //nolint:wrapcheck // the stacks domain names the delete
	}
	commit := tracked(st)
	if commit == nil {
		return "the stack tracks no commit yet", nil
	}
	in := runsapi.CreateRequest{
		Account: sc.Account, Stack: sc.Stack, Type: kernel.RunTypeTracked,
		Commit: runsapi.Commit(*commit), TriggeredBy: TriggeredBy(sc.ID), Mode: runsapi.None,
		BeforeCreate: s.onPrivatePool(sc.Account, sc.Stack),
	}
	in.Commit.Branch = st.Branch
	switch sc.Kind {
	case Task:
		in.Type, in.Task = kernel.RunTypeTask, &kernel.Task{Command: sc.Command}
	default:
		in.RuntimeConfig, in.Environment = sc.RuntimeConfig, sc.Environment
		if sc.Name != "" {
			in.Note = fmt.Sprintf("Scheduled run %q.", sc.Name)
		}
	}
	_, err := s.creator.Create(ctx, in)
	return created(err)
}

// onPrivatePool is a run creation's admission check that refuses acct's
// stack with errPublicPool unless it selects a private worker pool.
func (s *Service) onPrivatePool(acct kernel.AccountID, stack kernel.ULID) func(context.Context) error {
	return func(ctx context.Context) error {
		// Create holds the stack's row, so the pool read here is the one
		// the run is created on.
		now, err := s.stacks.Settings(ctx, acct, stack)
		if err != nil {
			return err //nolint:wrapcheck // the stacks domain names the read
		}
		if now.WorkerPool == nil {
			return errPublicPool
		}
		return nil
	}
}

// created is the reason a run creation through runsapi.Creator created
// nothing, empty when it created a run, and the error that is not a
// refusal by the stack.
func created(err error) (string, error) {
	switch {
	case errors.Is(err, errPublicPool):
		return errPublicPool.Error(), nil
	case errors.Is(err, runsapi.ErrCreationRefused):
		return err.Error(), nil
	}
	return "", err //nolint:wrapcheck // the runs domain names the creation
}

// refused is a delete's refusal by the stack, as the log says it, and
// whether err is one: a stack protected from deletion, one whose destroy
// run cannot be created, and one whose destroy run is under way.
func refused(err error) (string, bool) {
	if _, ok := errors.AsType[*kernel.Invalid](err); ok {
		return err.Error(), true
	}
	if _, ok := errors.AsType[*stacksapi.Undestroyable](err); ok {
		return err.Error(), true
	}
	if errors.Is(err, stacksapi.ErrDeleting) {
		return err.Error(), true
	}
	return "", false
}

// discard is the logger of a service constructed without one.
var discard = slog.New(slog.DiscardHandler)
