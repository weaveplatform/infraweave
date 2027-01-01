package metrics

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// created is the from of a run's first transition, which leaves no state.
const created = "NONE"

// Public is the worker_pool_id of the runs that wait for a public worker.
const Public = "public"

// Metrics records runs' transitions and durations, and holds the count of
// those that wait for a worker.
type Metrics struct {
	transitions metric.Int64Counter
	duration    metric.Float64Histogram
	pending     *observe.Gauge
}

// New creates the instruments on meter. pending serves its readings for
// keep.
func New(meter metric.Meter, keep time.Duration) (*Metrics, error) {
	transitions, err := meter.Int64Counter("infraweave.runs.transitions",
		metric.WithDescription("State changes of runs, their creation included"), metric.WithUnit("{transition}"))
	if err != nil {
		return nil, fmt.Errorf("runs: transitions metric: %w", err)
	}
	duration, err := meter.Float64Histogram("infraweave.runs.duration",
		metric.WithDescription("Time from a run's creation to its end"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(10, 30, 60, 120, 300, 600, 1800, 3600, 7200, 21600, 86400))
	if err != nil {
		return nil, fmt.Errorf("runs: duration metric: %w", err)
	}
	pending, err := observe.NewGauge(meter, "infraweave.runs.pending", "Runs waiting for a worker of each pool",
		"{run}", keep, time.Now)
	if err != nil {
		return nil, fmt.Errorf("runs: %w", err)
	}
	return &Metrics{transitions: transitions, duration: duration, pending: pending}, nil
}

// Moved records that run has entered its state from from, empty for its
// creation, and its duration when the state ends it.
func (m *Metrics) Moved(ctx context.Context, run lifecycle.Run, from kernel.RunState) {
	left := string(from)
	if left == "" {
		left = created
	}
	kind := attribute.String("run_type", string(run.Type))
	m.transitions.Add(ctx, 1, metric.WithAttributes(kind,
		attribute.String("from", left), attribute.String("to", string(run.State))))
	if run.State.Terminal() {
		m.duration.Record(ctx, run.StateChangedAt.Sub(run.CreatedAt).Seconds(),
			metric.WithAttributes(kind, attribute.String("final_state", string(run.State))))
	}
}

// Pending replaces the counts of waiting runs, by private pool, with the
// zero ID for those that wait for a public worker.
func (m *Metrics) Pending(counts map[kernel.ULID]int) {
	readings := make([]observe.Reading, 0, len(counts))
	for pool, n := range counts {
		id := Public
		if !pool.IsZero() {
			id = pool.String()
		}
		readings = append(readings, observe.Reading{
			Value: float64(n), Attributes: []attribute.KeyValue{attribute.String("worker_pool_id", id)},
		})
	}
	m.pending.Set(readings)
}

var _ lifecycle.Metrics = (*Metrics)(nil)
