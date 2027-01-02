package assembly

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	policiesapi "github.com/weaveplatform/infraweave/internal/policies/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/adapters/http"
	"github.com/weaveplatform/infraweave/internal/runs/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/approval"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/changes"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/control"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/dependencies"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/diagnostics"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/external"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/handover"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/initialization"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/logs"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/policyinput"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/policytrigger"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/references"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/report"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/schedule"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/surface"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/timers"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/traces"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/trigger"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/usage"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vendorsapi "github.com/weaveplatform/infraweave/internal/vendors/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// Stream is the runs domain's migration stream.
func Stream() migrate.Stream { return pg.Stream() }

// Settings are the run settings: LostAfter, how long a worker goes unseen
// before its run is a lost run and fails, run.lost_after, and
// PreparingTimeoutDefault, the preparing timeout of a pool that sets
// none, run.preparing_timeout_default, which the workers domain's claims
// issue preparing deadlines from, so internal/app hands them to it; and
// Timers, run.timers, which end the runs nobody moves.
//
// ref: decision 0008 § "Configuration"
type Settings struct {
	LostAfter               time.Duration   `mapstructure:"lost_after"`
	PreparingTimeoutDefault time.Duration   `mapstructure:"preparing_timeout_default"`
	Timers                  timers.Settings `mapstructure:"timers"`
}

// DefaultSettings fail a lost run an hour after its worker's last poll,
// which covers a launcher's restart and a short outage, and a run no
// started report moved on 15 minutes after its claim, and keep
// timers.DefaultSettings.
func DefaultSettings() Settings {
	return Settings{
		LostAfter: time.Hour, PreparingTimeoutDefault: 15 * time.Minute,
		Timers: timers.DefaultSettings(),
	}
}

// ErrConfig reports a run setting the server could not start with.
var ErrConfig = errors.New("invalid run configuration")

// Validate rejects a preparing timeout under a second, the unit a pool's
// own is set in, and a timer under the minute run.timers runs every.
// run.lost_after is checked against worker.offline_after, which
// internal/app/config does, since it spans both domains.
func (s Settings) Validate() error {
	if s.PreparingTimeoutDefault < time.Second {
		return fmt.Errorf("%w: run.preparing_timeout_default %s is under 1s", ErrConfig,
			s.PreparingTimeoutDefault)
	}
	if err := s.Timers.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return nil
}

// Held are the runs columns that hold other domains' rows, for the
// nightly orphan count.
func Held() []integrity.Held { return pg.Held() }

// Keys are the runs domain's rows other domains hold, for the nightly
// orphan count.
func Keys() []integrity.Key { return pg.Keys() }

// SealedColumns are the runs domain's sealed columns.
func SealedColumns() []crypt.Column { return pg.SealedColumns() }

// Entity is the name the access domain resolves a run's space by, for
// the operations whose subject is a run.
const Entity = "run"

// Objects are the objects a run's worker uploads and its logs are
// compacted into, as blob_objects records them; blobs.Objects is one.
type Objects interface {
	read.Objects
	report.Objects
	logs.Objects
	trigger.Objects
	changes.Objects
}

// Deps are what the runs domain takes from the platform and the domains
// before it: the database, the keys a run's artifact key is sealed under,
// the objects its workers upload, the access domain's spaces, accounts,
// authorizer and the tokens a handover mints, the features domain's
// options, which decide whether a handover mints an OIDC federation token,
// the stacks domain, the
// configuration domain's environment, which a handover opens, the outbox
// its runs' events go to, the queue its jobs go to, a clock, time.Now
// when nil, the run settings, and LogRetention,
// objectstore.retention.run-logs.
type Deps struct {
	// RegistryHost is the module registry's host, which each run's
	// runner writes the in-run token's credentials block for.
	RegistryHost        string
	PublicLimits        schedule.PublicLimits
	AccountOrganization func(context.Context, kernel.AccountID) (kernel.OrganizationID, error)
	PublicPoolEnabled   bool
	PolicyIdentities    policiesapi.PolicyIdentities
	PolicySamples       policiesapi.SampleRetentions
	PolicySampleReader  policiesapi.SampleReader
	PolicyEvaluator     policiesapi.Evaluator
	PolicySelection     policiesapi.Selection
	PolicyInputs        policiesapi.RunInputBuilder
	PolicyTaskInputs    policiesapi.TaskInputBuilder
	// PolicyReleaseInputs builds the input of a module release's trigger
	// policies, and PolicyErrors records a target they cannot reach.
	PolicyReleaseInputs policiesapi.ModuleTriggerInputBuilder
	PolicyErrors        policiesapi.InternalErrors
	ReviewMetadata      accessapi.ReviewMetadataReader
	PolicyStacks        stacksapi.PolicySnapshots
	PolicyPools         workersapi.PoolMetadataReader
	PolicyRoles         accessapi.StackRoleReader
	PolicySpaces        accessapi.PolicySpaceReader
	PolicyContexts      configapi.PolicyContextReader
	ClaimSpaces         accessapi.ClaimSpaces
	ClaimStacks         stacksapi.ClaimTargets
	DB                  queue.DB
	Keys                pg.Sealer
	Objects             Objects
	Spaces              accessapi.Spaces
	Accounts            accessapi.Accounts
	Authz               accessapi.Authorizer
	Tokens              handover.Tokens
	Features            featuresapi.Options
	Stacks              stacksapi.Stacks
	StackDependencies   stacksapi.StackDependencies
	Environment         configapi.Environment
	Catalog             vendorsapi.Catalog
	Events              lifecycle.Events
	Jobs                schedule.Queue
	Now                 func() time.Time
	Settings            Settings
	RuntimeSettings     RuntimeSettings
	LogRetention        time.Duration
	// Workers, Seats and Quotas are what the account's usage reports beside
	// its run minutes.
	Workers workersapi.AccountWorkers
	Seats   accessapi.AccountSeats
	Quotas  usage.Quotas
}

// Domain is the runs domain, constructed once per process.
type Domain struct {
	policyTrigger      *policytrigger.Service
	jobs               schedule.Queue
	store              *pg.Store
	runs               *core.Service
	lifecycle          *lifecycle.Lifecycle
	scheduler          *schedule.Scheduler
	claims             *schedule.Claims
	liveness           *schedule.Liveness
	signals            *schedule.Signals
	handover           *handover.Service
	references         *references.Resolver
	reports            *report.Service
	logs               *logs.Service
	changes            *changes.Service
	trigger            *trigger.Service
	read               *read.Service
	moduleRange        *read.ModuleRange
	control            *control.Service
	external           *external.Service
	approvalReconciler *approval.Reconciler
	timers             *timers.Service
	usage              *usage.Service
	traces             *traces.Service
	diagnostics        *diagnostics.Service

	planningLogs *logs.PlanningReader
	phaseLogs    *logs.PhaseReader
	eventRuns    policyinput.Events
}

// New constructs the domain on d.
func New(d Deps) *Domain {
	store := pg.New(d.DB, d.Keys)
	var approvals lifecycle.Approvals
	var initializations schedule.InitializationPolicies
	if d.PolicyEvaluator != nil {
		approvals = approval.New(approval.Deps{
			Store: store, Evaluator: d.PolicyEvaluator, Inputs: d.PolicyInputs,
			Stacks: d.PolicyStacks, Pools: d.PolicyPools, Objects: d.Objects, Now: d.Now, Roles: d.PolicyRoles, SpaceFacts: d.PolicySpaces, Contexts: d.PolicyContexts,
		})
		initializations = initialization.New(initialization.Deps{
			Store: store, Evaluator: d.PolicyEvaluator, Inputs: d.PolicyInputs, Stacks: d.PolicyStacks, Now: d.Now,
			Metadata: policyinput.Metadata{Store: store, Objects: d.Objects, Pools: d.PolicyPools, Roles: d.PolicyRoles, SpaceFacts: d.PolicySpaces, Contexts: d.PolicyContexts},
		})
	}
	lc := lifecycle.New(lifecycle.Deps{
		AccountOrganization: d.AccountOrganization,
		PublicPoolEnabled:   d.PublicPoolEnabled,
		Store:               store, Stacks: d.Stacks, Events: d.Events, Jobs: d.Jobs, Now: d.Now, Evidence: store, Plans: store,
		Approvals: approvals,
	})
	views := read.New(
		read.Deps{
			DB:           d.DB,
			Store:        store,
			Stacks:       d.Stacks,
			Spaces:       d.Spaces,
			Authz:        d.Authz,
			Evidence:     store,
			Policies:     d.PolicyIdentities,
			Samples:      d.PolicySamples,
			SampleReader: d.PolicySampleReader,
			SampleOwners: store,
			Reviews:      store,
			Approvals:    store,
			Plans:        store,
			Queue:        store,
			Chains:       store,
			Objects:      d.Objects,
			Now:          d.Now,

			PublicPoolEnabled: d.PublicPoolEnabled,
		},
	)
	var (
		upstreams schedule.Upstreams
		inputs    handover.Inputs
	)
	resolver := references.New(store)
	if d.StackDependencies != nil {
		chain := dependencies.New(dependencies.Deps{
			Store: store, Graph: d.StackDependencies, Stacks: d.Stacks, Spaces: d.Spaces, Creator: lc,
			References: resolver,
		})
		lc.BindChain(chain)
		upstreams, inputs = chain, chain
	}
	scheduler := schedule.New(schedule.Deps{
		DB: d.DB, Store: store, Stacks: d.Stacks, Lifecycle: lc, Queue: d.Jobs, Spaces: d.Spaces,
		Upstreams: upstreams,
	})
	creator := trigger.New(trigger.Deps{
		DB: d.DB, Stacks: d.Stacks, Spaces: d.Spaces, Authz: d.Authz, Lifecycle: lc, Views: views,
		Objects:  d.Objects,
		Policies: d.PolicyEvaluator, TaskInputs: d.PolicyTaskInputs, Sessions: d.ReviewMetadata,
		Snapshots: d.PolicyStacks, Destroys: store, Dependants: d.StackDependencies, Now: d.Now,
		Pools: d.PolicyPools,
		Metadata: policyinput.Metadata{
			Store: store, Objects: d.Objects, Pools: d.PolicyPools, Roles: d.PolicyRoles,
			SpaceFacts: d.PolicySpaces, Contexts: d.PolicyContexts,
		},
	})
	spans := traces.New(traces.Deps{DB: d.DB, Store: store, Objects: d.Objects, Jobs: d.Jobs})
	return &Domain{
		jobs: d.Jobs,
		policyTrigger: policytrigger.New(policytrigger.Deps{
			DB: d.DB, Store: store, Jobs: queue.New(d.DB), Spaces: d.Spaces, Stacks: d.Stacks,
			Snapshots: d.PolicyStacks, Identities: d.PolicyIdentities, Evaluator: d.PolicyEvaluator,
			Inputs: d.PolicyInputs, Releases: d.PolicyReleaseInputs, InternalErrors: d.PolicyErrors,
			Creator: creator, Lifecycle: lc, Now: d.Now,
			Metadata: policyinput.Metadata{
				Store: store, Objects: d.Objects, Pools: d.PolicyPools, Roles: d.PolicyRoles,
				SpaceFacts: d.PolicySpaces, Contexts: d.PolicyContexts,
			},
		}),
		eventRuns: policyinput.Events{
			Store: store, Snapshots: d.PolicyStacks,
			Metadata: policyinput.Metadata{
				Store: store, Objects: d.Objects, Pools: d.PolicyPools, Roles: d.PolicyRoles,
				SpaceFacts: d.PolicySpaces, Contexts: d.PolicyContexts,
			},
		},
		store:      store,
		references: resolver,
		runs:       core.New(store),
		lifecycle:  lc,
		scheduler:  scheduler,
		claims: schedule.NewClaims(store, lc, schedule.OwnerFence{Spaces: d.ClaimSpaces, Stacks: d.ClaimStacks, Modules: store}).
			WithInitialization(initializations).
			WithPublic(store, d.PublicLimits),
		liveness: schedule.NewLiveness(store, lc),
		signals:  schedule.NewSignals(store, d.Now),
		handover: handover.New(handover.Deps{
			Store: store, Stacks: d.Stacks, Spaces: d.Spaces, Accounts: d.Accounts,
			Environment: d.Environment, Tokens: d.Tokens, Catalog: d.Catalog, Objects: d.Objects,
			UnknownKeys:      d.RuntimeSettings.RuntimeConfig.UnknownKeys,
			MaxSourceArchive: d.RuntimeSettings.Source.MaxArchiveSize, RegistryHost: d.RegistryHost,
			Features: d.Features, Organization: d.AccountOrganization, Inputs: inputs,
		}),
		reports: report.New(report.Deps{
			Policies:     d.PolicyEvaluator,
			Selection:    d.PolicySelection,
			Inputs:       d.PolicyInputs,
			PolicyStore:  store,
			PolicyStacks: d.PolicyStacks,
			Now:          d.Now,
			PolicyMetadata: policyinput.Metadata{
				Store:      store,
				Objects:    d.Objects,
				Pools:      d.PolicyPools,
				Roles:      d.PolicyRoles,
				SpaceFacts: d.PolicySpaces,
				Contexts:   d.PolicyContexts,
			},
			DB:        d.DB,
			Store:     store,
			Objects:   d.Objects,
			Lifecycle: lc,
			Stacks:    d.Stacks,
			Spaces:    d.Spaces,
			Events:    d.Events,
		}),
		traces:      spans,
		diagnostics: diagnostics.New(diagnostics.Deps{Store: store, Spans: spans}),
		logs: logs.New(logs.Deps{
			DB: d.DB, Store: store, Objects: d.Objects, Jobs: d.Jobs, Stacks: d.Stacks,
			Retention: d.LogRetention, Now: d.Now,
		}),
		changes:     changes.New(changes.Deps{Store: store, Objects: d.Objects, Stacks: d.Stacks}),
		trigger:     creator,
		read:        views,
		moduleRange: read.NewModuleRange(d.DB, store, views),
		control: control.New(control.Deps{
			DB: d.DB, Store: store, Stacks: d.Stacks, Spaces: d.Spaces, Authz: d.Authz, Lifecycle: lc,
			Views: views, Now: d.Now,
			Reviews: store, ReviewMetadata: d.ReviewMetadata, Scheduler: scheduler,
		}),
		external: external.New(external.Deps{
			DB: d.DB, Store: store, Stacks: d.Stacks, Authz: d.Authz, Jobs: d.Jobs, Now: d.Now,
		}),
		approvalReconciler: approval.NewReconciler(approval.ReconcileDeps{
			DB: d.DB, Store: store, Stacks: d.Stacks, Spaces: d.Spaces,
			Jobs: d.Jobs, Lifecycle: lc, Scheduler: scheduler,
		}),
		timers: timers.New(timers.Deps{
			DB: d.DB, Store: store, Lifecycle: lc, Settings: d.Settings.Timers, Now: d.Now,
		}),

		usage: usage.New(usage.Deps{
			Store: store, Stacks: d.Stacks, Pools: d.PolicyPools, Workers: d.Workers,
			Seats: d.Seats, Quotas: d.Quotas, Now: d.Now,
		}),

		planningLogs: logs.NewPlanningReader(store, d.Objects),
		phaseLogs:    logs.NewPhaseReader(store, d.Objects),
	}
}

// FollowLogs reads a run's whole log step by step, for the event streams.
func (d *Domain) FollowLogs() runsapi.LogFollower { return http.NewFollower(d.logs) }

// PoolAssignments supplies the ownership release and reset guard of pools.
func (d *Domain) PoolAssignments() workersapi.PoolAssignments { return d.store }

// Queues counts the runs waiting for each pool as a caller may read them,
// which internal/app binds into the workers domain's pool projections.
func (d *Domain) Queues() workersapi.Queues { return d.read }

// SpaceOf finds the space of a run's stack by the run's ID, which
// internal/app registers with the access domain for Entity.
func (d *Domain) SpaceOf() accessapi.SpaceOf { return d.read.SpaceOf }

// RunAccess is the run reader an in-run API token's authentication reads
// its run through, a back edge internal/app binds in the access domain.
func (d *Domain) RunAccess() accessapi.Runs { return d.read }

// PurgeBatch is how many rows one statement of Purge deletes, so no
// transaction holds an account's every run and transition at once.
const PurgeBatch = 500

// Purge deletes the deleted account acct's runs' log chunks and other
// uploads with their objects and compacted logs, then its runs, with their transitions, and
// its stacks' run locks, tracked runs and outputs, PurgeBatch rows at a
// time. internal/app runs it for each accessapi.Deleted; a purge stopped
// part way keeps what it deleted, and running it again finishes.
func (d *Domain) Purge(ctx context.Context, acct kernel.AccountID) error {
	for {
		done, err := d.reports.PurgeObjects(ctx, acct, PurgeBatch)
		if err != nil {
			return err //nolint:wrapcheck // the service names the purge
		}
		if done {
			break
		}
	}
	for {
		done, err := d.store.Purge(ctx, acct, PurgeBatch)
		if err != nil || done {
			return err //nolint:wrapcheck // the store names the purge
		}
	}
}

// Cron is the domain's periodic task, run.timers, which ends the runs
// nobody moves and logs to log what each pass ended.
func (d *Domain) Cron(log *slog.Logger) []cron.Task {
	return []cron.Task{{
		Kind:  timers.Kind,
		Every: timers.Every,
		Handler: func(ctx context.Context, _ queue.Job) error {
			ended, err := d.timers.Pass(ctx)
			if len(ended) > 0 {
				log.InfoContext(
					ctx,
					"runs ended on their timers",
					"ended",
					map[runsapi.Timer]int(ended),
				)
			}
			return err //nolint:wrapcheck // the store, the lifecycle or the transaction names it
		},
	}}
}

// Surfaces are the domain's additions to the surfaces other domains own:
// run, on the configuration domain's environment surface.
//
// ref: decision 0024 "Who declares a surface"
func (d *Domain) Surfaces() []expr.Surface {
	return []expr.Surface{{Name: configapi.Surface, Variables: []expr.Variable{surface.Variable()}}}
}

// Jobs are the domain's handlers: durable approval scans and reevaluations,
// stack scheduling, log compaction, and the measuring of ended runs and
// export of their traces. Compaction and the export may stream as long as
// the longest handler may run. Registration order carries no scheduling priority.
func (d *Domain) Jobs() []queue.Registration {
	return []queue.Registration{
		{Kind: lifecycle.PolicyTriggerKind, Handler: d.policyTrigger.Handle, Options: queue.HandlerOptions{Timeout: 2 * time.Minute}},
		{Kind: approval.ScanKind, Handler: d.approvalReconciler.Scan},
		{Kind: approval.ReevaluateKind, Handler: d.approvalReconciler.Reevaluate},
		{Kind: lifecycle.ScheduleKind, Handler: d.scheduler.Handle},
		{
			Kind: lifecycle.CompactKind, Handler: d.logs.Compact,
			Options: queue.HandlerOptions{Timeout: queue.MaxTimeout},
		},
		{Kind: lifecycle.MeasureKind, Handler: d.diagnostics.Handle, Options: queue.HandlerOptions{Timeout: 2 * time.Minute}},
		{Kind: lifecycle.ExportTraceKind, Handler: d.traces.Export, Options: queue.HandlerOptions{Timeout: queue.MaxTimeout}},
	}
}

// Subscribe subscribes the domain's consumers on events: the scheduling
// of a stack that is unlocked or enabled.
func (d *Domain) Subscribe(events *outbox.Outbox) error {
	if err := events.Subscribe(policiesapi.ChangedKind, "runs.approval.policy", d.approvalReconciler.Changed); err != nil {
		return err //nolint:wrapcheck // the owner names the failing operation
	} //nolint:wrapcheck // outbox names subscription
	if err := events.Subscribe(stacksapi.ChangedKind, "runs.approval.stack", d.approvalReconciler.Changed); err != nil {
		return err //nolint:wrapcheck // the owner names the failing operation
	} //nolint:wrapcheck // outbox names subscription
	//nolint:wrapcheck // names the consumer
	return events.Subscribe(stacksapi.ChangedKind, schedule.Consumer, d.scheduler.StackChanged)
}

// SpaceGuard adds durable approval reevaluation to accepted tree changes.
func (d *Domain) SpaceGuard() accessapi.SpaceGuard { return d.approvalReconciler }

// RegisterEvents adds the domain's event kinds to kinds, before the
// scheduler starts.
func RegisterEvents(kinds *outbox.Kinds) error {
	//nolint:wrapcheck // names the kind
	return errors.Join(
		kinds.Register(runsapi.UpdatedKind, runsapi.UpdatedVersion, runsapi.UpdatedSchema),
		kinds.Register(runsapi.DriftDetectedKind, runsapi.DriftDetectedVersion, runsapi.DriftDetectedSchema),
	)
}

// BindDriftHooks binds the domains that act on each drift detection run's
// finish, back edges internal/app binds after it constructs them.
func (d *Domain) BindDriftHooks(hooks ...runsapi.DriftHook) { d.reports.BindDriftHooks(hooks...) }

// BindModules binds the domain told which registry modules each stack's
// tracked run resolved and how the run ended, a back edge internal/app
// binds after it constructs that domain.
func (d *Domain) BindModules(m runsapi.RunModules) {
	d.reports.BindModules(m)
	d.lifecycle.BindModules(m)
}

// BindModuleReleases binds the domain that reads a released module version
// for its module's trigger policies, a back edge internal/app binds after
// it constructs that domain.
func (d *Domain) BindModuleReleases(m policiesapi.ModuleReleases) {
	d.policyTrigger.BindModuleReleases(m)
}

// ReleaseTriggers asks for a release's trigger policies to be evaluated.
func (d *Domain) ReleaseTriggers() runsapi.ReleaseTriggers { return releaseTriggers{jobs: d.jobs} }

// releaseTriggers enqueues the trigger policy job of a released version,
// one per version.
type releaseTriggers struct{ jobs schedule.Queue }

func (r releaseTriggers) Enqueue(ctx context.Context, account kernel.AccountID, module, version kernel.ULID) error {
	_, err := r.jobs.EnqueueTx(ctx, lifecycle.PolicyTriggerKind, lifecycle.PolicyTrigger{Module: module, Version: version},
		queue.Account(account.ULID), queue.UniqueKey(version.String()))
	return err //nolint:wrapcheck // the queue names the job
}

// BindTestHooks binds the domains told how each module's test run ended,
// in the transaction that ends it, back edges internal/app binds after it
// constructs them.
func (d *Domain) BindTestHooks(hooks ...runsapi.TestHook) { d.lifecycle.BindTestHooks(hooks...) }

// BindParseHooks binds the domains told how each module's PARSE run
// ended, with the metadata a finished one recorded, in the transaction
// that ends it.
func (d *Domain) BindParseHooks(hooks ...runsapi.ParseHook) { d.lifecycle.BindParseHooks(hooks...) }

// BindSources binds the vcs domain's run sources and its resolution of a
// stack's commits, back edges internal/app binds after it constructs that
// domain; from then on a handover names the run's source and seals its
// credential, every run that ends releases its credentials, a trigger
// may name a commit, and a retry checks its run's commit.
func (d *Domain) BindSources(s runsapi.RunSources, r stacksapi.StackSources) {
	d.lifecycle.BindSources(s)
	d.handover.BindSources(s)
	d.trigger.BindSources(r)
	d.control.BindSources(r)
}

// BindCredentials binds the cloud domain's credentials, a back edge
// internal/app binds after it constructs that domain; from then on each
// handover hands its phase the cloud credentials of its stack's
// attachments.
func (d *Domain) BindCredentials(c cloudapi.Credentials) { d.handover.BindCredentials(c) }

// StackDestroyer creates the destroy run of a stack's delete with
// destroyResources, a back edge internal/app binds into the stacks
// domain.
func (d *Domain) StackDestroyer() stacksapi.StackDestroyer { return d.trigger }

// RuntimeConfigs checks and shows a custom runtime configuration as a run
// trigger does, for the schedules domain's scheduled runs.
func (*Domain) RuntimeConfigs() runsapi.RuntimeConfigs { return http.RuntimeConfigs{} }

// StackStatus is the domain's answer to the stack view's read of the run
// blocking each stack, its outputs and the run that found it drifted, and
// to runStack's read of a run's stack, a back edge internal/app binds in
// the stacks domain.
func (d *Domain) StackStatus() stacksapi.StackStatus { return d.runs }

// DriftedResources reads the resources of a stack that are marked
// drifted, for the resources domain's managed entities.
func (d *Domain) DriftedResources() runsapi.DriftedResources { return d.runs }

// Scheduler is the domain's side of the worker protocol, a back edge
// internal/app binds in the workers domain, whose polls claim runs
// through it and whose specifications it builds.
func (d *Domain) Scheduler() workersapi.Scheduler { return scheduler{d.claims, d.handover} }

// scheduler is the domain's workersapi.Scheduler: its claims and its
// handovers.
type scheduler struct {
	*schedule.Claims
	*handover.Service
}

// Reports is the domain's side of a claimed run's reports and uploads, a
// back edge internal/app binds in the workers domain.
func (d *Domain) Reports() workersapi.Reports { return d.reports }

// Liveness is the domain's side of lost workers, ended containers and
// overdue preparations, a back edge internal/app binds in the workers
// domain, whose reap and polls fail runs through it.
func (d *Domain) Liveness() workersapi.Liveness { return d.liveness }

// Signals is the domain's side of the stops and kills callers ask for, a
// back edge internal/app binds in the workers domain, whose polls deliver
// them.
func (d *Domain) Signals() workersapi.Signals { return d.signals }

// BindExpressions binds the expression registry, which internal/app
// builds from the domains' Surfaces after constructing them, and which a
// handover renders the environment's templates and evaluates output
// references' expressions with.
func (d *Domain) BindExpressions(r *expr.Registry) {
	d.handover.BindExpressions(r)
	d.references.BindExpressions(r)
}

// SetVersions binds the state domain's versions, a back edge, which a
// dependant's handover reads its upstream's state outputs through for an
// output reference's expression.
func (d *Domain) SetVersions(v runsapi.StateOutputs) { d.references.SetVersions(v) }

// Versions is what SetVersions bound, nil before.
func (d *Domain) Versions() runsapi.StateOutputs { return d.references.Versions() }

// StackGuard is the domain's say in the stacks domain's moves and
// deletes, which internal/app registers there, so a deleted stack's runs
// go in its delete's transaction.
func (d *Domain) StackGuard() stacksapi.StackGuard { return d.runs }

// StateAccess decides a run token's access to its stack's state from the
// run's current state, the forward edge internal/app hands the state
// domain.
func (d *Domain) StateAccess() runsapi.StateAccess { return d.runs }

// StackRuns lists a stack's runs that have not ended, with their types,
// the forward edge internal/app hands the state domain, whose import
// refuses a stack with a tracked run, task or destroy run under way.
func (d *Domain) StackRuns() runsapi.StackRuns { return d.runs }

// RunEnds answers which of an account's runs have not ended, the forward
// edge internal/app hands the state domain, whose retention keeps the
// versions of a run under way.
func (d *Domain) RunEnds() runsapi.RunEnds { return d.runs }

// BindModuleSources binds the vcs domain's module run sources, which a
// module's run's handover fetches its source through.
func (d *Domain) BindModuleSources(s runsapi.ModuleRunSources) { d.handover.BindModuleSources(s) }

// BindModuleOwners binds the registry's reads of the module a task names
// by its ID, the back edge internal/app binds once that domain is
// constructed.
func (d *Domain) BindModuleOwners(m runsapi.ModuleOwners) {
	d.trigger.BindModuleOwners(m)
	d.control.BindModuleOwners(m)
}

// BindVersionRuns binds the registry's reads of the version each module
// test run tests.
func (d *Domain) BindVersionRuns(v runsapi.VersionRuns) { d.read.BindVersionRuns(v) }

// BindTestRetries binds the registry's record of the run that retries a
// module's test run.
func (d *Domain) BindTestRetries(t runsapi.TestRetries) { d.control.BindTestRetries(t) }

// ModuleRuns lists and deletes a module's runs, the forward edge
// internal/app hands the registry, which owns modules.
func (d *Domain) ModuleRuns() runsapi.ModuleRuns { return core.NewModuleRuns(d.store) }

// ModuleRunViews renders a module's runs as the API serves a run, the
// forward edge internal/app hands the registry's routes.
func (d *Domain) ModuleRunViews() runsapi.ModuleRunViews { return http.NewModuleRunViews(d.read) }

// RunsAPI is the domain's partial of the API's strict server, which
// internal/app embeds under this alias.
type RunsAPI = http.Server

// API is the domain's partial of the API's strict server; a nil domain's
// is the zero partial, for tests that construct none.
func (d *Domain) API() RunsAPI {
	if d == nil {
		return RunsAPI{}
	}
	return http.New(d.trigger, d.read, d.control, d.logs, d.changes).WithExternal(d.external).
		WithModuleRange(d.moduleRange).WithUsage(d.usage).WithTraces(d.traces).WithDiagnostics(d.diagnostics)
}

// UsageExportPattern is where Routes serves the usage export.
const UsageExportPattern = http.UsageExportPattern

// Routes mounts the usage export, which is no operation of the API.
func (d *Domain) Routes(r chi.Router) { d.API().Routes(r) }

// UsageFigures reads what an account used, which internal/app binds into the
// access domain's organization usage.
func (d *Domain) UsageFigures() accessapi.UsageFigures { return d.usage }
