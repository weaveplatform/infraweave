package assembly

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/metrics"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/delivery"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/rendering"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/routing"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/sending"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/usage"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// Settings are keyed below events.deliveries.
type Settings struct {
	Retention time.Duration `mapstructure:"retention"`
}

// Defaults retains delivery idempotency longer than the outbox's events.
func Defaults() Settings { return Settings{Retention: 7 * 24 * time.Hour} }

// ErrConfig reports invalid delivery retention.
var ErrConfig = errors.New("invalid event deliveries configuration")

// Validate checks the domain's retention; app also checks it against the
// separately owned outbox retention.
func (s Settings) Validate() error {
	if s.Retention <= 0 {
		return fmt.Errorf("%w: events.deliveries.retention must be positive", ErrConfig)
	}
	return nil
}

// Prune is the hourly delivery-record retention task.
var Prune = queue.Kind{Name: "events.deliveries.prune", Queue: queue.Maintenance, Policy: queue.Ignore}

// UsageSettings are keyed below events.worker_usage. Limit is how many
// workers an account may keep busy, 0 for no limit, and Percentile the
// percentile of the month's minutes that is compared with it.
//
// ref: decision 0015 § "One event model"
type UsageSettings struct {
	Limit      int64 `mapstructure:"limit"`
	Percentile int   `mapstructure:"percentile"`
}

// DefaultUsage sets no limit.
func DefaultUsage() UsageSettings { return UsageSettings{Percentile: 95} }

// Validate refuses what no assessment can use.
func (s UsageSettings) Validate() error {
	if s.Limit < 0 {
		return fmt.Errorf("%w: events.worker_usage.limit must not be negative", ErrConfig)
	}
	if s.Percentile < 1 || s.Percentile > 100 {
		return fmt.Errorf("%w: events.worker_usage.percentile must be from 1 to 100", ErrConfig)
	}
	return nil
}

// AssessUsage is the daily worker usage assessment.
var AssessUsage = queue.Kind{Name: "events.worker_usage", Queue: queue.Maintenance, Policy: queue.Ignore}

// Deps binds the platform and the other domains to the events domain.
// NotificationsAllowed reports whether an account has notification
// policies. Public is the address the links in notifications start with.
type Deps struct {
	DB       queue.DB
	Keys     pg.Sealer
	Events   *outbox.Outbox
	Feedback vcsapi.Feedback
	Settings Settings
	Usage    UsageSettings
	Meter    metric.Meter
	Now      func() time.Time
	Log      *slog.Logger

	Policies             policyapi.Evaluator
	PolicyInputs         policyapi.NotificationInputBuilder
	Runs                 policyapi.EventRuns
	Logs                 runsapi.PhaseLogs
	Expressions          rendering.Expressions
	Accounts             accessapi.Accounts
	Samples              workersapi.AccountSamples
	NotificationsAllowed func(context.Context, kernel.AccountID) (bool, error)
	Public               string
}

// Domain is the events hexagon.
type Domain struct {
	sinks     *delivery.Service
	router    *routing.Service
	sender    *sending.Service
	usage     *usage.Service
	feedback  vcsapi.Feedback
	retention time.Duration
}

// New constructs the domain on d.
func New(d Deps) (*Domain, error) { return build(d, nil) }

// build constructs the domain with the sinks a notification policy's rules
// may name.
func build(d Deps, sinks []port.Sink) (*Domain, error) {
	if err := errors.Join(d.Settings.Validate(), d.Usage.Validate()); err != nil {
		return nil, err
	}
	meter := d.Meter
	if meter == nil {
		meter = otel.Meter("github.com/weaveplatform/infraweave/internal/events")
	}
	observed, err := metrics.New(meter)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the instrument
	}
	q, store := queue.New(d.DB), pg.New(d.DB, d.Keys)
	atomic := func(ctx context.Context, run func(context.Context) error) error {
		return tx.Do(ctx, d.DB, tx.Options{}, run) //nolint:wrapcheck // each step names itself
	}
	names := make([]string, 0, len(sinks))
	for _, sink := range sinks {
		names = append(names, sink.Name())
	}
	return &Domain{
		sinks: delivery.New(delivery.Deps{
			Store: store, Feedback: d.Feedback, Complete: q.CompleteTx, Metrics: observed, Now: d.Now, Atomic: atomic,
		}),
		router: routing.New(routing.Deps{
			Store: store, Evaluator: d.Policies, Inputs: d.PolicyInputs, Runs: d.Runs, Accounts: d.Accounts,
			Allowed: d.NotificationsAllowed, Sinks: names, Metrics: observed, Public: d.Public, Now: d.Now,
			Atomic: atomic, Complete: q.CompleteTx,
			Enqueue: func(ctx context.Context, key port.Key) error {
				_, err := q.EnqueueTx(ctx, sending.Kind, key, queue.Account(key.Account), queue.UniqueKey(sending.UniqueKey(key)))
				return err //nolint:wrapcheck // the queue names the kind
			},
		}),
		sender: sending.New(sending.Deps{
			Store: store, Render: rendering.New(d.Expressions, d.Logs).Message, Sinks: sinks, Inbox: routing.Inbox, Events: d.Events, Atomic: atomic, Complete: q.CompleteTx,
			Metrics: observed, Now: d.Now, Log: d.Log,
		}),
		usage: usage.New(usage.Deps{
			Samples: d.Samples, Store: store, Events: d.Events, Atomic: atomic,
			Limit: d.Usage.Limit, Percentile: d.Usage.Percentile, Now: d.Now,
		}),
		feedback: d.Feedback, retention: d.Settings.Retention,
	}, nil
}

// Stream is the events domain's migration stream.
func Stream() migrate.Stream { return pg.Stream() }

// Held are the account references removed by the account purge.
func Held() []integrity.Held { return pg.Held() }

// SealedColumns are the events stream's sealed columns.
func SealedColumns() []crypt.Column { return pg.SealedColumns() }

// RegisterEvents registers the kinds the domain raises.
func RegisterEvents(kinds *outbox.Kinds) error {
	//nolint:wrapcheck // names the kind
	return kinds.Register(eventsapi.WorkerUsageKind, eventsapi.WorkerUsageVersion, eventsapi.WorkerUsageSchema)
}

// Surfaces declares notification text to the expression registry.
func Surfaces() []expr.Surface { return []expr.Surface{rendering.Surface()} }

// Jobs are the domain's job handlers, which the scheduler registers.
func (d *Domain) Jobs() []queue.Registration {
	return []queue.Registration{{Kind: sending.Kind, Handler: d.sender.Deliver}}
}

// Subscribe binds the commit checks' consumer to VCS feedback's event
// kinds and the router to those a notification policy reads.
func (d *Domain) Subscribe(events *outbox.Outbox) error {
	for _, kind := range d.feedback.Kinds() {
		if err := events.Subscribe(kind, delivery.Consumer, d.Consume); err != nil {
			return err //nolint:wrapcheck // names the subscription
		}
	}
	for _, kind := range routing.Kinds() {
		if err := events.Subscribe(kind, routing.Consumer, d.router.Consume); err != nil {
			return err //nolint:wrapcheck // names the subscription
		}
	}
	return nil
}

// Consume handles one claimed sinks event; Subscribe binds this handler
// to the kinds VCS feedback names.
func (d *Domain) Consume(ctx context.Context, event outbox.Event, job queue.Job) error {
	return d.sinks.Consume(ctx, event, job) //nolint:wrapcheck // the consumer names each failure
}

// Cron is the delivery records' hourly retention task and the daily worker
// usage assessment.
func (d *Domain) Cron() []cron.Task {
	return []cron.Task{{
		Kind: Prune, Every: time.Hour,
		Handler: func(ctx context.Context, _ queue.Job) error { return d.sinks.Prune(ctx, d.retention) },
	}, {
		Kind: AssessUsage, Every: 24 * time.Hour,
		Handler: func(ctx context.Context, _ queue.Job) error { return d.usage.Assess(ctx) },
	}}
}

// Purge deletes a removed account's retained deliveries.
func (d *Domain) Purge(ctx context.Context, account kernel.AccountID) error {
	return d.sinks.Purge(ctx, account.ULID) //nolint:wrapcheck // the store names the purge
}
