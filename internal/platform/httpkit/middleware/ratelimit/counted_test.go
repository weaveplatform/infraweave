package ratelimit_test

import (
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware/ratelimit"
)

// TestUnitCounted checks that only a refused request is counted, by its
// class and never by its caller.
func TestUnitCounted(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	store, err := ratelimit.Counted(ratelimit.NewMemory(time.Now), meter)
	if err != nil {
		t.Fatal(err)
	}
	key := ratelimit.Key{Caller: "alice", Class: ratelimit.Expensive}
	for range 3 {
		if _, err := store.Take(t.Context(), key, ratelimit.Limit{Rate: 1e-6, Burst: 1}); err != nil {
			t.Fatal(err)
		}
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	m := data.ScopeMetrics[0].Metrics[0]
	points := m.Data.(metricdata.Sum[int64]).DataPoints
	class, _ := points[0].Attributes.Value("cost_class")
	if m.Name != "infraweave.ratelimit.rejections" || len(points) != 1 || points[0].Value != 2 ||
		points[0].Attributes.Len() != 1 || class.AsString() != string(ratelimit.Expensive) {
		t.Errorf("%s: %+v", m.Name, points)
	}
	cause := errors.New("instrument refused")
	if _, err := ratelimit.Counted(store, refusing{err: cause}); !errors.Is(err, cause) {
		t.Errorf("got %v", err)
	}
}

type refusing struct {
	noop.Meter

	err error
}

func (r refusing) Int64Counter(string, ...metric.Int64CounterOption) (metric.Int64Counter, error) {
	return nil, r.err
}
