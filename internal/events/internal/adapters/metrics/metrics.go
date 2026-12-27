package metrics

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
)

// Metrics records committed fan-out through OpenTelemetry.
type Metrics struct {
	deliveries metric.Int64Counter
	duration   metric.Float64Histogram
}

// New creates the instruments. Export remains the process's
// responsibility; no provider is installed or replaced here.
func New(meter metric.Meter) (*Metrics, error) {
	counter, err := meter.Int64Counter("infraweave.events.deliveries",
		metric.WithDescription("Committed sink deliveries and events without a target"))
	if err != nil {
		return nil, fmt.Errorf("create event deliveries metric: %w", err)
	}
	histogram, err := meter.Float64Histogram("infraweave.events.delivery_duration", metric.WithUnit("s"),
		metric.WithDescription("Time a sink took for one attempt at a delivery"))
	if err != nil {
		return nil, fmt.Errorf("create event delivery duration metric: %w", err)
	}
	return &Metrics{deliveries: counter, duration: histogram}, nil
}

// Add records only a committed outcome, with a bounded sink and outcome.
func (m *Metrics) Add(ctx context.Context, sink, outcome string, count int64) {
	m.deliveries.Add(ctx, count, metric.WithAttributes(attribute.String("sink", sink), attribute.String("outcome", outcome)))
}

// Took records one attempt, whether or not it succeeded.
func (m *Metrics) Took(ctx context.Context, sink string, took time.Duration) {
	m.duration.Record(ctx, took.Seconds(), metric.WithAttributes(attribute.String("sink", sink)))
}

var _ port.Metrics = (*Metrics)(nil)
