package audit_test

import (
	"context"
	"errors"
	"testing"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
)

var errInstrument = errors.New("no instrument")

type brokenMeter struct{ noop.Meter }

func (brokenMeter) Int64Counter(string, ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	return nil, errInstrument
}

func TestAccAuditEntriesAreCounted(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	if err := audit.SetMeter(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")); err != nil {
		t.Fatal(err)
	}
	pool := sqltest.Open(t).Primary()
	if _, err := record(t, pool, minimal(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := record(t, pool, full(), errInstrument); !errors.Is(err, errInstrument) {
		t.Fatal(err)
	}
	var got metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	sum, ok := got.ScopeMetrics[0].Metrics[0].Data.(metricdata.Sum[int64])
	if !ok || got.ScopeMetrics[0].Metrics[0].Name != "infraweave.audit.entries" || len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 1 {
		t.Fatalf("collected %+v", got)
	}
	if event, _ := sum.DataPoints[0].Attributes.Value("event_type"); event.AsString() != "DELETE" {
		t.Errorf("counted %q", event.AsString())
	}
	if err := audit.SetMeter(brokenMeter{}); !errors.Is(err, errInstrument) {
		t.Errorf("SetMeter on a broken meter = %v", err)
	}
}
