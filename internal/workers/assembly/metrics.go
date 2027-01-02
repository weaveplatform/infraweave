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
	"github.com/weaveplatform/infraweave/internal/workers/internal/core/worker"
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

// PoolStatus is one pool and its registered workers by status. Public is set
// for the installation's own workers, whose pool has no Account.
type PoolStatus struct {
	Account                      kernel.AccountID
	ID, Name                     string
	Public                       bool
	Idle, Busy, Drained, Offline int
}

// PoolStatuses counts the workers of every pool by status, 0 for a pool
// without workers, and then those of the public pool if it has any.
func (d *Domain) PoolStatuses(ctx context.Context) ([]PoolStatus, error) {
	pools, err := d.store.PoolCounts(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	counts, err := d.store.Statuses(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make([]PoolStatus, len(pools), len(pools)+1)
	at := make(map[string]int, len(pools)+1)
	for i, p := range pools {
		out[i] = PoolStatus{Account: p.Account, ID: p.Pool.String(), Name: p.Name}
		at[out[i].ID] = i
	}
	for _, c := range counts {
		id := c.Pool.String()
		if c.Public {
			id = publicPool
		}
		i, ok := at[id]
		if !ok {
			if !c.Public {
				continue // created after the pools were read
			}
			i = len(out)
			at[id], out = i, append(out, PoolStatus{ID: id, Name: publicPool, Public: true})
		}
		out[i].add(c.Status, c.Workers)
	}
	return out, nil
}

func (p *PoolStatus) add(s worker.Status, n int) {
	switch s {
	case worker.StatusIdle:
		p.Idle += n
	case worker.StatusBusy:
		p.Busy += n
	case worker.StatusDrained:
		p.Drained += n
	case worker.StatusOffline:
		p.Offline += n
	}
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
