package assembly

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
)

// publicPool is the worker_pool_id of the installation's public workers.
const publicPool = "public"

// Measure registers the gauges of registered workers and of those whose
// launcher is not current on meter, and answers the function that counts
// them, whose counts a scrape shows for keep.
func (d *Domain) Measure(meter metric.Meter, keep time.Duration) (refresh func(context.Context) error, err error) {
	connected, err := observe.NewGauge(meter, "infraweave.workers.connected",
		"Registered workers of each pool, by status", "{worker}", keep, time.Now)
	if err != nil {
		return nil, fmt.Errorf("workers: %w", err)
	}
	outdated, err := observe.NewGauge(meter, "infraweave.workers.outdated",
		"Registered workers of each pool whose version is older than the server's", "{worker}", keep, time.Now)
	if err != nil {
		return nil, fmt.Errorf("workers: %w", err)
	}
	return func(ctx context.Context) error {
		statuses, err := d.store.Statuses(ctx)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		behind, err := d.store.Outdated(ctx)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		readings := make([]observe.Reading, len(statuses))
		for i, c := range statuses {
			readings[i] = observe.Reading{Value: float64(c.Workers), Attributes: []attribute.KeyValue{
				poolID(c.Pool, c.Public),
				attribute.String("status", strings.ToLower(string(c.Status))),
			}}
		}
		connected.Set(readings)
		readings = make([]observe.Reading, len(behind))
		for i, c := range behind {
			readings[i] = observe.Reading{
				Value: float64(c.Workers), Attributes: []attribute.KeyValue{poolID(c.Pool, c.Public)},
			}
		}
		outdated.Set(readings)
		return nil
	}, nil
}

// poolID is the worker_pool_id of pool, or of the installation's public one.
func poolID(pool kernel.ULID, public bool) attribute.KeyValue {
	if public {
		return attribute.String("worker_pool_id", publicPool)
	}
	return attribute.String("worker_pool_id", pool.String())
}

// PoolWorkers is one private pool of Account and its registered workers.
type PoolWorkers struct {
	Account                kernel.AccountID
	Pool                   kernel.ULID
	Name                   string
	Workers, Busy, Drained int
}

// PoolWorkers counts the workers of every account's pools.
func (d *Domain) PoolWorkers(ctx context.Context) ([]PoolWorkers, error) {
	counts, err := d.store.PoolCounts(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make([]PoolWorkers, len(counts))
	for i, c := range counts {
		out[i] = PoolWorkers(c)
	}
	return out, nil
}
