package metrics

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/shipping"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/streaming"
)

// Metrics records committed fan-out through OpenTelemetry.
type Metrics struct {
	deliveries metric.Int64Counter
	duration   metric.Float64Histogram
	open       metric.Int64UpDownCounter
	ended      metric.Int64Counter
	lag        metric.Float64Histogram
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
	open, err := meter.Int64UpDownCounter("infraweave.events.streams", metric.WithDescription("Open event streams"))
	if err != nil {
		return nil, fmt.Errorf("create open streams metric: %w", err)
	}
	ended, err := meter.Int64Counter("infraweave.events.streams_ended", metric.WithDescription("Event streams that ended, and why"))
	if err != nil {
		return nil, fmt.Errorf("create ended streams metric: %w", err)
	}
	lag, err := meter.Float64Histogram("infraweave.audit.ship_lag", metric.WithUnit("s"),
		metric.WithDescription("Time from an audit trail entry's recording to its arrival at a receiver"),
		metric.WithExplicitBucketBoundaries(1, 5, 10, 30, 60, 300, 900, 3600, 14400, 86400))
	if err != nil {
		return nil, fmt.Errorf("create audit ship lag metric: %w", err)
	}
	return &Metrics{deliveries: counter, duration: histogram, open: open, ended: ended, lag: lag}, nil
}

// Add records only a committed outcome, with a bounded sink and outcome.
func (m *Metrics) Add(ctx context.Context, sink, outcome string, count int64) {
	m.deliveries.Add(ctx, count, metric.WithAttributes(attribute.String("sink", sink), attribute.String("outcome", outcome)))
}

// Took records one attempt, whether or not it succeeded.
func (m *Metrics) Took(ctx context.Context, sink string, took time.Duration) {
	m.duration.Record(ctx, took.Seconds(), metric.WithAttributes(attribute.String("sink", sink)))
}

// Opened counts an open stream.
func (m *Metrics) Opened(ctx context.Context, stream string) {
	m.open.Add(ctx, 1, metric.WithAttributes(attribute.String("stream", stream)))
}

// Ended counts a stream that is open no more, for one of the streaming core's
// reasons.
func (m *Metrics) Ended(ctx context.Context, stream, reason string) {
	m.open.Add(ctx, -1, metric.WithAttributes(attribute.String("stream", stream)))
	m.ended.Add(ctx, 1, metric.WithAttributes(attribute.String("stream", stream), attribute.String("reason", reason)))
}

// Shipped records how long after it was recorded an entry arrived.
func (m *Metrics) Shipped(ctx context.Context, lag time.Duration) { m.lag.Record(ctx, lag.Seconds()) }

var (
	_ shipping.Metrics  = (*Metrics)(nil)
	_ port.Metrics      = (*Metrics)(nil)
	_ streaming.Metrics = (*Metrics)(nil)
)
