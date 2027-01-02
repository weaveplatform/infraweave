package metrics_test

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/metrics"
)

func TestUnitDeliveryMetricSDKCounts(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	m, err := metrics.New(provider.Meter("events-test"))
	if err != nil {
		t.Fatal(err)
	}
	m.Add(t.Context(), "commit_checks", "delivered", 2)
	m.Add(t.Context(), "commit_checks", "delivered", 3)
	m.Add(t.Context(), "commit_checks", "skipped", 1)
	m.Took(t.Context(), "inbox", 1500*time.Millisecond)
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, instrument := range scope.Metrics {
			if instrument.Name == "infraweave.events.delivery_duration" {
				took, ok := instrument.Data.(metricdata.Histogram[float64])
				if !ok || instrument.Unit != "s" || len(took.DataPoints) != 1 || took.DataPoints[0].Sum != 1.5 ||
					!took.DataPoints[0].Attributes.HasValue("sink") || took.DataPoints[0].Attributes.Len() != 1 {
					t.Fatalf("duration %+v", instrument)
				}
				continue
			}
			if instrument.Name != "infraweave.events.deliveries" {
				t.Fatalf("unexpected instrument %s", instrument.Name)
			}
			sum, ok := instrument.Data.(metricdata.Sum[int64])
			if !ok || !sum.IsMonotonic {
				t.Fatalf("not a counter: %+v", instrument.Data)
			}
			for _, point := range sum.DataPoints {
				sink, _ := point.Attributes.Value(attribute.Key("sink"))
				outcome, _ := point.Attributes.Value(attribute.Key("outcome"))
				if sink.AsString() != "commit_checks" || point.Attributes.Len() != 2 {
					t.Fatalf("attributes %+v", point.Attributes)
				}
				counts[outcome.AsString()] += point.Value
			}
		}
	}
	if counts["delivered"] != 5 || counts["skipped"] != 1 || len(counts) != 2 {
		t.Fatalf("counts %v", counts)
	}
}

type brokenMeter struct {
	metric.Meter
	name string
}

var errInstrument = errors.New("instrument unavailable")

func (b brokenMeter) refused(name string) error {
	if b.name == name {
		return errInstrument
	}
	return nil
}

func (b brokenMeter) Int64Counter(name string, _ ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	return nil, b.refused(name)
}

func (b brokenMeter) Int64UpDownCounter(name string, _ ...metric.Int64UpDownCounterOption) (metric.Int64UpDownCounter, error) {
	return nil, b.refused(name)
}

func (b brokenMeter) Float64Histogram(name string, _ ...metric.Float64HistogramOption) (metric.Float64Histogram, error) {
	return nil, b.refused(name)
}

func TestUnitDeliveryMetricConstructionFailure(t *testing.T) {
	for _, name := range []string{
		"infraweave.events.deliveries", "infraweave.events.delivery_duration", "infraweave.events.streams", "infraweave.events.streams_ended",
		"infraweave.audit.ship_lag",
	} {
		if _, err := metrics.New(brokenMeter{name: name}); !errors.Is(err, errInstrument) {
			t.Errorf("New without %s = %v", name, err)
		}
	}
}

// TestUnitStreamMetrics checks that the open streams rise and fall, and that
// each end is counted with its reason.
func TestUnitStreamMetrics(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	m, err := metrics.New(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	m.Opened(t.Context(), "run")
	m.Opened(t.Context(), "run")
	m.Ended(t.Context(), "run", "shutdown")
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &collected); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, instrument := range collected.ScopeMetrics[0].Metrics {
		for _, point := range instrument.Data.(metricdata.Sum[int64]).DataPoints {
			got[instrument.Name+" "+point.Attributes.Encoded(attribute.DefaultEncoder())] = point.Value
		}
	}
	if want := map[string]int64{"infraweave.events.streams stream=run": 1, "infraweave.events.streams_ended reason=shutdown,stream=run": 1}; !maps.Equal(got, want) {
		t.Errorf("counted %v, want %v", got, want)
	}
}

func TestUnitAuditInstruments(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	m, err := metrics.New(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	m.Shipped(t.Context(), 90*time.Second)
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	lag, ok := data.ScopeMetrics[0].Metrics[0].Data.(metricdata.Histogram[float64])
	if !ok || data.ScopeMetrics[0].Metrics[0].Name != "infraweave.audit.ship_lag" || len(lag.DataPoints) != 1 || lag.DataPoints[0].Sum != 90 {
		t.Errorf("collected %+v", data.ScopeMetrics)
	}
}
