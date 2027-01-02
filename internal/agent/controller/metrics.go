package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/weaveplatform/infraweave/internal/agent/launcher"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
)

// keepCounts is how long a scrape shows the worker counts of the last pass: a
// controller that makes no more passes shows none, not its last ones.
const keepCounts = 5 * time.Minute

// metrics are the controller's own figures, by worker pool, of which an
// operator has a bounded number.
//
// ref: decision 0017 § "Workers"
type metrics struct {
	total, idle        *observe.Gauge
	failures           metric.Int64Counter
	creating, starting metric.Float64Histogram
}

// newMetrics registers the instruments on meter, which is nil for none.
func newMetrics(meter metric.Meter, now func() time.Time) (*metrics, error) {
	if meter == nil {
		meter = noop.Meter{}
	}
	const prefix = "infraweave.workerpool.controller."
	m := &metrics{}
	errs := make([]error, 5)
	m.total, errs[0] = observe.NewGauge(meter, prefix+"worker.total",
		"Registered workers of a pool", "{worker}", keepCounts, now)
	m.idle, errs[1] = observe.NewGauge(meter, prefix+"worker.idle.total",
		"Registered workers of a pool that wait for a run", "{worker}", keepCounts, now)
	m.failures, errs[2] = meter.Int64Counter(prefix+"worker.creation.errors.total",
		metric.WithDescription("Failed attempts to create or register a pool's new worker"), metric.WithUnit("{error}"))
	m.creating, errs[3] = meter.Float64Histogram(prefix+"worker.creation.duration",
		metric.WithDescription("Time from a Worker resource's creation to its first registration"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.05, .1, .5, 1, 5, 10, 30, 60, 300, 900))
	m.starting, errs[4] = meter.Float64Histogram(prefix+"run.startup.duration",
		metric.WithDescription("Time from a run's assignment to its runner's start"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(launcher.StartupBounds...))
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("worker controller: metrics: %w", err)
	}
	return m, nil
}

func ofPool(pool string) attribute.KeyValue { return attribute.String("worker_pool_id", pool) }

// counts replaces what a scrape shows of every pool with the statuses of the
// last pass.
func (m *metrics) counts(pools []PoolStatus) {
	total, idle := make([]observe.Reading, 0, len(pools)), make([]observe.Reading, 0, len(pools))
	for _, s := range pools {
		if s.PoolID == "" {
			continue
		}
		pool := []attribute.KeyValue{ofPool(s.PoolID)}
		total = append(total, observe.Reading{Value: float64(s.Registered), Attributes: pool})
		idle = append(idle, observe.Reading{Value: float64(s.Ready), Attributes: pool})
	}
	m.total.Set(total)
	m.idle.Set(idle)
}

// created records a worker of pool that registered for the first time, d
// after its resource was created, which another clock may have recorded.
func (m *metrics) created(ctx context.Context, pool string, d time.Duration) {
	m.creating.Record(ctx, max(d, 0).Seconds(), metric.WithAttributes(ofPool(pool)))
}

func (m *metrics) failed(ctx context.Context, pool string) {
	m.failures.Add(ctx, 1, metric.WithAttributes(ofPool(pool)))
}

func (m *metrics) started(ctx context.Context, pool string, d time.Duration) {
	m.starting.Record(ctx, d.Seconds(), metric.WithAttributes(ofPool(pool)))
}
