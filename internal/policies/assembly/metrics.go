package assembly

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

// Measure records each committed policy evaluation on meter.
func (d *Domain) Measure(meter metric.Meter) error {
	evaluations, evaluationsErr := meter.Int64Counter("infraweave.policy.evaluations",
		metric.WithDescription("Policies evaluated, by type and outcome"), metric.WithUnit("{evaluation}"))
	duration, durationErr := meter.Float64Histogram("infraweave.policy.duration",
		metric.WithDescription("Time one policy's evaluation took"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.001, .005, .01, .05, .1, .25, .5, 1, 5, 10))
	if err := errors.Join(evaluationsErr, durationErr); err != nil {
		return fmt.Errorf("policies: metrics: %w", err)
	}
	d.svc.BindMetrics(measured{evaluations, duration})
	return nil
}

type measured struct {
	evaluations metric.Int64Counter
	duration    metric.Float64Histogram
}

func (m measured) Evaluated(ctx context.Context, kind policyapi.Type, outcome policyapi.Outcome, took time.Duration) {
	t := attribute.String("type", string(kind))
	m.evaluations.Add(ctx, 1, metric.WithAttributes(t, attribute.String("outcome", string(outcome))))
	if took > 0 {
		m.duration.Record(ctx, took.Seconds(), metric.WithAttributes(t))
	}
}
