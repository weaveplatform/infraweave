package observe

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	prometheusexporter "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/exemplar"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"

	"github.com/weaveplatform/infraweave/internal/platform/buildinfo"
)

// The metric exporters telemetry.metrics.exporter names, and the protocols
// telemetry.otlp.protocol does.
const (
	ExporterPrometheus = "prometheus"
	ExporterOTLP       = "otlp"

	ProtocolGRPC = "grpc"
	ProtocolHTTP = "http/protobuf"
)

// flushTimeout caps the last push at shutdown.
//
// ref: decision 0017 § "Shutdown"
const flushTimeout = 5 * time.Second

// TelemetryConfig holds the settings under telemetry.
type TelemetryConfig struct {
	Metrics MetricsConfig `mapstructure:"metrics"`
	Traces  TracesConfig  `mapstructure:"traces"`
	Logs    LogsConfig    `mapstructure:"logs"`
	OTLP    OTLPConfig    `mapstructure:"otlp"`
	// AccountMetrics is GET /metrics/accounts.
	AccountMetrics AccountMetricsConfig `mapstructure:"account_metrics"`
	// Environment names the installation, such as production, as every
	// signal's deployment.environment.name.
	Environment string `mapstructure:"environment"`
}

// MetricsConfig is telemetry.metrics.
type MetricsConfig struct {
	// Exporter is prometheus, which serves GET /metrics alone, or otlp,
	// which pushes the same instruments to the OTLP endpoint as well.
	Exporter string `mapstructure:"exporter"`
}

// OTLPConfig is telemetry.otlp: the collector every signal goes to. An
// empty field leaves the choice to the standard OTEL_EXPORTER_OTLP_*
// variables.
type OTLPConfig struct {
	Endpoint string `mapstructure:"endpoint"`
	Protocol string `mapstructure:"protocol"`
}

// TelemetryDefaults serve metrics to a scrape and push nothing; a tenth of
// the traces go to an exporter that is turned on.
func TelemetryDefaults() TelemetryConfig {
	return TelemetryConfig{
		Metrics: MetricsConfig{Exporter: ExporterPrometheus},
		Traces:  TracesConfig{Exporter: ExporterNone, SampleRatio: 0.1},
		Logs:    LogsConfig{Exporter: ExporterNone},
		AccountMetrics: AccountMetricsConfig{
			Enabled:       true,
			Collectors:    []string{CollectPublicWorkerPool, CollectWorkerPools, CollectUsage},
			ScrapeTimeout: 5 * time.Second,
		},
	}
}

// ErrTelemetryConfig marks an invalid telemetry setting.
var ErrTelemetryConfig = errors.New("invalid telemetry configuration")

// Validate rejects an exporter, sample ratio, endpoint or protocol
// infraweave can't use.
func (c TelemetryConfig) Validate() error {
	errs := []error{c.AccountMetrics.validate(), c.Logs.Validate("telemetry.logs")}
	if e := c.Metrics.Exporter; e != ExporterPrometheus && e != ExporterOTLP {
		errs = append(errs, fmt.Errorf("%w: telemetry.metrics.exporter must be %s or %s, got %q",
			ErrTelemetryConfig, ExporterPrometheus, ExporterOTLP, e))
	}
	if e := c.Traces.Exporter; e != ExporterNone && e != ExporterOTLP {
		errs = append(errs, fmt.Errorf("%w: telemetry.traces.exporter must be %s or %s, got %q",
			ErrTelemetryConfig, ExporterNone, ExporterOTLP, e))
	}
	// Written so that NaN, which fails every comparison, is refused.
	if r := c.Traces.SampleRatio; !(r >= 0 && r <= 1) { //nolint:staticcheck // as above
		errs = append(errs, fmt.Errorf("%w: telemetry.traces.sample_ratio must be from 0 to 1, got %v",
			ErrTelemetryConfig, r))
	}
	if p := c.OTLP.Protocol; p != "" && p != ProtocolGRPC && p != ProtocolHTTP {
		errs = append(errs, fmt.Errorf("%w: telemetry.otlp.protocol must be %s or %s, got %q",
			ErrTelemetryConfig, ProtocolGRPC, ProtocolHTTP, p))
	}
	if e := c.OTLP.Endpoint; e != "" {
		if u, err := url.Parse(e); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("%w: telemetry.otlp.endpoint %q is not an http or https URL",
				ErrTelemetryConfig, e))
		}
	}
	return errors.Join(errs...)
}

// Metrics is a process's meter provider and what reads it: GET /metrics
// always, and a push to the OTLP endpoint when the settings ask for one.
type Metrics struct {
	provider *sdkmetric.MeterProvider
	resource *resource.Resource
	scrape   http.Handler
	// failures, traceFailures and logFailures count each signal's failed
	// exports.
	failures, traceFailures, logFailures atomic.Int64
}

// NewMetrics builds the process's meter provider for the process mode mode.
// An OTLP exporter that can't be built is logged and left out, because
// telemetry never stops a server from starting.
//
// ref: decision 0017
func NewMetrics(ctx context.Context, c TelemetryConfig, mode string, log *slog.Logger) (*Metrics, error) {
	registry := prometheus.NewRegistry()
	// Each instrument's name is unique across scopes, so the scope's labels
	// would only widen every series.
	scraped, err := prometheusexporter.New(
		prometheusexporter.WithRegisterer(registry), prometheusexporter.WithoutScopeInfo())
	if err != nil {
		return nil, fmt.Errorf("observe: metrics: %w", err)
	}
	m := &Metrics{resource: processResource(mode, c.Environment), scrape: promhttp.HandlerFor(registry, promhttp.HandlerOpts{
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		// The plain format has no exemplars. A scraper that prefers
		// OpenMetrics gets them.
		EnableOpenMetrics: true,
	})}
	options := []sdkmetric.Option{
		sdkmetric.WithReader(scraped), sdkmetric.WithResource(m.resource), sdkmetric.WithExemplarFilter(exemplar.TraceBasedFilter),
	}
	if c.Metrics.Exporter == ExporterOTLP {
		pushed, err := otlpMetrics(ctx, c.OTLP)
		if err != nil {
			log.ErrorContext(ctx, "metrics are not pushed: the OTLP exporter is misconfigured", "error", err)
		} else {
			options = append(options, sdkmetric.WithReader(sdkmetric.NewPeriodicReader(
				&counted{Exporter: pushed, failures: &m.failures, warnings: NewWarnings(log, time.Now)})))
		}
	}
	m.provider = sdkmetric.NewMeterProvider(options...)
	if err := m.register(); err != nil {
		return nil, fmt.Errorf("observe: metrics: %w", err)
	}
	return m, nil
}

// processResource names the process that emits telemetry: infraweave for
// infraweave all, infraweave-<mode> for a process of one role.
func processResource(mode, environment string) *resource.Resource {
	name := Service
	if mode != "" && mode != "serve,scheduler" {
		name += "-" + mode
	}
	attributes := []attribute.KeyValue{
		attribute.String("service.name", name),
		attribute.String("service.version", buildinfo.Version()),
		attribute.String("service.instance.id", uuid.NewString()),
	}
	if environment != "" {
		attributes = append(attributes, attribute.String("deployment.environment.name", environment))
	}
	return resource.NewSchemaless(attributes...)
}

// protocolOf is the OTLP protocol of a signal: c's, or what the signal's own
// variable or the common one names, or empty.
func protocolOf(c OTLPConfig, variable string) string {
	return cmp.Or(c.Protocol, os.Getenv(variable), os.Getenv("OTEL_EXPORTER_OTLP_PROTOCOL"))
}

// otlpMetrics is the exporter c and the standard variables name.
func otlpMetrics(ctx context.Context, c OTLPConfig) (sdkmetric.Exporter, error) {
	protocol := protocolOf(c, "OTEL_EXPORTER_OTLP_METRICS_PROTOCOL")
	switch protocol {
	case "", ProtocolGRPC:
		var o []otlpmetricgrpc.Option
		if c.Endpoint != "" {
			o = append(o, otlpmetricgrpc.WithEndpointURL(c.Endpoint))
		}
		return otlpmetricgrpc.New(ctx, o...) //nolint:wrapcheck // logged as it is
	case ProtocolHTTP:
		var o []otlpmetrichttp.Option
		if c.Endpoint != "" {
			endpoint, err := url.JoinPath(c.Endpoint, "v1", "metrics")
			if err != nil {
				return nil, fmt.Errorf("telemetry.otlp.endpoint: %w", err)
			}
			o = append(o, otlpmetrichttp.WithEndpointURL(endpoint))
		}
		return otlpmetrichttp.New(ctx, o...) //nolint:wrapcheck // logged as it is
	}
	return nil, fmt.Errorf("%w: OTLP protocol %q", ErrTelemetryConfig, protocol)
}

// register adds the instruments about the process and its telemetry.
func (m *Metrics) register() error {
	meter := m.provider.Meter("infraweave/observe")
	build := metric.WithAttributes(attribute.String("version", buildinfo.Version()),
		attribute.String("commit", buildinfo.Commit()), attribute.String("goversion", runtime.Version()))
	_, err := meter.Int64ObservableGauge("infraweave.build.info",
		metric.WithDescription("Always 1, with the running binary's version, commit and Go release"),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			o.Observe(1, build)
			return nil
		}))
	_, failed := meter.Int64ObservableCounter("infraweave.telemetry.export_failures",
		metric.WithDescription("Exports the OTLP endpoint did not take"), metric.WithUnit("{export}"),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			o.Observe(m.failures.Load(), metric.WithAttributes(attribute.String("signal", "metrics")))
			o.Observe(m.traceFailures.Load(), metric.WithAttributes(attribute.String("signal", "traces")))
			o.Observe(m.logFailures.Load(), metric.WithAttributes(attribute.String("signal", "logs")))
			return nil
		}))
	return errors.Join(err, failed, measureProcess(m.provider))
}

// Provider gives each domain its meter.
func (m *Metrics) Provider() metric.MeterProvider { return m.provider }

// ServeHTTP answers a scrape from the instruments' values in memory.
func (m *Metrics) ServeHTTP(w http.ResponseWriter, r *http.Request) { m.scrape.ServeHTTP(w, r) }

// Shutdown pushes what is not pushed yet, for at most flushTimeout, even
// when ctx has ended.
func (m *Metrics) Shutdown(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), flushTimeout)
	defer cancel()
	if err := m.provider.Shutdown(ctx); err != nil {
		return fmt.Errorf("observe: flush metrics: %w", err)
	}
	return nil
}

// counted counts and logs the exports that fail. It answers no error, which
// the SDK would print to stderr outside the process's logger.
type counted struct {
	sdkmetric.Exporter

	failures *atomic.Int64
	warnings *Warnings
}

func (c *counted) Export(ctx context.Context, data *metricdata.ResourceMetrics) error {
	if err := c.Exporter.Export(ctx, data); err != nil {
		c.failures.Add(1)
		c.warnings.Warn(ctx, "otlp", "metrics export failed", "error", err)
	}
	return nil
}

// Reading is one series of a Gauge: its value and its attributes.
type Reading struct {
	Value      float64
	Attributes []attribute.KeyValue
}

// Gauge holds figures read from the database in memory, so a scrape reads
// none. Each Set replaces every series, so one that is gone from the
// database is gone from the next scrape.
type Gauge struct {
	keep time.Duration
	now  func() time.Time

	mu       sync.Mutex
	readings []Reading
	at       time.Time
}

// NewGauge registers the gauge name on meter. Its readings are served for
// keep after the Set that gave them: a figure whose refresh has stopped, or
// has moved to another replica, disappears instead of staying at its last
// value.
func NewGauge(meter metric.Meter, name, description, unit string, keep time.Duration, now func() time.Time) (*Gauge, error) {
	g := &Gauge{keep: keep, now: now}
	_, err := meter.Float64ObservableGauge(name, metric.WithDescription(description), metric.WithUnit(unit),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			g.mu.Lock()
			defer g.mu.Unlock()
			if g.now().Sub(g.at) > g.keep {
				return nil
			}
			for _, r := range g.readings {
				o.Observe(r.Value, metric.WithAttributes(r.Attributes...))
			}
			return nil
		}))
	if err != nil {
		return nil, fmt.Errorf("observe: %s: %w", name, err)
	}
	return g, nil
}

// Set replaces the gauge's series with readings.
func (g *Gauge) Set(readings []Reading) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.readings, g.at = readings, g.now()
}
