package observe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/weaveplatform/infraweave/internal/platform/buildinfo"
)

// The collectors telemetry.account_metrics.collectors names.
const (
	CollectPublicWorkerPool = "publicworkerpool"
	CollectWorkerPools      = "workerpools"
	CollectUsage            = "usage"
	CollectAggregates       = "aggregates"
)

// AccountMetricsConfig is telemetry.account_metrics: what GET
// /metrics/accounts serves.
type AccountMetricsConfig struct {
	Enabled    bool     `mapstructure:"enabled"`
	Collectors []string `mapstructure:"collectors"`
	// ScrapeTimeout is one deadline for the whole scrape.
	ScrapeTimeout time.Duration `mapstructure:"scrape_timeout"`
	// PartialScrapes serves the collectors that succeeded when others fail.
	PartialScrapes bool `mapstructure:"partial_scrapes"`
}

func (c AccountMetricsConfig) validate() error {
	var errs []error
	known := []string{CollectPublicWorkerPool, CollectWorkerPools, CollectUsage, CollectAggregates}
	for i, name := range c.Collectors {
		if !slices.Contains(known, name) || slices.Contains(c.Collectors[:i], name) {
			errs = append(errs, fmt.Errorf("%w: telemetry.account_metrics.collectors must be different ones of %s, got %q",
				ErrTelemetryConfig, strings.Join(known, ", "), name))
		}
	}
	if c.Enabled && len(c.Collectors) == 0 {
		errs = append(errs, fmt.Errorf("%w: telemetry.account_metrics.collectors is empty: set telemetry.account_metrics.enabled to false to serve none",
			ErrTelemetryConfig))
	}
	if c.ScrapeTimeout <= 0 {
		errs = append(errs, fmt.Errorf("%w: telemetry.account_metrics.scrape_timeout must be above 0, got %s",
			ErrTelemetryConfig, c.ScrapeTimeout))
	}
	return errors.Join(errs...)
}

// Tenant is an account and its organization, by their slugs.
type Tenant struct{ Account, Organization string }

// PublicWorkerPool is the public pool as one account uses it. Parallelism is
// nil for an account without a limit, whose series is then left out.
type PublicWorkerPool struct {
	Tenant

	Pending, Busy int
	Parallelism   *int64
}

// WorkerPool is one private pool and its workers.
type WorkerPool struct {
	Tenant

	ID, Name                        string
	Pending, Busy, Workers, Drained int
}

// Usage is what an account used from From up to, not including, To.
type Usage struct {
	Tenant

	From, To        time.Time
	Private, Public time.Duration
	Seats           int64
}

// AccountSources read every account's figures, each for one collector.
type AccountSources struct {
	PublicWorkerPools func(context.Context) ([]PublicWorkerPool, error)
	WorkerPools       func(context.Context) ([]WorkerPool, error)
	Usage             func(context.Context) ([]Usage, error)
}

// errUnsupported is a collector whose figures infraweave has no source for.
var errUnsupported = errors.New("not supported")

// collect reads one collector's series.
type collect func(context.Context) ([]prometheus.Metric, error)

// AccountMetrics serves every account's figures, read at each scrape, under
// the names of Spacelift's exporter with infraweave's prefix.
//
// ref: decision 0017 § "Account metrics"
type AccountMetrics struct {
	config     AccountMetricsConfig
	collectors map[string]collect
	log        *slog.Logger
}

// NewAccountMetrics serves the collectors c names from sources.
func NewAccountMetrics(c AccountMetricsConfig, sources AccountSources, log *slog.Logger) *AccountMetrics {
	all := map[string]collect{
		CollectPublicWorkerPool: gather(sources.PublicWorkerPools, PublicWorkerPool.series),
		CollectWorkerPools:      gather(sources.WorkerPools, WorkerPool.series),
		CollectUsage:            gather(sources.Usage, Usage.series),
		CollectAggregates:       func(context.Context) ([]prometheus.Metric, error) { return nil, errUnsupported },
	}
	maps.DeleteFunc(all, func(name string, _ collect) bool { return !slices.Contains(c.Collectors, name) })
	return &AccountMetrics{config: c, collectors: all, log: log}
}

func gather[T any](read func(context.Context) ([]T, error), series func(T) []prometheus.Metric) collect {
	return func(ctx context.Context) ([]prometheus.Metric, error) {
		figures, err := read(ctx)
		if err != nil {
			return nil, err
		}
		var out []prometheus.Metric
		for _, f := range figures {
			out = append(out, series(f)...)
		}
		return out, nil
	}
}

// collected is what one collector answered, and how long it took.
type collected struct {
	name    string
	metrics []prometheus.Metric
	err     error
	took    time.Duration
}

// ServeHTTP answers a scrape: 200 when every collector succeeds, or with
// partial scrapes when one does, and otherwise 500 naming each that failed.
func (a *AccountMetrics) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	began := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), a.config.ScrapeTimeout)
	defer cancel()
	// Buffered, so a collector the deadline leaves behind can still end.
	answers := make(chan collected, len(a.collectors))
	for name, c := range a.collectors {
		go func() { answers <- run(ctx, name, c) }()
	}
	var (
		out    []prometheus.Metric
		failed []string
	)
	for range a.collectors {
		got := <-answers
		if got.err != nil {
			a.log.WarnContext(ctx, "an account metrics collector failed", "collector", got.name, "error", got.err)
			failed = append(failed, fmt.Sprintf("collector %s: %v", got.name, got.err))
		}
		out = append(out, got.metrics...)
		out = append(out,
			sample(scrapeSuccess, truth(got.err == nil), got.name),
			sample(scrapeSupported, truth(!errors.Is(got.err, errUnsupported)), got.name),
			sample(scrapeCollectorDuration, got.took.Seconds(), got.name))
	}
	if len(failed) == len(a.collectors) || (len(failed) > 0 && !a.config.PartialScrapes) {
		slices.Sort(failed)
		http.Error(w, strings.Join(failed, "\n"), http.StatusInternalServerError)
		return
	}

	out = append(out, sample(scrapeDuration, time.Since(began).Seconds()),
		sample(accountsBuildInfo, 1, buildinfo.Version(), buildinfo.Commit(), runtime.Version()))
	registry := prometheus.NewRegistry()
	registry.MustRegister(constant(out))
	promhttp.HandlerFor(registry, promhttp.HandlerOpts{
		ErrorLog: slog.NewLogLogger(a.log.Handler(), slog.LevelWarn),
	}).ServeHTTP(w, r)
}

// run calls c until ctx ends. A collector that panics has failed, and one
// that outlives ctx is left to end by itself.
func run(ctx context.Context, name string, c collect) collected {
	began := time.Now()
	done := make(chan collected, 1)
	go func() {
		out := collected{name: name}
		defer func() {
			if p := recover(); p != nil {
				out.metrics, out.err = nil, fmt.Errorf("panicked: %v", p) //nolint:err113 // a panic has no error of its own
			}
			done <- out
		}()
		out.metrics, out.err = c(ctx)
	}()
	var out collected
	select {
	case out = <-done:
	case <-ctx.Done():
		out = collected{name: name, err: ctx.Err()}
	}
	out.took = time.Since(began)
	return out
}

// constant is a scrape's finished series. Describing none makes the registry
// check them as it gathers.
type constant []prometheus.Metric

func (constant) Describe(chan<- *prometheus.Desc) {}

func (c constant) Collect(ch chan<- prometheus.Metric) {
	for _, m := range c {
		ch <- m
	}
}

func describe(name, help string, labels ...string) *prometheus.Desc {
	return prometheus.NewDesc("infraweave_"+name, help, labels, nil)
}

func perAccount(name, help string, labels ...string) *prometheus.Desc {
	return describe(name, help, append([]string{"account", "organization"}, labels...)...)
}

func perPool(name, help string) *prometheus.Desc {
	return perAccount(name, help, "worker_pool_id", "worker_pool_name")
}

var (
	publicPending     = perAccount("public_worker_pool_runs_pending", "The account's runs waiting for a public worker")
	publicBusy        = perAccount("public_worker_pool_workers_busy", "Public workers running the account's runs")
	publicParallelism = perAccount("public_worker_pool_parallelism", "Public workers the account may use at once; absent without a limit")

	poolPending = perPool("worker_pool_runs_pending", "Runs waiting for a worker of the pool")
	poolBusy    = perPool("worker_pool_workers_busy", "The pool's workers running a run")
	poolWorkers = perPool("worker_pool_workers", "The pool's registered workers")
	poolDrained = perPool("worker_pool_workers_drained", "The pool's workers that take no new run")

	periodStart = perAccount("current_billing_period_start_timestamp_seconds", "Start of the 30 days the usage series cover")
	periodEnd   = perAccount("current_billing_period_end_timestamp_seconds", "End of the 30 days the usage series cover")
	usedPrivate = perAccount("current_billing_period_used_private_seconds", "Time private workers spent on the account's runs")
	usedPublic  = perAccount("current_billing_period_used_public_seconds", "Time public workers spent on the account's runs")
	usedSeats   = perAccount("current_billing_period_used_seats", "Seats the account's users and API keys hold")

	scrapeSuccess           = describe("scrape_collector_success", "Whether the collector succeeded", "collector")
	scrapeSupported         = describe("scrape_collector_supported", "Whether infraweave can supply the collector's figures", "collector")
	scrapeCollectorDuration = describe("scrape_collector_duration_seconds", "Time the collector took", "collector")
	scrapeDuration          = describe("scrape_duration_seconds", "Time the scrape took")
	accountsBuildInfo       = describe("build_info", "The running build", "version", "commit", "goversion")
)

func sample(d *prometheus.Desc, v float64, labels ...string) prometheus.Metric {
	return prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, labels...)
}

func truth(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func (p PublicWorkerPool) series() []prometheus.Metric {
	out := []prometheus.Metric{
		sample(publicPending, float64(p.Pending), p.Account, p.Organization),
		sample(publicBusy, float64(p.Busy), p.Account, p.Organization),
	}
	if p.Parallelism != nil {
		out = append(out, sample(publicParallelism, float64(*p.Parallelism), p.Account, p.Organization))
	}
	return out
}

func (p WorkerPool) series() []prometheus.Metric {
	of := []string{p.Account, p.Organization, p.ID, p.Name}
	return []prometheus.Metric{
		sample(poolPending, float64(p.Pending), of...),
		sample(poolBusy, float64(p.Busy), of...),
		sample(poolWorkers, float64(p.Workers), of...),
		sample(poolDrained, float64(p.Drained), of...),
	}
}

func (u Usage) series() []prometheus.Metric {
	return []prometheus.Metric{
		sample(periodStart, float64(u.From.Unix()), u.Account, u.Organization),
		sample(periodEnd, float64(u.To.Unix()), u.Account, u.Organization),
		sample(usedPrivate, u.Private.Seconds(), u.Account, u.Organization),
		sample(usedPublic, u.Public.Seconds(), u.Account, u.Organization),
		sample(usedSeats, float64(u.Seats), u.Account, u.Organization),
	}
}
