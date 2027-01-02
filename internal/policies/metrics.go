package policies

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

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

func (m measured) Evaluated(ctx context.Context, kind policyapi.Type, outcome policyapi.Outcome, started time.Time, took time.Duration) {
	span(ctx, kind, outcome, started, took)
	t := attribute.String("type", string(kind))
	m.evaluations.Add(ctx, 1, metric.WithAttributes(t, attribute.String("outcome", string(outcome))))
	if took > 0 {
		m.duration.Record(ctx, took.Seconds(), metric.WithAttributes(t))
	}
}

// span records the evaluation in the trace of ctx. It is made once the
// evaluation has committed, when its outcome is known, with the times it
// really ran.
//
// ref: decision 0017 § "Traces"
func span(ctx context.Context, kind policyapi.Type, outcome policyapi.Outcome, started time.Time, took time.Duration) {
	if started.IsZero() {
		started = time.Now()
	}
	_, s := trace.SpanFromContext(ctx).TracerProvider().Tracer("infraweave/policies").Start(ctx, "POLICY "+string(kind),
		trace.WithTimestamp(started), trace.WithAttributes(
			attribute.String("infraweave.policy.type", string(kind)),
			attribute.String("infraweave.policy.outcome", string(outcome)),
		))
	s.End(trace.WithTimestamp(started.Add(took)))
}
