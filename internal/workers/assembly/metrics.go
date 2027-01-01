package assembly

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/weaveplatform/infraweave/internal/platform/observe"
)

// publicPool is the worker_pool_id of the installation's public workers.
const publicPool = "public"

// Measure registers the gauge of registered workers on meter, and answers
// the function that counts them, whose count a scrape shows for keep.
func (d *Domain) Measure(meter metric.Meter, keep time.Duration) (refresh func(context.Context) error, err error) {
	gauge, err := observe.NewGauge(meter, "infraweave.workers.connected",
		"Registered workers of each pool, by status", "{worker}", keep, time.Now)
	if err != nil {
		return nil, fmt.Errorf("workers: %w", err)
	}
	return func(ctx context.Context) error {
		counts, err := d.store.Statuses(ctx)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		readings := make([]observe.Reading, len(counts))
		for i, c := range counts {
			pool := publicPool
			if !c.Public {
				pool = c.Pool.String()
			}
			readings[i] = observe.Reading{Value: float64(c.Workers), Attributes: []attribute.KeyValue{
				attribute.String("worker_pool_id", pool),
				attribute.String("status", strings.ToLower(string(c.Status))),
			}}
		}
		gauge.Set(readings)
		return nil
	}, nil
}
