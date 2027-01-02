package policies

import (
	"fmt"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

// TestUnitSpanAttributes checks that an evaluation's span has the times it
// ran and nothing of the policy or its input.
func TestUnitSpanAttributes(t *testing.T) {
	t.Parallel()
	recorded := tracetest.NewSpanRecorder()
	ctx, parent := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorded)).Tracer("test").Start(t.Context(), "parent")
	m := measured{noop.Int64Counter{}, noop.Float64Histogram{}}
	started := time.Unix(1_000_000, 0)
	m.Evaluated(ctx, policyapi.Plan, "DENY", started, 3*time.Second)
	m.Evaluated(ctx, policyapi.Plan, "ERROR", time.Time{}, 0)

	spans := tracetest.SpanStubsFromReadOnlySpans(recorded.Ended())
	if len(spans) != 2 || spans[0].Parent.SpanID() != parent.SpanContext().SpanID() {
		t.Fatalf("recorded %+v, want two spans below the caller's", spans)
	}
	ran, stopped := spans[0], spans[1]
	if ran.Name != "POLICY PLAN" || !ran.StartTime.Equal(started) || !ran.EndTime.Equal(started.Add(3*time.Second)) {
		t.Errorf("%q ran from %v to %v", ran.Name, ran.StartTime, ran.EndTime)
	}
	got := map[string]string{}
	for _, a := range ran.Attributes {
		got[string(a.Key)] = a.Value.String()
	}
	if want := "map[infraweave.policy.outcome:DENY infraweave.policy.type:PLAN]"; fmt.Sprint(got) != want {
		t.Errorf("the span has %v, want %s", got, want)
	}
	if stopped.StartTime.Before(parent.(sdktrace.ReadOnlySpan).StartTime()) { //nolint:forcetypeassert // the SDK's own span
		t.Errorf("an evaluation its input stopped began at %v", stopped.StartTime)
	}
}
