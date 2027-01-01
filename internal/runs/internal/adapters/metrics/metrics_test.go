package metrics_test

import (
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/adapters/metrics"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// TestUnitRunMetrics checks the series of a run that is created and fails,
// and of the runs that wait for a private and for a public worker.
func TestUnitRunMetrics(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	m, err := metrics.New(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	run := lifecycle.Run{
		ID: kernel.NewULID(), Type: kernel.RunTypeTracked, State: kernel.RunStateQueued, CreatedAt: at, StateChangedAt: at,
	}
	m.Moved(t.Context(), run, "")
	run.State, run.StateChangedAt = kernel.RunStateFailed, at.Add(90*time.Second)
	m.Moved(t.Context(), run, kernel.RunStateQueued)
	pool := kernel.NewULID()
	m.Pending(map[kernel.ULID]int{pool: 2, {}: 1})

	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	series := func(name string, set attribute.Set, v float64) {
		got[name+" "+set.Encoded(attribute.DefaultEncoder())] = v
	}
	for _, i := range data.ScopeMetrics[0].Metrics {
		switch d := i.Data.(type) {
		case metricdata.Sum[int64]:
			for _, p := range d.DataPoints {
				series(i.Name, p.Attributes, float64(p.Value))
			}
		case metricdata.Histogram[float64]:
			for _, p := range d.DataPoints {
				series(i.Name, p.Attributes, p.Sum)
			}
		case metricdata.Gauge[float64]:
			for _, p := range d.DataPoints {
				series(i.Name, p.Attributes, p.Value)
			}
		}
	}
	want := map[string]float64{
		"infraweave.runs.transitions from=NONE,run_type=TRACKED,to=QUEUED":   1,
		"infraweave.runs.transitions from=QUEUED,run_type=TRACKED,to=FAILED": 1,
		"infraweave.runs.duration final_state=FAILED,run_type=TRACKED":       90,
		"infraweave.runs.pending worker_pool_id=" + pool.String():            2,
		"infraweave.runs.pending worker_pool_id=public":                      1,
	}
	if len(got) != len(want) {
		t.Errorf("got %v", got)
	}
	for name, v := range want {
		if got[name] != v {
			t.Errorf("%s is %v, want %v", name, got[name], v)
		}
	}
}

// refusing refuses the one kind of instrument it names.
type refusing struct {
	noop.Meter

	kind string
}

var errRefused = errors.New("instrument refused")

func (r refusing) Int64Counter(n string, o ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	if r.kind == "counter" {
		return nil, errRefused
	}
	return r.Meter.Int64Counter(n, o...)
}

func (r refusing) Float64Histogram(n string, o ...metric.Float64HistogramOption) (metric.Float64Histogram, error) {
	if r.kind == "histogram" {
		return nil, errRefused
	}
	return r.Meter.Float64Histogram(n, o...)
}

func (r refusing) Float64ObservableGauge(n string, o ...metric.Float64ObservableGaugeOption) (metric.Float64ObservableGauge, error) {
	if r.kind == "gauge" {
		return nil, errRefused
	}
	return r.Meter.Float64ObservableGauge(n, o...)
}

func TestUnitRunMetricsRefused(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"counter", "histogram", "gauge"} {
		if _, err := metrics.New(refusing{kind: kind}, time.Minute); !errors.Is(err, errRefused) {
			t.Errorf("%s: %v", kind, err)
		}
	}
}
