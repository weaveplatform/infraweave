package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/weaveplatform/infraweave/internal/app/config"
	"github.com/weaveplatform/infraweave/internal/platform/buildinfo"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/heartbeat"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware/idempotency"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware/ratelimit"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/serve"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	"github.com/weaveplatform/infraweave/internal/platform/sql/notify"
)

// Mode is a process mode: the roles one process runs.
//
// ref: decision 0020
type Mode struct {
	// API serves the API on the API listener.
	API bool
	// Scheduler runs background loops and serves the admin listener.
	Scheduler bool
}

// The process modes infraweave serve, scheduler and all run.
var (
	ModeServe     = Mode{API: true}
	ModeScheduler = Mode{Scheduler: true}
	ModeAll       = Mode{API: true, Scheduler: true}
)

// String is the mode field of every log line: serve, scheduler, or
// serve,scheduler for all.
func (m Mode) String() string {
	var roles []string
	if m.API {
		roles = append(roles, "serve")
	}
	if m.Scheduler {
		roles = append(roles, "scheduler")
	}
	return strings.Join(roles, ",")
}

// Run runs mode m until ctx is done, then shuts down in order (serve.Run):
// /readyz fails at once, the listeners keep accepting for
// server.shutdown.ready_delay so load balancers stop routing to the
// process, and in-flight requests drain. It opens PostgreSQL and brings the
// schema to this binary's (openDatabase) before any listener binds, so a
// server below the version floor or a schema this binary must not run on
// never answers. The keyring loads next, so a replica with the wrong KEK,
// or none, never answers either. The API's controls keep their state in the
// database (postgresGuards); the listening connection and the pools close
// only after the drain, when no request can use them.
//
// ref: decision 0017
func Run(ctx context.Context, c config.Config, log *slog.Logger, m Mode) error {
	log.Info("server starting", buildinfo.Provenance()...)
	errs := []error{c.Server.Validate(), c.Database.Validate(), c.ObjectStore.Require()}
	if m.API {
		errs = append(errs, c.Server.RequirePublicURL())
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	metrics, err := observe.NewMetrics(ctx, c.Telemetry, m.String(), log)
	if err != nil {
		return err //nolint:wrapcheck // names the metrics
	}
	traces := observe.NewTraces(ctx, c.Telemetry, metrics, log)
	logs := observe.NewLogs(ctx, c.Telemetry, m.String(), metrics, log)
	// Last of all, so the final push holds what the shutdown itself did, and
	// at once, so the signals share one deadline.
	defer func() {
		var flushes sync.WaitGroup
		defer flushes.Wait()
		flushes.Go(func() {
			if err := metrics.Shutdown(ctx); err != nil {
				log.Warn("the last metrics were not pushed", "error", err)
			}
		})
		flushes.Go(func() {
			if err := traces.Shutdown(ctx); err != nil {
				log.Warn("the last traces were not exported", "error", err)
			}
		})
		flushes.Go(func() {
			if err := logs.Shutdown(ctx); err != nil {
				log.Warn("the last logs were not exported", "error", err)
			}
		})
	}()
	return runObserved(ctx, c, logs.Logger, m, metrics, metrics.Provider(), traces.Provider())
}

// runObserved is Run with c checked and its telemetry built: scrape answers
// GET /metrics, every instrument is created on meters, and requests and jobs
// start their traces on tracers.
func runObserved(ctx context.Context, c config.Config, log *slog.Logger, m Mode, scrape http.Handler, meters metric.MeterProvider, tracers trace.TracerProvider) error {
	// Every mode Run starts seals, so each needs the KEK; migrate and
	// version never call Run.
	provider, closeKEK, err := openKEK(ctx, c.Secrets.KEK)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	defer closeKEK()
	kms, closeKMS, err := openSigners(ctx, c.Auth, c.Secrets.KEK.Vault)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	defer closeKMS()
	db, err := openDatabase(ctx, c.Database, log, Streams())
	if err != nil {
		return err
	}
	defer db.Close()
	keys, err := crypt.Load(ctx, db.Primary(), provider)
	if err != nil {
		return err //nolint:wrapcheck // names the keyring and the key
	}
	objs, err := openObjects(ctx, c.ObjectStore, keys)
	if err != nil {
		return err
	}
	defer objs.close()
	// ctx ends when the shutdown begins; the switch keeps following
	// invalidations until the drain is over.
	background, stop := context.WithCancel(context.WithoutCancel(ctx))
	var wg sync.WaitGroup
	defer func() {
		stop()
		wg.Wait()
	}()
	health := observe.NewHealth(time.Now)
	databaseChecks(health, db)
	keyringCheck(health, keys)
	storeChecks(health, objs.store)
	// One listening connection per process; every subscriber subscribes
	// before it runs, so none misses the first Resync.
	l := notify.NewListener(db.ConnConfig, log)
	keysChanged, _ := l.Subscribe(notify.Invalidate) // one of notify.Channels, so never an error
	wg.Go(func() { keys.Watch(background, keysChanged, log) })
	var g Guards
	if m.API {
		g = postgresGuards(background, &wg, c.Server, db, keys, l)
		if g.Buckets, err = ratelimit.Counted(g.Buckets, meters.Meter("infraweave/ratelimit")); err != nil {
			return err //nolint:wrapcheck // names the instrument
		}
		if g.Telemetry, err = middleware.NewTelemetry(
			meters.Meter("infraweave/http"), tracers.Tracer("infraweave/http"), c.Telemetry.Traces.TrustIncoming,
		); err != nil {
			return err //nolint:wrapcheck // names the metrics
		}
	}
	// Every domain appends to and subscribes on this one outbox, and
	// registers its event kinds, before the scheduler starts.
	events := outbox.New(db.Primary(), queue.New(db.Primary()), newKinds())
	blobRecords := serving(c.ObjectStore, db.Primary(), keys, objs)
	domains, err := newDomains(meters, c, db, keys, blobRecords.Objects, kms, events, log)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	outbound.Keep(domains.Health)
	wg.Go(func() { domains.Health.Run(background) })
	figures, err := measure(meters, domains, queue.New(db.Primary()), db)
	if err != nil {
		return err
	}
	// After the migrations, which Open ran, and before any role reads a
	// tier; every replica seeds, and the seed's lock makes all but the
	// first a no-op.
	if err := domains.Features.Seed(ctx); err != nil {
		return err //nolint:wrapcheck // names the seed
	}
	// A host with no Google Cloud identity for cloud.gcp stops the server
	// here, naming the setting, rather than failing each stack's runs.
	if err := domains.Cloud.Ready(ctx); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	health.Startup("signing_keys", domains.Access.LoadSigningKeys)
	if m.API {
		revoked, _ := l.Subscribe(notify.Invalidate) // one of notify.Channels, so never an error
		wg.Go(func() { domains.Access.WatchSessions(background, revoked) })
		granted, _ := l.Subscribe(notify.Invalidate) // one of notify.Channels, so never an error
		wg.Go(func() { domains.Access.WatchAuthorization(background, granted, log) })
		entitlements, _ := l.Subscribe(
			notify.Invalidate,
		) // one of notify.Channels, so never an error
		wg.Go(func() { domains.Features.WatchEntitlements(background, entitlements) })
		polls, _ := l.Subscribe(notify.Runs) // one of notify.Channels, so never an error
		wg.Go(func() { domains.Workers.WatchPolls(background, polls) })
		happened, _ := l.Subscribe(notify.Events) // one of notify.Channels, so never an error
		logged, _ := l.Subscribe(notify.Logs)     // one of notify.Channels, so never an error
		wg.Go(func() { domains.Events.WatchStreams(background, happened, logged) })
		// A held poll would hold the drain for its whole wait, and a stream
		// for as long as its client stays.
		wg.Go(func() {
			<-ctx.Done()
			domains.Workers.StopPolls()
			domains.Events.StopStreams()
		})
	}
	stopScheduler := func() {}
	if m.Scheduler {
		if stopScheduler, err = startScheduler(
			ctx,
			c,
			db,
			keys,
			provider,
			l,
			events,
			objs.store,
			domains.cron(db.Primary(), log, figures.orphans),
			domains.Schedules.Sources(),
			slices.Concat(domains.VCS.Jobs(), domains.Runs.Jobs(), domains.State.Jobs(), domains.Policies.Jobs(),
				domains.Schedules.Jobs(), domains.Registry.Jobs(), domains.Events.Jobs()),
			domains,
			meters,
			tracers,
			figures,
			log,
			health,
		); err != nil {
			return err
		}
	}
	wg.Go(func() { l.Run(background) })
	if err := health.Measure(meters.Meter("infraweave/health")); err != nil {
		return err //nolint:wrapcheck // names the instrument
	}
	wg.Go(func() { beat(background, health, heartbeat.New(db.Primary(), m.String()), log) })
	routes := observe.Routes{Metrics: scrape, Profiles: c.Server.AdminPprof}
	if m.API && c.Telemetry.AccountMetrics.Enabled {
		routes.Accounts = observe.NewAccountMetrics(
			c.Telemetry.AccountMetrics, accountSources(domains, c.Worker.PublicPool.Enabled), log)
	}
	api, admin := handlers(
		log,
		c.Server,
		m,
		g,
		domains,
		platform(db.Primary(), provider, domains),
		blobRecords,
		health,
		routes,
	)
	err = serve.Run(ctx, c.Server.Config, log, api, admin, health.Stop)
	stopScheduler()
	return err //nolint:wrapcheck // serve's errors name the listener
}

// databaseChecks registers the probes every process mode runs: the
// configuration decoded, which it has by the time any probe answers, and
// the schema at this binary's version, at startup; PostgreSQL answering
// through the pool, for readiness.
func databaseChecks(h *observe.Health, db *sql.DB) {
	h.Startup("config", func(context.Context) error { return nil })
	h.Startup("schema", func(ctx context.Context) error {
		cc, err := db.ConnConfig(ctx)
		if err != nil {
			return err //nolint:wrapcheck // reported as the check's error
		}
		return migrate.Check(ctx, cc, Streams()) //nolint:wrapcheck // as above
	})
	h.Ready("postgres", func(ctx context.Context) error {
		_, err := db.Primary().Exec(ctx, "SELECT 1")
		return err //nolint:wrapcheck // as above
	})
}

// keyringCheck verifies startup has a loaded keyring with an active
// key to seal under, which it has by the time any probe answers.
func keyringCheck(h *observe.Health, keys *crypt.Keyring) {
	h.Startup("keyring", func(context.Context) error {
		if keys.Active() == 0 {
			return crypt.ErrKeyring
		}
		return nil
	})
}

// storeChecks registers that every bucket answers, for startup. A store that
// fails later leaves the process ready, since taking every replica out of the
// load balancer would make a storage outage a total one.
//
// ref: decision 0017 § "Health"
func storeChecks(h *observe.Health, s objectstore.Store) {
	h.Startup("objectstore", s.Reach)
	h.Degrading("objectstore", s.Reach)
}

// beat refreshes the health checks' results and writes them as the process's
// heartbeat until ctx ends, and then deletes the heartbeat.
func beat(ctx context.Context, h *observe.Health, heart *heartbeat.Heart, log *slog.Logger) {
	tick := time.NewTicker(heartbeat.Every)
	defer tick.Stop()
	failing := false
	for {
		err := heart.Beat(ctx, h.Refresh(ctx))
		if err != nil && ctx.Err() == nil && !failing {
			log.Warn("the process's heartbeat was not written", "error", err)
		}
		failing = err != nil
		select {
		case <-ctx.Done():
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), lastBeat)
			defer cancel()
			if err := heart.Stop(last); err != nil {
				log.Warn("the process's heartbeat was not deleted", "error", err)
			}
			return
		case <-tick.C:
		}
	}
}

// lastBeat bounds the deletion of the heartbeat of a process that stops.
const lastBeat = 2 * time.Second

// handlers are mode m's two listeners' handlers: the API, behind the
// controls whose state g holds, serving the operations of the domains d
// and the installation's own through p, and holding objects as b, or nil
// when m serves no API, so serve binds no API listener; and the probes,
// which answer from health, with routes.
func handlers(log *slog.Logger, c config.Server, m Mode, g Guards, d Domains, p Platform, b Blobs, health *observe.Health, routes observe.Routes) (api, admin http.Handler) {
	if m.API {
		api = API(log, c, g, d, p, b)
	}
	return api, observe.Admin(log, health, routes)
}

// postgresGuards keeps the controls' state in db, shared by every replica,
// since replicas are stateless and share state only through the stores,
// with stored bodies sealed under keys. The disabled callers are both
// lists, the configuration's and api_disabled_callers; the table's copy
// follows infraweave_invalidate through l, in a watcher that runs, with wg,
// until ctx ends.
//
// ref: decision 0005
func postgresGuards(ctx context.Context, wg *sync.WaitGroup, c config.Server, db *sql.DB, keys *crypt.Keyring, l *notify.Listener) Guards {
	sub, _ := l.Subscribe(notify.Invalidate) // one of notify.Channels, so never an error
	table := ratelimit.NewTable(db.Primary(), time.Now)
	wg.Go(func() { table.Watch(ctx, sub) })
	return Guards{
		Switch:  ratelimit.Switches{ratelimit.NewCallers(c.RateLimit.DisabledCallers), table},
		Buckets: ratelimit.NewPostgres(db.Primary()),
		Keys:    idempotency.NewPostgres(db.Primary(), c.Idempotency, keys),
	}
}

// platform is the installation's own operations' reach: the queue on pool,
// the data key's rotation, wrapped by provider, whatever its age, and what
// the installation's status joins.
func platform(pool keysDB, provider kek.Provider, d Domains) Platform {
	q := queue.New(pool)
	return Platform{
		Queues: q,
		Dead:   q,
		RotateKey: func(ctx context.Context) (uint32, error) {
			return rotateKeys(ctx, pool, q, provider, 0)
		},
		Processes:    func(ctx context.Context) ([]heartbeat.Process, error) { return heartbeat.Seen(ctx, pool) },
		Dependencies: d.Health,
		Pools:        d.Workers.PoolStatuses,
	}
}

// serving is object storage as every role's domains and the API hold it:
// blob records over objectstore.WriterOnly of the store, so no serve
// dependency holds the Store, and the fs driver's routes.
func serving(c objectstore.Config, pool queue.DB, keys *crypt.Keyring, o objects) Blobs {
	w := objectstore.WriterOnly(o.store)
	return Blobs{
		Objects: blobs.New(pool, queue.New(pool), w, keys, c),
		Routes:  o.routes,
	}
}
