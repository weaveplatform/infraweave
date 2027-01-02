package audit

import (
	"context"
	"fmt"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

var entries atomic.Pointer[metric.Int64Counter]

// SetMeter makes the process count the entries it records on meter, by
// their event type. Entries recorded before are not counted.
func SetMeter(meter metric.Meter) error {
	counter, err := meter.Int64Counter("infraweave.audit.entries", metric.WithDescription("Audit trail entries recorded"))
	if err != nil {
		return fmt.Errorf("create audit entries metric: %w", err)
	}
	entries.Store(&counter)
	return nil
}

func count(ctx context.Context, event string) {
	if counter := entries.Load(); counter != nil {
		(*counter).Add(ctx, 1, metric.WithAttributes(attribute.String("event_type", event)))
	}
}
