package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/test/deps"
)

// unmetered records nothing, for tests that read no metric.
var unmetered = noop.NewMeterProvider()

// instrumentNames are every instrument a server registers on the meters it
// gives its domains. A change that adds one adds its name.
//
// ref: decision 0017 § "Metrics"
var instrumentNames = []string{
	"http.server.request.duration",
	"infraweave.cloud.azure.rotation.failing",
	"infraweave.db.pool.acquire_duration",
	"infraweave.health.check",
	"infraweave.db.pool.connections",
	"infraweave.db.size",
	"infraweave.dependency.duration",
	"infraweave.dependency.requests",
	"infraweave.audit.entries",
	"infraweave.audit.ship_lag",
	"infraweave.events.deliveries",
	"infraweave.events.delivery_duration",
	"infraweave.events.streams",
	"infraweave.events.streams_ended",
	"infraweave.features.skipped",
	"infraweave.integrity.orphans",
	"infraweave.objectstore.bytes",
	"infraweave.objectstore.objects",
	"infraweave.policy.duration",
	"infraweave.policy.evaluations",
	"infraweave.queue.attempts",
	"infraweave.queue.claim_latency",
	"infraweave.queue.dead",
	"infraweave.queue.job.duration",
	"infraweave.queue.jobs",
	"infraweave.queue.oldest_pending",
	"infraweave.ratelimit.rejections",
	"infraweave.runs.duration",
	"infraweave.runs.pending",
	"infraweave.runs.transitions",
	"infraweave.state.locks",
	"infraweave.vcs.check_action.refused",
	"infraweave.vcs.webhook.rejected",
	"infraweave.workers.connected",
	"infraweave.workers.outdated",
}

// names collects the instruments created through a namingProvider.
type names struct {
	mu  sync.Mutex
	all []string
}

func (n *names) add(name string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.all = append(n.all, name)
}

func (n *names) sorted() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Compact(slices.Sorted(slices.Values(n.all)))
}

type namingProvider struct {
	metric.MeterProvider

	names *names
}

func (p namingProvider) Meter(name string, o ...metric.MeterOption) metric.Meter {
	return namingMeter{p.MeterProvider.Meter(name, o...), p.names}
}

type namingMeter struct {
	metric.Meter

	names *names
}

func (m namingMeter) Int64Counter(name string, o ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	m.names.add(name)
	return m.Meter.Int64Counter(name, o...)
}

func (m namingMeter) Int64UpDownCounter(name string, o ...metric.Int64UpDownCounterOption) (metric.Int64UpDownCounter, error) {
	m.names.add(name)
	return m.Meter.Int64UpDownCounter(name, o...)
}

func (m namingMeter) Int64Histogram(name string, o ...metric.Int64HistogramOption) (metric.Int64Histogram, error) {
	m.names.add(name)
	return m.Meter.Int64Histogram(name, o...)
}

func (m namingMeter) Int64Gauge(name string, o ...metric.Int64GaugeOption) (metric.Int64Gauge, error) {
	m.names.add(name)
	return m.Meter.Int64Gauge(name, o...)
}

func (m namingMeter) Int64ObservableCounter(name string, o ...metric.Int64ObservableCounterOption) (metric.Int64ObservableCounter, error) {
	m.names.add(name)
	return m.Meter.Int64ObservableCounter(name, o...)
}

func (m namingMeter) Int64ObservableUpDownCounter(name string, o ...metric.Int64ObservableUpDownCounterOption) (metric.Int64ObservableUpDownCounter, error) {
	m.names.add(name)
	return m.Meter.Int64ObservableUpDownCounter(name, o...)
}

func (m namingMeter) Int64ObservableGauge(name string, o ...metric.Int64ObservableGaugeOption) (metric.Int64ObservableGauge, error) {
	m.names.add(name)
	return m.Meter.Int64ObservableGauge(name, o...)
}

func (m namingMeter) Float64Counter(name string, o ...metric.Float64CounterOption) (metric.Float64Counter, error) {
	m.names.add(name)
	return m.Meter.Float64Counter(name, o...)
}

func (m namingMeter) Float64UpDownCounter(name string, o ...metric.Float64UpDownCounterOption) (metric.Float64UpDownCounter, error) {
	m.names.add(name)
	return m.Meter.Float64UpDownCounter(name, o...)
}

func (m namingMeter) Float64Histogram(name string, o ...metric.Float64HistogramOption) (metric.Float64Histogram, error) {
	m.names.add(name)
	return m.Meter.Float64Histogram(name, o...)
}

func (m namingMeter) Float64Gauge(name string, o ...metric.Float64GaugeOption) (metric.Float64Gauge, error) {
	m.names.add(name)
	return m.Meter.Float64Gauge(name, o...)
}

func (m namingMeter) Float64ObservableCounter(name string, o ...metric.Float64ObservableCounterOption) (metric.Float64ObservableCounter, error) {
	m.names.add(name)
	return m.Meter.Float64ObservableCounter(name, o...)
}

func (m namingMeter) Float64ObservableUpDownCounter(name string, o ...metric.Float64ObservableUpDownCounterOption) (metric.Float64ObservableUpDownCounter, error) {
	m.names.add(name)
	return m.Meter.Float64ObservableUpDownCounter(name, o...)
}

func (m namingMeter) Float64ObservableGauge(name string, o ...metric.Float64ObservableGaugeOption) (metric.Float64ObservableGauge, error) {
	m.names.add(name)
	return m.Meter.Float64ObservableGauge(name, o...)
}

// ownName is the form of an instrument's name: infraweave's own, or the
// semantic convention's for an HTTP server.
var ownName = regexp.MustCompile(`^infraweave(\.[a-z][a-z0-9_]*){2,}$|^http\.server\.`)

// nameFaults are what is wrong with got, the instruments a server
// registered, against want.
func nameFaults(got, want []string) []string {
	var out []string
	for _, n := range got {
		if !ownName.MatchString(n) {
			out = append(out, n+" is not named infraweave.<area>.<name>")
		}
		if !slices.Contains(want, n) {
			out = append(out, n+" is not in the list")
		}
	}
	for _, n := range want {
		if !slices.Contains(got, n) {
			out = append(out, n+" is not registered")
		}
	}
	return out
}

// labelFaults are the labels of a scrape that break the cardinality rule: a
// label named for what a caller creates, or one whose value is an ID, but
// for worker pools, whose number the operator bounds.
func labelFaults(t testing.TB, scrape string) []string {
	t.Helper()
	parser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := parser.TextToMetricFamilies(strings.NewReader(scrape))
	if err != nil {
		t.Fatal(err)
	}
	unbounded := []string{"stack", "stack_id", "run", "run_id", "user", "user_id", "account", "account_id", "request_id"}
	var out []string
	for name, family := range families {
		for _, m := range family.GetMetric() {
			for _, l := range m.GetLabel() {
				var id kernel.ULID
				isID := id.UnmarshalText([]byte(l.GetValue())) == nil && l.GetName() != "worker_pool_id"
				if isID || slices.Contains(unbounded, l.GetName()) {
					out = append(out, name+" has the label "+l.GetName()+"="+l.GetValue())
				}
			}
		}
	}
	return out
}

// TestUnitMetricFaults holds the rules TestAccMetricNames applies to what
// they refuse.
func TestUnitMetricFaults(t *testing.T) {
	t.Parallel()
	got := nameFaults([]string{"infraweave.queue.jobs", "queueJobs"}, []string{"infraweave.queue.jobs", "infraweave.runs.pending"})
	want := []string{
		"queueJobs is not named infraweave.<area>.<name>", "queueJobs is not in the list",
		"infraweave.runs.pending is not registered",
	}
	if !slices.Equal(got, want) {
		t.Errorf("name faults %q, want %q", got, want)
	}
	labels := labelFaults(t, `# TYPE infraweave_runs_pending gauge
infraweave_runs_pending{worker_pool_id="01KACME000000000000000000A"} 1
# TYPE infraweave_runs_transitions_total counter
infraweave_runs_transitions_total{run_id="x"} 1
# TYPE infraweave_queue_jobs gauge
infraweave_queue_jobs{kind="01KACME000000000000000000A"} 1
`)
	slices.Sort(labels)
	want = []string{
		"infraweave_queue_jobs has the label kind=01KACME000000000000000000A",
		"infraweave_runs_transitions_total has the label run_id=x",
	}
	if !slices.Equal(labels, want) {
		t.Errorf("label faults %q, want %q", labels, want)
	}
}

// TestAccMetricNames starts a whole server and holds every instrument it
// registers to the list and the naming rule, and what it serves to the
// cardinality rule.
func TestAccMetricNames(t *testing.T) {
	c := local(t)
	c.Database.URL = sqltest.Open(t).Primary().Config().ConnString()
	metrics, err := observe.NewMetrics(t.Context(), c.Telemetry, ModeAll.String(), discard())
	if err != nil {
		t.Fatal(err)
	}
	registered := &names{}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() {
		done <- runObserved(ctx, c, slog.New(slog.DiscardHandler), ModeAll, metrics,
			namingProvider{metrics.Provider(), registered}, tracenoop.NewTracerProvider())
	}()
	var scraped string
	err = deps.Eventually(t.Context(), "a scrape to show the gauges", func(ctx context.Context) (bool, error) {
		select {
		case err := <-done:
			return false, errors.Join(deps.ErrPermanent, err)
		default:
		}
		w := httptest.NewRecorder()
		metrics.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/metrics", nil))
		scraped = w.Body.String()
		return strings.Contains(scraped, "infraweave_queue_oldest_pending_seconds{") &&
			strings.Contains(scraped, "infraweave_queue_attempts_total{"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if faults := nameFaults(registered.sorted(), instrumentNames); len(faults) > 0 {
		t.Errorf("instruments:\n%s", strings.Join(faults, "\n"))
	}
	if faults := labelFaults(t, scraped); len(faults) > 0 {
		t.Errorf("labels:\n%s", strings.Join(faults, "\n"))
	}
	// These belong to the meter provider itself.
	for _, name := range []string{
		"infraweave_build_info{", "infraweave_telemetry_export_failures_total{", "go_goroutine_count ", "process_memory_usage_bytes ",
	} {
		if !strings.Contains(scraped, name) {
			t.Errorf("the scrape has no %s", name)
		}
	}
	stop()
	if err := <-done; err != nil {
		t.Errorf("the server stopped with %v", err)
	}
}
