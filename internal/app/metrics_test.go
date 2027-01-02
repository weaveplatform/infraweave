package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/instruments"
)

// unmetered records nothing, for tests that read no metric.
var unmetered = noop.NewMeterProvider()

// instrumentSet are the instruments created through a namingProvider: the metric
// that each becomes, by the instrument's name.
type instrumentSet struct {
	mu  sync.Mutex
	all map[string]instruments.Metric
}

func (r *instrumentSet) add(name, unit, kind string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all[name] = instruments.Of(name, unit, kind)
}

// metrics are those of r and of the provider itself, which a scrape shows,
// by name. The labels are those the scrape shows, if it shows the metric.
func (r *instrumentSet) metrics(t testing.TB, scrape string) map[string]instruments.Metric {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]instruments.Metric{}
	for _, m := range r.all {
		out[m.Name] = m
	}
	for name, family := range families(t, scrape) {
		if name == "target_info" {
			continue // describes the process, not a measurement
		}
		m := instruments.Metric{Name: name, Type: strings.ToLower(family.GetType().String()), Labels: []string{}}
		for _, series := range family.GetMetric() {
			for _, l := range series.GetLabel() {
				if !slices.Contains(m.Labels, l.GetName()) {
					m.Labels = append(m.Labels, l.GetName())
				}
			}
		}
		out[name] = m
	}
	return out
}

func families(t testing.TB, scrape string) map[string]*dto.MetricFamily {
	t.Helper()
	parser := expfmt.NewTextParser(model.UTF8Validation)
	out, err := parser.TextToMetricFamilies(strings.NewReader(scrape))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

type namingProvider struct {
	metric.MeterProvider

	names *instrumentSet
}

func (p namingProvider) Meter(name string, o ...metric.MeterOption) metric.Meter {
	return namingMeter{p.MeterProvider.Meter(name, o...), p.names}
}

type namingMeter struct {
	metric.Meter

	names *instrumentSet
}

func (m namingMeter) Int64Counter(name string, o ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	m.names.add(name, metric.NewInt64CounterConfig(o...).Unit(), instruments.Counter)
	return m.Meter.Int64Counter(name, o...)
}

func (m namingMeter) Int64UpDownCounter(name string, o ...metric.Int64UpDownCounterOption) (metric.Int64UpDownCounter, error) {
	m.names.add(name, metric.NewInt64UpDownCounterConfig(o...).Unit(), instruments.Gauge)
	return m.Meter.Int64UpDownCounter(name, o...)
}

func (m namingMeter) Int64Histogram(name string, o ...metric.Int64HistogramOption) (metric.Int64Histogram, error) {
	m.names.add(name, metric.NewInt64HistogramConfig(o...).Unit(), instruments.Histogram)
	return m.Meter.Int64Histogram(name, o...)
}

func (m namingMeter) Int64Gauge(name string, o ...metric.Int64GaugeOption) (metric.Int64Gauge, error) {
	m.names.add(name, metric.NewInt64GaugeConfig(o...).Unit(), instruments.Gauge)
	return m.Meter.Int64Gauge(name, o...)
}

func (m namingMeter) Int64ObservableCounter(name string, o ...metric.Int64ObservableCounterOption) (metric.Int64ObservableCounter, error) {
	m.names.add(name, metric.NewInt64ObservableCounterConfig(o...).Unit(), instruments.Counter)
	return m.Meter.Int64ObservableCounter(name, o...)
}

func (m namingMeter) Int64ObservableUpDownCounter(name string, o ...metric.Int64ObservableUpDownCounterOption) (metric.Int64ObservableUpDownCounter, error) {
	m.names.add(name, metric.NewInt64ObservableUpDownCounterConfig(o...).Unit(), instruments.Gauge)
	return m.Meter.Int64ObservableUpDownCounter(name, o...)
}

func (m namingMeter) Int64ObservableGauge(name string, o ...metric.Int64ObservableGaugeOption) (metric.Int64ObservableGauge, error) {
	m.names.add(name, metric.NewInt64ObservableGaugeConfig(o...).Unit(), instruments.Gauge)
	return m.Meter.Int64ObservableGauge(name, o...)
}

func (m namingMeter) Float64Counter(name string, o ...metric.Float64CounterOption) (metric.Float64Counter, error) {
	m.names.add(name, metric.NewFloat64CounterConfig(o...).Unit(), instruments.Counter)
	return m.Meter.Float64Counter(name, o...)
}

func (m namingMeter) Float64UpDownCounter(name string, o ...metric.Float64UpDownCounterOption) (metric.Float64UpDownCounter, error) {
	m.names.add(name, metric.NewFloat64UpDownCounterConfig(o...).Unit(), instruments.Gauge)
	return m.Meter.Float64UpDownCounter(name, o...)
}

func (m namingMeter) Float64Histogram(name string, o ...metric.Float64HistogramOption) (metric.Float64Histogram, error) {
	m.names.add(name, metric.NewFloat64HistogramConfig(o...).Unit(), instruments.Histogram)
	return m.Meter.Float64Histogram(name, o...)
}

func (m namingMeter) Float64Gauge(name string, o ...metric.Float64GaugeOption) (metric.Float64Gauge, error) {
	m.names.add(name, metric.NewFloat64GaugeConfig(o...).Unit(), instruments.Gauge)
	return m.Meter.Float64Gauge(name, o...)
}

func (m namingMeter) Float64ObservableCounter(name string, o ...metric.Float64ObservableCounterOption) (metric.Float64ObservableCounter, error) {
	m.names.add(name, metric.NewFloat64ObservableCounterConfig(o...).Unit(), instruments.Counter)
	return m.Meter.Float64ObservableCounter(name, o...)
}

func (m namingMeter) Float64ObservableUpDownCounter(name string, o ...metric.Float64ObservableUpDownCounterOption) (metric.Float64ObservableUpDownCounter, error) {
	m.names.add(name, metric.NewFloat64ObservableUpDownCounterConfig(o...).Unit(), instruments.Gauge)
	return m.Meter.Float64ObservableUpDownCounter(name, o...)
}

func (m namingMeter) Float64ObservableGauge(name string, o ...metric.Float64ObservableGaugeOption) (metric.Float64ObservableGauge, error) {
	m.names.add(name, metric.NewFloat64ObservableGaugeConfig(o...).Unit(), instruments.Gauge)
	return m.Meter.Float64ObservableGauge(name, o...)
}

// ownName is the form of an instrument's name: infraweave's own, or the
// semantic convention's for an HTTP server.
var ownName = regexp.MustCompile(`^infraweave(\.[a-z][a-z0-9_]*){2,}$|^http\.server\.`)

// nameFaults are what is wrong with the names of registered instruments.
func nameFaults(names []string) []string {
	var out []string
	for _, n := range names {
		if !ownName.MatchString(n) {
			out = append(out, n+" is not named infraweave.<area>.<name>")
		}
	}
	return out
}

// listFaults are where the metrics a server has differ from listed ones. Only
// a metric that was scraped has labels to compare.
func listFaults(got map[string]instruments.Metric, listed []instruments.Metric) []string {
	var out []string
	rest := maps.Clone(got)
	for _, want := range listed {
		m, ok := got[want.Name]
		delete(rest, want.Name)
		if ok && m.Labels == nil {
			m.Labels = want.Labels
		}
		if !ok || m.String() != want.String() {
			out = append(out, fmt.Sprintf("the list has %q, the server %q", want, m))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(rest)) {
		out = append(out, fmt.Sprintf("the list lacks %q", rest[name]))
	}
	return out
}

// labelFaults are the labels of a scrape that break the cardinality rule: a
// label named for what a caller creates, or one whose value is an ID, but
// for worker pools, whose number the operator bounds.
func labelFaults(t testing.TB, scrape string) []string {
	t.Helper()
	unbounded := []string{"stack", "stack_id", "run", "run_id", "user", "user_id", "account", "account_id", "request_id"}
	var out []string
	for name, family := range families(t, scrape) {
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
	got := nameFaults([]string{"infraweave.queue.jobs", "queueJobs"})
	want := []string{"queueJobs is not named infraweave.<area>.<name>"}
	if !slices.Equal(got, want) {
		t.Errorf("name faults %q, want %q", got, want)
	}
	metric := func(name string, labels ...string) instruments.Metric {
		return instruments.Metric{Name: name, Type: instruments.Gauge, Labels: labels}
	}
	got = listFaults(
		map[string]instruments.Metric{"a": metric("a", "x"), "b": metric("b", "x"), "c": metric("c"), "d": metric("d")},
		[]instruments.Metric{metric("a", "x"), metric("b", "y"), metric("c", "z"), metric("e")})
	want = []string{`the list has "b gauge y", the server "b gauge x"`, `the list has "e gauge", the server " "`, `the list lacks "d gauge"`}
	if !slices.Equal(got, want) {
		t.Errorf("list faults %q, want %q", got, want)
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
	created := &instrumentSet{all: map[string]instruments.Metric{}}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan error, 1)
	go func() {
		done <- runObserved(ctx, c, slog.New(slog.DiscardHandler), ModeAll, metrics,
			namingProvider{metrics.Provider(), created}, tracenoop.NewTracerProvider())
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
	got := created.metrics(t, scraped)
	if faults := nameFaults(slices.Sorted(maps.Keys(created.all))); len(faults) > 0 {
		t.Errorf("instruments:\n%s", strings.Join(faults, "\n"))
	}
	if faults := listFaults(got, instruments.Listed(t, instruments.Server, "")); len(faults) > 0 {
		t.Errorf("%s:\n%s", instruments.Server, strings.Join(faults, "\n"))
	}
	if faults := labelFaults(t, scraped); len(faults) > 0 {
		t.Errorf("labels:\n%s", strings.Join(faults, "\n"))
	}
	stop()
	if err := <-done; err != nil {
		t.Errorf("the server stopped with %v", err)
	}
}
