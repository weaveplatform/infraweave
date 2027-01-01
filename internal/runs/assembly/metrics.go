package assembly

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/weaveplatform/infraweave/internal/runs/internal/adapters/metrics"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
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
