package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// DriftKind is the job a due drift detection configuration's fire time
// enqueues on the scheduler queue. Its unique key names the stack and the
// fire time with policy Ignore, as FireKind's names its schedule, so
// however many tickers find the row due, one job fires it.
//
// ref: decision 0011 § "Scheduling and cron"
var DriftKind = queue.Kind{Name: "schedules.drift", Queue: queue.Scheduler, Policy: queue.Ignore}

// DriftFeature is the feature an organization's entitlement must include
// for its drift detection to fire; the queue completes the fire job of an
// account without it as skipped, so a downgraded organization's
// configurations keep their times and fire again from the next one after
// an upgrade.
//
// ref: decision 0021 § "Downgrade and upgrade"
const DriftFeature = "drift-detection"

// DriftFire is a drift fire job's payload: the stack whose configuration
// fired and the fire time it was due at. The job's account is the
// stack's.
type DriftFire struct {
	Stack kernel.ULID `json:"stack"`
	At    time.Time   `json:"at"`
}

// DriftTriggeredBy is what the drift detection runs of the stack slug,
// and the tracked runs that reconcile them, record as their trigger.
func DriftTriggeredBy(slug string) string { return "drift-detection/" + slug }

// finished is the stack state a drift detection fires in unless its
// configuration ignores the state.
const finished = kernel.StackState(kernel.RunStateFinished)

// DriftSource is the drift_detection table as the scheduler's ticker
// fires it.
type DriftSource struct{ s *Service }

var _ cron.Source = DriftSource{}

// DriftSource is the service's due drift detection configurations as a
// cron.Source.
func (s *Service) DriftSource() DriftSource { return DriftSource{s} }

// Name labels the source in the ticker's logs.
func (DriftSource) Name() string { return "drift_detection" }

// Fire fires up to limit due configurations in the ticker's transaction
// on ctx, as Source.Fire fires schedules: it locks them, enqueues each
// one's fire job at the fire time it was due, and moves each to its first
// fire time after now, so a configuration that missed several times fires
// once. A stored cron expression or zone this binary no longer reads
// stops its configuration, logged.
//
// ref: decision 0011 § "Scheduling and cron"
func (src DriftSource) Fire(ctx context.Context, limit int) (int, error) {
	s := src.s
	now := s.now().UTC()
	due, err := s.detections.DueDetections(ctx, now, limit)
	if err != nil {
		return 0, err //nolint:wrapcheck // the store names the read
	}
	next := make([]Next, 0, len(due))
	for _, d := range due {
		at := d.NextFire.UTC()
		if _, err := s.jobs.EnqueueTx(ctx, DriftKind, DriftFire{Stack: d.Stack, At: at},
			queue.Account(d.Account.ULID), queue.UniqueKey(fireKey(d.Stack, at))); err != nil {
			return 0, fmt.Errorf("schedules: fire the drift detection of %s: %w", d.Stack, err)
		}
		n := Next{Account: d.Account, ID: d.Stack}
		if at, err := following(d.Cron, d.Timezone, now); err != nil {
			s.log.Warn("drift detection stopped: its timing no longer parses",
				"account", d.Account, "stack", d.Stack, "error", err)
		} else {
			n.At = &at
		}
		next = append(next, n)
	}
	if len(next) > 0 {
		if err := s.detections.AdvanceDetections(ctx, next); err != nil {
			return 0, err //nolint:wrapcheck // the store names the write
		}
	}
	return len(due), nil
}

// errDetecting refuses a fire while the configuration's last run, a
// detection or its reconciliation, has not ended.
var errDetecting = errors.New("schedules: a drift detection or its reconciliation is in progress")

// HandleDrift is the drift fire job's handler. In one transaction that
// ends with CompleteTx it locks the stack, then its configuration, and
// creates a PROPOSED drift detection run on the stack's tracked commit
// through runsapi.Creator, triggered by DriftTriggeredBy, admitted only
// while the stack selects a private worker pool; it records the fire time
// and the run, so a job that runs twice fires once. A fire time the
// configuration already acted on, and a configuration or stack deleted
// since, complete with no effect.
//
// A fire that creates nothing completes too, logged: on the public worker
// pool; while the last run it created, a detection or its
// reconciliation, has not ended; on a stack whose state is not FINISHED
// unless the configuration ignores the state, which then admits every
// state; on a stack that tracks no commit yet; and on a stack that refuses
// the run, disabled, locked or deleting. The configuration keeps its next
// time.
//
// ref: decision 0011 § "Scheduling and cron"
// ref: decision 0008 § "Claiming runs"
// ref: capture C163
func (s *Service) HandleDrift(ctx context.Context, j queue.Job) error {
	var f DriftFire
	if err := json.Unmarshal(j.Payload, &f); err != nil || f.Stack.IsZero() || f.At.IsZero() || j.Account.IsZero() {
		//nolint:wrapcheck // the queue's verdict, which names the payload
		return queue.Permanent(fmt.Errorf("%w: %s", errPayload, j.Payload))
	}
	acct := kernel.AccountID{ULID: j.Account}
	//nolint:wrapcheck // each step in the transaction names itself
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		// The stack's row is locked before the configuration's, in the
		// order a stack's delete takes them.
		settings, err := s.stacks.LockForRun(ctx, acct, f.Stack)
		if errors.Is(err, stacksapi.ErrNotFound) {
			return s.jobs.CompleteTx(ctx, j)
		}
		if err != nil {
			return err
		}
		d, err := s.detections.GetDetection(ctx, acct, f.Stack, true)
		if errors.Is(err, ErrNotFound) {
			return s.jobs.CompleteTx(ctx, j)
		}
		if err != nil {
			return err
		}
		if d.FiredAt != nil && !d.FiredAt.Before(f.At) {
			return s.jobs.CompleteTx(ctx, j)
		}
		run, reason, err := s.detect(ctx, d, settings)
		if err != nil {
			return err
		}
		if reason != "" {
			s.log.Info("drift detection created nothing", "account", acct, "stack", d.Stack,
				"reason", reason)
		}
		if err := s.detections.DetectionFired(ctx, acct, d.Stack, f.At, run); err != nil {
			return err
		}
		return s.jobs.CompleteTx(ctx, j)
	})
}

// detect creates d's drift detection run on the stack whose settings,
// locked, are st, and answers it, or why it created none when the stack
// refused.
func (s *Service) detect(ctx context.Context, d Detection, st stacksapi.Settings) (*kernel.ULID, string, error) {
	if st.WorkerPool == nil {
		return nil, errPublicPool.Error(), nil
	}
	if d.Run != nil {
		busy, err := s.notEnded(ctx, d.Account, []kernel.ULID{*d.Run})
		if err != nil {
			return nil, "", err
		}
		if busy[*d.Run] {
			return nil, errDetecting.Error(), nil
		}
	}
	if !d.IgnoreState {
		snap, err := s.states.PolicySnapshot(ctx, d.Account, d.Stack)
		if err != nil {
			return nil, "", err //nolint:wrapcheck // the stacks domain names the read
		}
		if snap.State != finished {
			return nil, fmt.Sprintf("the stack is %s, not %s, and the configuration does not ignore its state",
				snap.State, finished), nil
		}
	}
	commit := tracked(st)
	if commit == nil {
		return nil, "the stack tracks no commit yet", nil
	}
	in := runsapi.CreateRequest{
		Account: d.Account, Stack: d.Stack, Type: kernel.RunTypeProposed, DriftDetection: true,
		Commit: runsapi.Commit(*commit), TriggeredBy: DriftTriggeredBy(st.Slug), Mode: runsapi.None,
		BeforeCreate: s.onPrivatePool(d.Account, d.Stack),
	}
	in.Commit.Branch = st.Branch
	run, err := s.creator.Create(ctx, in)
	if reason, err := created(err); reason != "" || err != nil {
		return nil, reason, err
	}
	return &run.ID, "", nil
}

// tracked is the commit a run of the stack whose settings are st works on:
// its tracked commit, else its branch head, nil when it knows neither.
func tracked(st stacksapi.Settings) *stacksapi.Commit {
	if st.TrackedCommit != nil {
		return st.TrackedCommit
	}
	return st.TrackedBranchHead
}

// Finished is the runs domain's runsapi.DriftHook: in the transaction
// that finishes a drift detection run that found drift, it creates the
// TRACKED run that reconciles it when the stack's configuration asks for
// one, triggered by DriftTriggeredBy and recorded as the configuration's
// run. The run is created on the stack's tracked commit, which must still
// be the one the detection planned: a commit tracked since then reaches
// the stack through its own run, and a reconciliation of the older one
// would undo it. It obeys autodeploy and plan and trigger policies as a
// tracked run triggered by hand does. A stack that refuses the run is
// logged, as is a commit tracked since; a stack or configuration deleted
// since, and a run that found no drift, change nothing.
//
// ref: decision 0008 § "Phases, reports and the plan decision"
func (s *Service) Finished(ctx context.Context, drift runsapi.Drift) error {
	if len(drift.Addresses) == 0 {
		return nil
	}
	st, err := s.stacks.LockForRun(ctx, drift.Account, drift.Stack)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck // the stacks domain names the read
	}
	d, err := s.detections.GetDetection(ctx, drift.Account, drift.Stack, true)
	if errors.Is(err, ErrNotFound) || err == nil && !d.Reconcile {
		return nil
	}
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	log := s.log.With("account", drift.Account, "stack", drift.Stack, "run", drift.Run)
	commit := tracked(st)
	if commit == nil || commit.Hash != drift.Commit {
		log.Info("drift not reconciled: the stack's tracked commit changed during detection")
		return nil
	}
	in := runsapi.CreateRequest{
		Account: drift.Account, Stack: drift.Stack, Type: kernel.RunTypeTracked,
		Commit: runsapi.Commit(*commit), TriggeredBy: DriftTriggeredBy(st.Slug), Mode: runsapi.None,
		BeforeCreate: s.onPrivatePool(drift.Account, drift.Stack),
		Note:         fmt.Sprintf("Reconciles the drift run %s found.", drift.Run),
	}
	in.Commit.Branch = st.Branch
	run, err := s.creator.Create(ctx, in)
	reason, err := created(err)
	if err != nil {
		return err
	}
	if reason != "" {
		log.Info("drift not reconciled", "reason", reason)
		return nil
	}
	return s.detections.DetectionRun(ctx, drift.Account, drift.Stack, run.ID) //nolint:wrapcheck // the store names the write
}
