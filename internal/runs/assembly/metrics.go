package assembly

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/adapters/metrics"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// Measure records each committed transition on meter, and answers the
// function that counts the runs waiting for a worker, whose count a scrape
// shows for keep.
func (d *Domain) Measure(meter metric.Meter, keep time.Duration) (refresh func(context.Context) error, err error) {
	m, err := metrics.New(meter, keep)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the instrument
	}
	d.lifecycle.BindMetrics(m)
	return func(ctx context.Context) error {
		counts, err := d.store.Pending(ctx, machine.Claimable())
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		m.Pending(counts)
		return nil
	}, nil
}

// WaitingByPool counts the runs of every account that wait for each private
// pool; a pool none waits for is absent.
func (d *Domain) WaitingByPool(ctx context.Context) (map[kernel.ULID]int, error) {
	return d.store.Waiting(ctx, machine.Claimable()) //nolint:wrapcheck // the store names the read
}

// PublicByAccount counts each account's runs that wait for the public pool
// and that its workers hold; an account with neither is absent.
func (d *Domain) PublicByAccount(ctx context.Context) (map[kernel.AccountID]workersapi.QueueCounts, error) {
	counts, err := d.store.PublicByAccount(ctx, machine.Claimable(), read.OnWorker())
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make(map[kernel.AccountID]workersapi.QueueCounts, len(counts))
	for acct, n := range counts {
		out[acct] = workersapi.QueueCounts{Pending: n.Waiting, Busy: n.Busy}
	}
	return out, nil
}
