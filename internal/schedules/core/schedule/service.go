package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Deps are what the service reads and writes through: the store, the
// database its writes run a transaction on, the stacks a schedule names
// and holds, the authorizer that decides a custom runtime configuration's
// extra action, the runs domain's check of that configuration, and the
// clock a cron schedule's next time is computed from; and, to fire, the
// queue its fire jobs run on, the runs domain's creation of a run and the
// stacks domain's delete of a stack, logging what a fire refused to Log.
// Drift detection keeps its configurations in Detections, reads a stack's
// state through States and whether its runs have ended through Ends.
type Deps struct {
	Store      Store
	Detections Detections
	DB         tx.Beginner
	Stacks     stacksapi.Stacks
	States     stacksapi.PolicySnapshots
	Authz      accessapi.Authorizer
	Runtime    runsapi.RuntimeConfigs
	Ends       runsapi.RunEnds
	Now        func() time.Time
	Jobs       Jobs
	Creator    runsapi.Creator
	Deletes    stacksapi.StackDeletes
	Log        *slog.Logger
}

// Service is the schedules domain's logic. Every write runs in one
// transaction with its audit entry, holding the stack it names, so no
// delete of the stack removes it first.
type Service struct {
	store      Store
	detections Detections
	db         tx.Beginner
	stacks     stacksapi.Stacks
	states     stacksapi.PolicySnapshots
	authz      accessapi.Authorizer
	runtime    runsapi.RuntimeConfigs
	ends       runsapi.RunEnds
	now        func() time.Time
	jobs       Jobs
	creator    runsapi.Creator
	deletes    stacksapi.StackDeletes
	log        *slog.Logger
}

// New returns the service over d.
func New(d Deps) *Service {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	log := d.Log
	if log == nil {
		log = discard
	}
	return &Service{
		store: d.Store, detections: d.Detections, db: d.DB, stacks: d.Stacks, states: d.States,
		authz: d.Authz, runtime: d.Runtime, ends: d.Ends, now: now,
		jobs: d.Jobs, creator: d.Creator, deletes: d.Deletes, log: log,
	}
}

var (
	_ stacksapi.StackSchedules = (*Service)(nil)
	_ stacksapi.StackGuard     = (*Service)(nil)
	_ runsapi.DriftHook        = (*Service)(nil)
)

// Denied is an action the caller may not perform, beyond the one the
// operation's route decided.
type Denied struct{ Action accessapi.Action }

func (d *Denied) Error() string { return fmt.Sprintf("you may not perform %s here", d.Action) }

// Missing is a stack or a schedule a request names that the account lacks,
// which answers as one that does not exist, by Kind.
type Missing struct{ Kind, ID string }

func (m *Missing) Error() string { return fmt.Sprintf("schedules: no %s %q", m.Kind, m.ID) }

// Get reads the schedule id of kind on p's account's stack slug. The route
// has decided SPACE_READ on the stack's space; a schedule of another kind
// or stack is missing.
func (s *Service) Get(ctx context.Context, p kernel.Principal, slug string, kind Kind, id string) (Schedule, error) {
	st, err := s.stack(ctx, p.AccountID, slug, false)
	if err != nil {
		return Schedule{}, err
	}
	return s.get(ctx, p.AccountID, st, kind, id, false)
}

// Create creates a schedule of kind on p's account's stack slug from in,
// holding the stack. The route has decided the kind's create action on
// the stack's space; a run's runtimeConfig also needs
// RUN_TRIGGER_WITH_CUSTOM_RUNTIME_CONFIG there, so a schedule grants no
// run a caller could not trigger by hand.
//
// ref: decision 0007 "Authorization"
func (s *Service) Create(ctx context.Context, p kernel.Principal, remoteIP, slug string, kind Kind, in Input) (Schedule, error) {
	base, err := s.check(kind, in)
	if err != nil {
		return Schedule{}, err
	}
	var out Schedule
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		st, err := s.stack(ctx, p.AccountID, slug, true)
		if err != nil {
			return err
		}
		sc := base
		if err := s.runtimeConfig(ctx, p, st, in, &sc); err != nil {
			return err
		}
		now := s.now().UTC()
		sc.Account, sc.ID, sc.Stack, sc.Kind = p.AccountID, kernel.NewULID(), st.ID, kind
		sc.CreatedAt, sc.UpdatedAt, sc.Version = now, now, 1
		if err := s.store.Create(ctx, sc); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		out = sc
		return s.store.Audit(ctx, entry(p, remoteIP, toCreate, st, sc)) //nolint:wrapcheck // as above
	})
	return out, err //nolint:wrapcheck // each step in the transaction names itself
}

// Update replaces the schedule id of kind on p's account's stack slug with
// in, when expect accepts its version, holding the stack. A run's
// runtimeConfig needs RUN_TRIGGER_WITH_CUSTOM_RUNTIME_CONFIG as Create's
// does; with KeepRuntimeConfig the one the schedule has stays.
func (s *Service) Update(ctx context.Context, p kernel.Principal, remoteIP, slug string, kind Kind, id string, expect kernel.Expect, in Input) (Schedule, error) {
	base, err := s.check(kind, in)
	if err != nil {
		return Schedule{}, err
	}
	var out Schedule
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		st, err := s.stack(ctx, p.AccountID, slug, true)
		if err != nil {
			return err
		}
		old, err := s.get(ctx, p.AccountID, st, kind, id, true)
		if err != nil {
			return err
		}
		if err := expect.Check(old.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		sc := base
		if in.KeepRuntimeConfig {
			sc.RuntimeConfig = old.RuntimeConfig
		} else if err := s.runtimeConfig(ctx, p, st, in, &sc); err != nil {
			return err
		}
		sc.Account, sc.ID, sc.Stack, sc.Kind = old.Account, old.ID, old.Stack, old.Kind
		sc.CreatedAt, sc.UpdatedAt, sc.Version = old.CreatedAt, s.now().UTC(), old.Version+1
		if err := s.store.Write(ctx, sc, in.KeepRuntimeConfig); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		out = sc
		return s.store.Audit(ctx, entry(p, remoteIP, toUpdate, st, sc)) //nolint:wrapcheck // as above
	})
	return out, err //nolint:wrapcheck // each step in the transaction names itself
}

// Delete deletes the schedule id of kind on p's account's stack slug, when
// expect accepts its version, and answers it as it was.
func (s *Service) Delete(ctx context.Context, p kernel.Principal, remoteIP, slug string, kind Kind, id string, expect kernel.Expect) (Schedule, error) {
	var out Schedule
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		st, err := s.stack(ctx, p.AccountID, slug, false)
		if err != nil {
			return err
		}
		sc, err := s.get(ctx, p.AccountID, st, kind, id, true)
		if err != nil {
			return err
		}
		if err := expect.Check(sc.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		if err := s.store.Delete(ctx, p.AccountID, sc.ID); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		out = sc
		return s.store.Audit(ctx, entry(p, remoteIP, toDelete, st, sc)) //nolint:wrapcheck // as above
	})
	return out, err //nolint:wrapcheck // each step in the transaction names itself
}

// check refuses in for a schedule of kind and answers the schedule it
// describes, its runtime configuration aside: a task's command as a task
// trigger's, a run's name with surrounding blanks trimmed and empty when
// it has none, and the timing rules of timing.
func (s *Service) check(kind Kind, in Input) (Schedule, error) {
	var errs []kernel.FieldError
	if kind == Task {
		errs = append(errs, kernel.Task{Command: in.Command}.Check("/command")...)
	}
	if kind != Run && in.RuntimeConfig != nil {
		errs = append(errs, kernel.FieldError{
			Pointer: "/runtimeConfig", Reason: kernel.ReasonRule,
			Message: "Only a scheduled run takes a runtime configuration.",
		})
	}
	out, err := timing(kind, in, s.now())
	if inv, ok := errors.AsType[*kernel.Invalid](err); ok {
		errs = append(errs, inv.Errors...)
	}
	if len(errs) > 0 {
		return Schedule{}, &kernel.Invalid{Detail: invalidDetail, Errors: errs}
	}
	switch kind {
	case Run:
		out.Name = strings.TrimSpace(in.Name)
	case Task:
		out.Command = in.Command
	case Delete:
		out.DeleteResources = in.DeleteResources
	}
	return out, nil
}

// runtimeConfig sets sc's runtime configuration from in's, which needs
// RUN_TRIGGER_WITH_CUSTOM_RUNTIME_CONFIG on st's space and is checked as
// a run trigger's for st's vendor; none clears it.
func (s *Service) runtimeConfig(ctx context.Context, p kernel.Principal, st stacksapi.Stack, in Input, sc *Schedule) error {
	sc.RuntimeConfig, sc.Environment = nil, nil
	if in.RuntimeConfig == nil {
		return nil
	}
	const action = accessapi.ActionRunTriggerWithCustomRuntimeConfig
	allowed, err := s.authz.Authorize(ctx, p, action, st.Space)
	if err != nil {
		return err //nolint:wrapcheck // the authorizer names the decision
	}
	if !allowed {
		return &Denied{Action: action}
	}
	settings, err := s.stacks.Settings(ctx, st.Account, st.ID)
	if err != nil {
		return err //nolint:wrapcheck // the stacks domain names the read
	}
	checked, err := s.runtime.Check(in.RuntimeConfig, settings.Vendor)
	if err != nil {
		return err //nolint:wrapcheck // the runs domain names each refused setting
	}
	sc.RuntimeConfig, sc.Environment = checked.Stored, checked.Environment
	return nil
}

// stack reads acct's stack slug, held for the caller's transaction when
// hold is set; a *Missing when acct lacks it.
func (s *Service) stack(ctx context.Context, acct kernel.AccountID, slug string, hold bool) (stacksapi.Stack, error) {
	st, err := s.stacks.BySlug(ctx, acct, slug)
	if err == nil && hold {
		err = s.stacks.Hold(ctx, acct, st.ID)
	}
	if errors.Is(err, stacksapi.ErrNotFound) {
		return stacksapi.Stack{}, &Missing{Kind: "stack", ID: slug}
	}
	return st, err //nolint:wrapcheck // the stacks domain names the read
}

// get reads acct's schedule id of kind on st, locked when lock is set; a
// *Missing when acct lacks it or it is another stack's or kind's.
func (s *Service) get(ctx context.Context, acct kernel.AccountID, st stacksapi.Stack, kind Kind, id string, lock bool) (Schedule, error) {
	missing := &Missing{Kind: "scheduled " + string(kind), ID: id}
	ulid, err := kernel.ParseULID(id)
	if err != nil {
		return Schedule{}, missing
	}
	sc, err := s.store.Get(ctx, acct, ulid, lock)
	if errors.Is(err, ErrNotFound) || err == nil && (sc.Stack != st.ID || sc.Kind != kind) {
		return Schedule{}, missing
	}
	return sc, err //nolint:wrapcheck // the store names the read
}

// Public is sc's runtime configuration as the API's RuntimeConfig, as
// JSON; nil when it sets none.
func (s *Service) Public(sc Schedule) (json.RawMessage, error) {
	if sc.RuntimeConfig == nil {
		return nil, nil
	}
	out, err := s.runtime.Public(sc.RuntimeConfig)
	if err != nil {
		return nil, fmt.Errorf("schedules: runtime configuration of %s: %w", sc.ID, err)
	}
	return out, nil
}

// Schedules reads each of stacks' schedules as the stack view shows them,
// keyed by stack ID, runs first, then tasks, then deletes, each by
// creation.
func (s *Service) Schedules(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID][]stacksapi.Schedule, error) {
	out := map[kernel.ULID][]stacksapi.Schedule{}
	if len(stacks) == 0 {
		return out, nil
	}
	all, err := s.store.ByStacks(ctx, acct, stacks)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	order := []Kind{Run, Task, Delete}
	for stack, ss := range all {
		slices.SortStableFunc(ss, func(a, b Schedule) int {
			return slices.Index(order, a.Kind) - slices.Index(order, b.Kind)
		})
		for _, sc := range ss {
			public, err := s.Public(sc)
			if err != nil {
				return nil, err
			}
			out[stack] = append(out[stack], sc.Projection(public))
		}
	}
	return out, nil
}

// LostOnMove lists nothing: a schedule moves with its stack.
func (*Service) LostOnMove(context.Context, stacksapi.StackMove) ([]string, error) {
	return nil, nil
}

// Deleting deletes the stack's schedules and its drift detection
// configuration, which mean nothing without it.
func (s *Service) Deleting(ctx context.Context, st stacksapi.Stack) error {
	if err := s.store.DeleteStack(ctx, st.Account, st.ID); err != nil {
		return err //nolint:wrapcheck // the store names the write
	}
	return s.detections.DeleteDetection(ctx, st.Account, st.ID) //nolint:wrapcheck // as above
}

// The audit trail's resource types of the schedule kinds.
//
// ref: decision 0015 § "Audit trail"
var resources = map[Kind]string{
	Run: "SCHEDULED_RUN", Task: "SCHEDULED_TASK", Delete: "SCHEDULED_DELETE",
}

// change is what a call did to a schedule, as the audit trail's event type.
type change string

const (
	toCreate change = "CREATE"
	toUpdate change = "UPDATE"
	toDelete change = "DELETE"
)

var actions = map[Kind]map[change]string{
	Run:    {toCreate: audit.ScheduledRunCreate, toUpdate: audit.ScheduledRunUpdate, toDelete: audit.ScheduledRunDelete},
	Task:   {toCreate: audit.ScheduledTaskCreate, toUpdate: audit.ScheduledTaskUpdate, toDelete: audit.ScheduledTaskDelete},
	Delete: {toCreate: audit.ScheduledDeleteCreate, toUpdate: audit.ScheduledDeleteUpdate, toDelete: audit.ScheduledDeleteDelete},
}

// entry is the audit entry of what p did to sc of the stack st, from
// remoteIP: the resource names the schedule and its stack.
func entry(p kernel.Principal, remoteIP string, done change, st stacksapi.Stack, sc Schedule) kernel.AuditEntry {
	// Both fields are strings, so the metadata always encodes.
	meta, _ := json.Marshal(struct {
		ID    string `json:"id"`
		Stack string `json:"stackId"`
	}{sc.ID.String(), st.Slug})
	return kernel.AuditEntry{
		AccountID: p.AccountID.ULID,
		Actor:     audit.ActorOf(p),
		Action:    actions[sc.Kind][done],
		EventType: string(done),
		AffectedResource: kernel.AuditResource{
			Type: resources[sc.Kind], ID: sc.ID.String(), Metadata: meta,
		},
		RemoteIP: remoteIP,
	}
}
