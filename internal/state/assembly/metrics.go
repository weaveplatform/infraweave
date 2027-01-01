package assembly

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/weaveplatform/infraweave/internal/platform/observe"
)

// Measure registers the gauge of held state locks on meter, and answers the
// function that counts them, whose count a scrape shows for keep.
func (d *Domain) Measure(meter metric.Meter, keep time.Duration) (refresh func(context.Context) error, err error) {
	gauge, err := observe.NewGauge(meter, "infraweave.state.locks", "Held state locks", "{lock}", keep, time.Now)
	if err != nil {
		return nil, fmt.Errorf("state: %w", err)
	}
	return func(ctx context.Context) error {
		n, err := d.store.CountLocks(ctx)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		gauge.Set([]observe.Reading{{Value: float64(n)}})
		return nil
	}, nil
}
