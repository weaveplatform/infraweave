package workers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	workerapi "github.com/weaveplatform/infraweave/internal/platform/gen/worker"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	"github.com/weaveplatform/infraweave/internal/platform/sql/notify"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	workershttp "github.com/weaveplatform/infraweave/internal/workers/adapters/http"
	"github.com/weaveplatform/infraweave/internal/workers/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/workers/adapters/protocol"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
	"github.com/weaveplatform/infraweave/internal/workers/core/images"
	"github.com/weaveplatform/infraweave/internal/workers/core/pool"
	"github.com/weaveplatform/infraweave/internal/workers/core/sample"
	"github.com/weaveplatform/infraweave/internal/workers/core/worker"
)

// Stream is the domain's migration stream, which internal/app registers
// after access'.
func Stream() migrate.Stream { return postgres.Stream() }

// Held are the workers columns that hold other domains' rows, for the
// nightly orphan count.
func Held() []integrity.Held { return postgres.Held() }

// Keys are the workers domain's rows other domains hold, for the nightly
// orphan count.
func Keys() []integrity.Key { return postgres.Keys() }

// SealedColumns are the workers domain's sealed columns.
func SealedColumns() []crypt.Column { return postgres.SealedColumns() }

// Entity is the kind of entity the access domain's middleware finds a
// space for, as the API's x-infraweave-subject names it: a pool, in its
// own space.
const Entity = "worker_pool"

// Settings are the workers domain's: PollTimeoutMax, the longest a
// worker's poll is held, worker.poll_timeout_max, OfflineAfter, how long
// a worker goes unseen before the reap marks it offline,
// worker.offline_after, and Samples, worker.samples.
//
// ref: decision 0008 § "Configuration"
type Settings struct {
	PollTimeoutMax time.Duration      `mapstructure:"poll_timeout_max"`
	OfflineAfter   time.Duration      `mapstructure:"offline_after"`
	Samples        SampleSettings     `mapstructure:"samples"`
	PublicPool     PublicPoolSettings `mapstructure:"public_pool"`
}

// SampleSettings are the pool samples': Retention, how long a sample is
// kept, worker.samples.retention.
//
// ref: decision 0008 § "Pool samples"
type SampleSettings struct {
	Retention time.Duration `mapstructure:"retention"`
}

// DefaultSettings hold a poll for at most two minutes, the longest a
// launcher asks for, mark a worker offline after three default polls go
// unseen, and keep a pool's samples for 35 days.
func DefaultSettings() Settings {
	return Settings{
		PollTimeoutMax: worker.MaxWait, OfflineAfter: worker.DefaultOfflineAfter,
		Samples:    SampleSettings{Retention: sample.DefaultRetention},
		PublicPool: defaultPublicPoolSettings(),
	}
}

// ErrConfig reports a workers setting the server could not start with.
var ErrConfig = errors.New("invalid worker configuration")

// Validate rejects a poll timeout shorter than the shortest hold a
// launcher may ask for, an offline_after no longer than the longest
// hold, which would mark a worker offline while its poll is held, and a
// sample retention under a minute, which would delete each sample as it
// is written.
func (s Settings) Validate() error {
	if s.PollTimeoutMax < worker.MinWait {
		return fmt.Errorf("%w: worker.poll_timeout_max %s is under %s", ErrConfig,
			s.PollTimeoutMax, worker.MinWait)
	}
	if s.OfflineAfter <= s.PollTimeoutMax {
		return fmt.Errorf("%w: worker.offline_after %s is not greater than "+
			"worker.poll_timeout_max %s", ErrConfig, s.OfflineAfter, s.PollTimeoutMax)
	}
	if s.Samples.Retention < time.Minute {
		return fmt.Errorf("%w: worker.samples.retention %s is under %s", ErrConfig,
			s.Samples.Retention, time.Minute)
	}
	return s.PublicPool.Validate()
}

// RegisterEvents registers the kinds the domain appends with their schemas.
func RegisterEvents(kinds *outbox.Kinds) error {
	return kinds.Register(workersapi.WorkerUpdatedKind, workersapi.WorkerUpdatedVersion, workersapi.WorkerUpdatedSchema) //nolint:wrapcheck // names the kind
}

// DB is the pool the domain queries and begins its transactions on.
type DB interface {
	tx.Querier
	tx.Beginner
}

// Deps are what the workers domain takes from the platform and the
// domains below it: the database, the keys the pool CA's key is sealed
// under, the spaces a pool lives in and holds, the authorizer that
// decides the checks beyond each route's and a pool's allowedActions,
// Public, the server's public URL, which a pool token names, the tokens
// the worker API mints, the entitlements a new worker is
// counted against, Events, which a private worker's changes are appended to
// (none when nil), Version, the server's version, which a launcher's
// must match to its minor version or the one before, PollMax, the
// longest a worker's poll is held, the reap's OfflineAfter,
// worker.offline_after, and LostAfter, run.lost_after, PreparingTimeout,
// the preparing timeout of a pool that sets none,
// run.preparing_timeout_default, SampleRetention, worker.samples.retention,
// and the log a refused worker credential and each reap are recorded in.
// A zero duration takes the default.
type Deps struct {
	PublicPool       PublicPoolSettings
	DB               DB
	Keys             postgres.Sealer
	Spaces           accessapi.Spaces
	Authz            accessapi.Authorizer
	Public           string
	Tokens           accessapi.Tokens
	Features         worker.Limits
	Quotas           workershttp.Quotas
	Events           worker.Events
	Version          string
	PollMax          time.Duration
	OfflineAfter     time.Duration
	LostAfter        time.Duration
	PreparingTimeout time.Duration
	SampleRetention  time.Duration
	Log              *slog.Logger
	Now              func() time.Time
}

// Domain is the workers domain, constructed once per process.
type Domain struct {
	store   *postgres.Store
	svc     *pool.Service
	workers *worker.Service
	samples *sample.Service
	api     workershttp.Server
	log     *slog.Logger
}

// New constructs the domain on d.
func New(d Deps) *Domain {
	store := postgres.New(d.DB, d.Keys).Serving(worker.ParseRelease(d.Version))
	svc := pool.New(pool.Deps{
		Store: store, DB: d.DB, Spaces: d.Spaces, Authz: d.Authz,
		Public: d.Public, PreparingTimeout: d.PreparingTimeout, Now: d.Now,
	})
	wk := worker.New(worker.Deps{
		PublicRegistries:       d.PublicPool.AllowedRegistries,
		PublicPoolEnabled:      d.PublicPool.Enabled,
		PublicPreparingTimeout: d.PublicPool.PreparingTimeout,
		Store:                  store, DB: d.DB, Tokens: d.Tokens, Limits: d.Features, Events: d.Events, Version: d.Version,
		PollMax: d.PollMax, OfflineAfter: d.OfflineAfter, LostAfter: d.LostAfter,
		PreparingTimeout: d.PreparingTimeout, Now: d.Now,
	})
	log := d.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	samples := sample.New(sample.Deps{Store: store, Retention: d.SampleRetention, Now: d.Now})
	return &Domain{
		store: store, svc: svc, workers: wk, samples: samples, log: log,
		api: workershttp.New(svc, images.New(store, d.DB), wk, d.Authz, d.Spaces).WithOptions(workershttp.Options{
			Quotas: d.Quotas, PublicEnabled: d.PublicPool.Enabled,
			Egress: d.PublicPool.OutgoingIPAddresses, EgressIPv6: d.PublicPool.OutgoingIPv6CIDRs, Samples: samples,
		}),
	}
}

// Protocol is the worker API's strict server, which internal/app mounts
// behind the controls of every API surface: a launcher's registration,
// polls and exit. A nil domain's answers 501 to each, for tests that
// construct none.
//
// ref: decision 0008 § "The worker API"
func (d *Domain) Protocol() workerapi.StrictServerInterface {
	if d == nil {
		return workerapi.UnimplementedStrict{}
	}
	return protocol.New(d.workers, d.log)
}

// PollHold is the longest a worker's poll is held, worker.poll_timeout_max
// within the longest hold a launcher may ask for, which internal/app lets
// the poll's response outlive the listener's write timeout by. A nil
// domain's is that longest hold.
//
// ref: decision 0003 § "API surfaces"
func (d *Domain) PollHold() time.Duration {
	if d == nil {
		return worker.MaxWait
	}
	return d.workers.LongestHold()
}

// WatchPolls ends the holds of this replica's held polls until ctx ends,
// from sub, a subscription to infraweave_runs: a pool's ID wakes the
// pool's polls, a workersapi.Waiting payload one of them, and a Resync,
// after which messages may have been lost, all of them. Each woken poll
// rereads its worker and claims a run when idle.
func (d *Domain) WatchPolls(ctx context.Context, sub *notify.Subscription) {
	watchPolls(ctx, d.workers, sub.C)
}

// StopPolls answers this replica's held polls at once, and later ones
// without a hold, which internal/app calls as the shutdown begins.
func (d *Domain) StopPolls() { d.workers.Stop() }

func watchPolls(ctx context.Context, svc *worker.Service, msgs <-chan notify.Message) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-msgs:
			pool, _, one := strings.Cut(m.Payload, "/")
			id, err := kernel.ParseULID(pool)
			switch {
			case m.Resync:
				svc.WakeAll()
			case m.Payload == workersapi.PublicWaiting:
				svc.WakePublic()
			case err != nil:
			case one:
				svc.WakeOne(id)
			default:
				svc.Wake(id)
			}
		}
	}
}

// PurgeBatch is how many rows one statement of Purge deletes, so no
// transaction holds an account's every pool and worker at once.
const PurgeBatch = 500

// Purge deletes the deleted account acct's runner images, pools, workers
// and nonces, PurgeBatch rows at a time. internal/app runs it for each
// accessapi.Deleted; a purge stopped part way keeps what it deleted, and
// running it again finishes.
func (d *Domain) Purge(ctx context.Context, acct kernel.AccountID) error {
	for {
		done, err := d.svc.Purge(ctx, acct, PurgeBatch)
		if err != nil || done {
			return err //nolint:wrapcheck // the store names the purge
		}
	}
}

// BindScheduler binds the runs domain's workersapi.Scheduler, a back
// edge internal/app binds after it constructs that domain, which polls
// claim runs through and the pool samples count queued runs through.
func (d *Domain) BindScheduler(s workersapi.Scheduler) {
	d.workers.BindScheduler(s)
	d.samples.Bind(s)
}

// BindReports binds the runs domain's workersapi.Reports, a back edge
// internal/app binds after it constructs that domain, which a claimed
// run's reports and uploads go to.
func (d *Domain) BindReports(r workersapi.Reports) { d.workers.BindReports(r) }

// BindLiveness binds the runs domain's workersapi.Liveness, a back edge
// internal/app binds after it constructs that domain, which the reap and
// a poll that reports an ended container fail runs through.
func (d *Domain) BindLiveness(l workersapi.Liveness) { d.workers.BindLiveness(l) }

// BindPoolAssignments binds the runs reader protecting ownership release and
// reset of private and public pools.
func (d *Domain) BindPoolAssignments(r workersapi.PoolAssignments) {
	d.svc.BindPoolAssignments(r)
	d.workers.BindAssignments(r)
}

// BindProjections binds the runs domain's workersapi.Queues and the
// stacks domain's workersapi.Users, back edges internal/app binds after it
// constructs those domains, which a pool's and the public pool's
// projections count runs and stacks through.
func (d *Domain) BindProjections(q workersapi.Queues, u workersapi.Users) { d.api.Bind(q, u) }

// BindNotificationCounts binds the events domain's count of each pool's open
// notifications, a back edge internal/app binds after it constructs that
// domain; until then a pool answers none.
func (d *Domain) BindNotificationCounts(n kernel.NotificationCounts) { d.api.BindNotificationCounts(n) }

// BindSignals binds the runs domain's workersapi.Signals, a back edge
// internal/app binds after it constructs that domain, which a busy
// worker's poll delivers its run's stop or kill through.
func (d *Domain) BindSignals(s workersapi.Signals) { d.workers.BindSignals(s) }

// Reap is worker.reap, the pass that marks silent workers offline, deletes
// lost ones and fails their runs, and fails overdue preparations. It runs
// on the scheduler queue with the run timers, so a long maintenance job
// never delays it, with policy Ignore, so a slow reap never overlaps the
// next.
//
// ref: decision 0008 § "Liveness: offline workers and lost runs"
// ref: decision 0011 § "Scheduling and cron"
var Reap = queue.Kind{
	Name:   "worker.reap",
	Queue:  queue.Scheduler,
	Policy: queue.Ignore,
}

// ReapEvery is how often worker.reap runs, once across the replicas.
const ReapEvery = 30 * time.Second

// Sample is worker.sample, the pass that writes each pool's sample for
// the minute and deletes the expired ones. It runs on the scheduler queue
// beside worker.reap, with policy Ignore, so a slow prune never overlaps
// the next pass.
//
// ref: decision 0008 § "Pool samples"
// ref: decision 0011 § "Scheduling and cron"
var Sample = queue.Kind{
	Name:   "worker.sample",
	Queue:  queue.Scheduler,
	Policy: queue.Ignore,
}

// SampleEvery is how often worker.sample runs, once across the replicas:
// the samples' resolution.
const SampleEvery = time.Minute

// Cron is the domain's periodic tasks: worker.reap, which logs what each
// pass did when it did anything, and worker.sample.
func (d *Domain) Cron() []cron.Task {
	return []cron.Task{{
		Kind:  Reap,
		Every: ReapEvery,
		Handler: func(ctx context.Context, _ queue.Job) error {
			r, err := d.workers.Reap(ctx)
			if r != (worker.Reaped{}) {
				d.log.InfoContext(ctx, "workers reaped", "offline", r.Offline, "lost", r.Lost,
					"lost_runs", r.LostRuns, "overdue_runs", r.Overdue)
			}
			return err //nolint:wrapcheck // the store or the runs domain names it
		},
	}, {
		Kind:  Sample,
		Every: SampleEvery,
		Handler: func(ctx context.Context, _ queue.Job) error {
			r, err := d.samples.Sample(ctx)
			d.log.DebugContext(ctx, "worker pools sampled", "written", r.Written,
				"pruned", r.Pruned)
			return err //nolint:wrapcheck // the store or the runs domain names it
		},
	}}
}

// Samples is what other domains read of the pools' samples, which
// internal/app hands the domains that assess and report usage.
func (d *Domain) Samples() workersapi.Samples { return d.samples }

// AccountSamples is what the worker usage assessment reads.
func (d *Domain) AccountSamples() workersapi.AccountSamples { return d.samples }

// AccountWorkers reads how many private workers an account had registered,
// for the usage the runs domain reports.
func (d *Domain) AccountWorkers() workersapi.AccountWorkers { return d.samples }

// Pools is what other domains call of the domain's pools, which
// internal/app hands the stacks domain.
func (d *Domain) Pools() workersapi.Pools { return d.svc }

// PoolMetadata supplies credential-free account-owned private-pool metadata.
func (d *Domain) PoolMetadata() workersapi.PoolMetadataReader { return d.svc }

// PoolIdentities reads the identity each private pool declares its
// workers hold, which internal/app hands the cloud domain.
func (d *Domain) PoolIdentities() workersapi.PoolIdentities { return d.svc }

// GuardPools registers g, which every later delete and move of a pool
// asks.
func (d *Domain) GuardPools(g workersapi.PoolGuard) { d.svc.Guard(g) }

// BindStacks binds the stacks domain's SpaceOf, which a stack's
// attachable pools find its space with.
func (d *Domain) BindStacks(stacks accessapi.SpaceOf) { d.svc.BindStacks(stacks) }

// BindModules binds the registry domain's SpaceOf, which a module's
// attachable pools find its space with.
func (d *Domain) BindModules(modules accessapi.SpaceOf) { d.svc.BindModules(modules) }

// SpaceGuard is the domain's say in the access domain's space deletes and
// moves, which internal/app registers there.
func (d *Domain) SpaceGuard() accessapi.SpaceGuard { return d.svc.SpaceGuard() }

// SpaceOf finds a pool's space by its ID, which internal/app registers
// with the access domain for Entity.
func (d *Domain) SpaceOf() accessapi.SpaceOf { return d.svc.SpaceOf }

// WorkersAPI is the domain's partial of the API's strict server, which
// internal/app embeds under this alias.
type WorkersAPI = workershttp.Server

// API is the domain's partial of the API's strict server; a nil domain's
// is the zero partial, for tests that construct none.
func (d *Domain) API() WorkersAPI {
	if d == nil {
		return WorkersAPI{}
	}
	return d.api
}

// WorkersOperatorAPI is the workers-owned installation credential API partial.
type WorkersOperatorAPI = workershttp.OperatorServer

// OperatorAPI exposes installation credentials through the operator surface.
func (d *Domain) OperatorAPI() WorkersOperatorAPI {
	if d == nil {
		return WorkersOperatorAPI{}
	}
	return workershttp.NewOperatorServer(d.svc)
}
