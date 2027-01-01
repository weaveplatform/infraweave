package queue

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// traceOf is the W3C trace context of ctx's span, empty without one.
func traceOf(ctx context.Context) (parent, state string) {
	c := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, c)
	return c["traceparent"], c["tracestate"]
}

// span starts the span of one run of j: a trace of its own, since a job can
// run long after the request that asked for it was answered, linked to that
// request's.
//
// ref: decision 0017 § "Traces"
func (w *Workers) span(ctx context.Context, j Job) (context.Context, trace.Span) {
	if w.tracer == nil {
		return ctx, trace.SpanFromContext(ctx)
	}
	options := []trace.SpanStartOption{
		trace.WithNewRoot(), trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("infraweave.queue.name", string(j.Queue)),
			attribute.String("infraweave.queue.kind", j.Kind),
			attribute.Int64("infraweave.queue.job_id", j.ID),
			attribute.Int("infraweave.queue.attempt", j.Attempt),
		),
	}
	asked := trace.SpanContextFromContext(propagation.TraceContext{}.Extract(context.Background(),
		propagation.MapCarrier{"traceparent": j.traceParent, "tracestate": j.traceState}))
	if asked.IsValid() {
		options = append(options, trace.WithLinks(trace.Link{SpanContext: asked}))
	}
	return w.tracer.Start(ctx, "JOB "+j.Kind, options...) //nolint:spancheck // the caller ends it
}

// ended marks ctx's job span with its attempt's outcome.
func ended(ctx context.Context, outcome string) {
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("infraweave.queue.outcome", outcome))
}
