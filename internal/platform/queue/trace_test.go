package queue

import (
	"fmt"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/weaveplatform/infraweave/internal/platform/observe"
)

// TestUnitSpanAttributes checks that a job's span begins a trace of its own,
// links to the trace that enqueued the job, and holds no payload.
func TestUnitSpanAttributes(t *testing.T) {
	t.Parallel()
	recorded := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorded)).Tracer("test")
	ctx, request := tracer.Start(t.Context(), "request")
	j := Job{ID: 7, Kind: "events.route", Queue: "events", Attempt: 2, Payload: []byte(`"s3cret"`)}
	j.traceParent, j.traceState = observe.TraceContext(ctx)

	w := &Workers{tracer: tracer}
	run, span := w.span(ctx, j)
	ended(run, "succeeded")
	span.End()
	j.traceParent = "not a trace"
	_, span = w.span(ctx, j)
	span.End()

	spans := tracetest.SpanStubsFromReadOnlySpans(recorded.Ended())
	linked, alone := spans[0], spans[1]
	if linked.Name != "JOB events.route" || linked.Parent.IsValid() || linked.SpanContext.TraceID() == request.SpanContext().TraceID() {
		t.Errorf("the job's span is %q below %v", linked.Name, linked.Parent)
	}
	if len(linked.Links) != 1 || linked.Links[0].SpanContext.SpanID() != request.SpanContext().SpanID() {
		t.Errorf("linked to %+v, want the request", linked.Links)
	}
	if len(alone.Links) != 0 {
		t.Errorf("a trace context that does not parse is linked: %+v", alone.Links)
	}
	text := fmt.Sprint(linked.Attributes)
	if strings.Contains(text, "s3cret") || !strings.Contains(text, "succeeded") {
		t.Errorf("the span has %s", text)
	}
}

func TestUnitWorkersWithoutATracerRunJobsUntraced(t *testing.T) {
	t.Parallel()
	ctx, span := (&Workers{}).span(t.Context(), Job{Kind: "k"})
	ended(ctx, "succeeded")
	if span.SpanContext().IsValid() || trace.SpanContextFromContext(ctx).IsValid() {
		t.Error("a job has a trace nothing asked for")
	}
	if parent, state := observe.TraceContext(ctx); parent != "" || state != "" {
		t.Errorf("a job outside a trace stores %q and %q", parent, state)
	}
}
