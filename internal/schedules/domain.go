package schedules

import (
	"context"
	"log/slog"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	scheduleshttp "github.com/weaveplatform/infraweave/internal/schedules/adapters/http"
	"github.com/weaveplatform/infraweave/internal/schedules/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/schedules/core/schedule"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Stream is the schedules domain's migration stream.
func Stream() migrate.Stream { return postgres.Stream() }

// Held are the schedules columns that hold other domains' rows, for the
// nightly orphan count.
func Held() []integrity.Held { return postgres.Held() }

// SealedColumns are the schedules domain's sealed columns.
func SealedColumns() []crypt.Column { return postgres.SealedColumns() }

// Deps are what the schedules domain takes from the platform and the
// domains below it: the database, the keys a scheduled run's runtime
// variables are sealed under, the stacks a schedule names and holds, the
// authorizer that decides a custom runtime configuration's extra action,
// the runs domain's check of that configuration, and the clock a cron
// schedule's next time is computed from, time.Now when nil. Firing takes
// the queue its fire jobs run on, the runs domain's creation of a
// scheduled run or task, the stacks domain's delete of a stack, and the
// logger a fire that created nothing is logged to. Drift detection reads a
// stack's state through States and whether the runs it created have ended
// through Ends.
type Deps struct {
	DB      postgres.DB
	Keys    postgres.Sealer
	Stacks  stacksapi.Stacks
	States  stacksapi.PolicySnapshots
	Authz   accessapi.Authorizer
	Runtime runsapi.RuntimeConfigs
	Ends    runsapi.RunEnds
	Now     func() time.Time
	Jobs    schedule.Jobs
	Creator runsapi.Creator
	Deletes stacksapi.StackDeletes
	Log     *slog.Logger
}

// Domain is the schedules domain, constructed once per process.
type Domain struct {
	svc   *schedule.Service
	store *postgres.Store
	api   scheduleshttp.Server
}

// New constructs the domain on d.
func New(d Deps) *Domain {
	store := postgres.New(d.DB, d.Keys)
	svc := schedule.New(schedule.Deps{
		Store: store, Detections: store, DB: d.DB, Stacks: d.Stacks, States: d.States, Authz: d.Authz,
		Runtime: d.Runtime, Ends: d.Ends, Now: d.Now,
		Jobs: d.Jobs, Creator: d.Creator, Deletes: d.Deletes, Log: d.Log,
	})
	return &Domain{svc: svc, store: store, api: scheduleshttp.New(svc)}
}

// PurgeBatch is how many rows one statement of Purge deletes, so no
// transaction holds an account's every schedule at once.
const PurgeBatch = 500

// Purge deletes the deleted account acct's schedules, PurgeBatch rows at a
// time. internal/app runs it for each accessapi.Deleted; a purge stopped
// part way keeps what it deleted, and running it again finishes.
func (d *Domain) Purge(ctx context.Context, acct kernel.AccountID) error {
	for {
		done, err := d.store.Purge(ctx, acct, PurgeBatch)
		if err != nil || done {
			return err //nolint:wrapcheck // the store names the purge
		}
	}
}

// Sources are the scheduled_jobs and drift_detection tables as the
// scheduler's ticker fires them: each due schedule or drift detection
// configuration enqueues one fire job however many replicas tick.
func (d *Domain) Sources() []cron.Source { return []cron.Source{d.svc.Source(), d.svc.DriftSource()} }

// Jobs are the fire jobs' registrations, which the scheduler runs only for
// an account whose entitlement includes scheduling, for a schedule, or
// drift detection, for a drift detection configuration.
func (d *Domain) Jobs() []queue.Registration {
	return []queue.Registration{
		{Kind: schedule.FireKind, Handler: d.svc.Handle, Options: queue.HandlerOptions{Feature: schedule.Feature}},
		{Kind: schedule.DriftKind, Handler: d.svc.HandleDrift, Options: queue.HandlerOptions{Feature: schedule.DriftFeature}},
	}
}

// DriftHook is the domain's runsapi.DriftHook, which internal/app binds
// in the runs domain: a drift detection run that finds drift on a stack
// whose configuration reconciles creates the tracked run that repairs it.
func (d *Domain) DriftHook() runsapi.DriftHook { return d.svc }

// StackGuard is the domain's say in the stacks domain's stack deletes and
// moves, which internal/app registers there.
func (d *Domain) StackGuard() stacksapi.StackGuard { return d.svc }

// Schedules is the stack view's reader of each stack's schedules, the
// back edge internal/app binds in the stacks domain.
func (d *Domain) Schedules() stacksapi.StackSchedules { return d.svc }

// SchedulesAPI is the domain's partial of the API's strict server, which
// internal/app embeds under this alias.
type SchedulesAPI = scheduleshttp.Server

// API is the domain's partial of the API's strict server; a nil domain's
// is the zero partial, for tests that construct none.
func (d *Domain) API() SchedulesAPI {
	if d == nil {
		return SchedulesAPI{}
	}
	return d.api
}
