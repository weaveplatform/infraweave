package sql

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// TestUnitSpanAttributes holds a query's span to its statement: neither its
// arguments nor PostgreSQL's message, which can quote one, reach it.
func TestUnitSpanAttributes(t *testing.T) {
	t.Parallel()
	recorded := tracetest.NewSpanRecorder()
	ctx, parent := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorded)).Tracer("test").Start(t.Context(), "parent")
	tr := &tracer{}
	for _, err := range []error{nil, &pgconn.PgError{Code: "22P02", Message: `invalid input syntax for type uuid: "s3cret"`}, context.DeadlineExceeded} {
		query := tr.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "\n  select id\nFROM t WHERE a = $1", Args: []any{"s3cret"}})
		tr.TraceQueryEnd(query, nil, pgx.TraceQueryEndData{Err: err})
	}
	spans := tracetest.SpanStubsFromReadOnlySpans(recorded.Ended())
	if len(spans) != 3 {
		t.Fatalf("%d spans, want 3", len(spans))
	}
	for i, want := range []sdktrace.Status{
		{}, {Code: codes.Error, Description: "SQLSTATE 22P02"}, {Code: codes.Error, Description: "context.deadlineExceededError"},
	} {
		s := spans[i]
		if s.Name != "SELECT" || s.Parent.SpanID() != parent.SpanContext().SpanID() || s.Status != want {
			t.Errorf("span %d is %q below %v with %+v, want %+v", i, s.Name, s.Parent.SpanID(), s.Status, want)
		}
		text := ""
		for _, a := range s.Attributes {
			if strings.Contains(a.Value.String(), "s3cret") {
				t.Errorf("%s holds an argument", a.Key)
			}
			if a.Key == "db.query.text" {
				text = a.Value.String()
			}
		}
		if text != "select id\nFROM t WHERE a = $1" {
			t.Errorf("the statement is %q", text)
		}
	}

	// A query outside a sampled trace must not end a span it did not begin.
	plain := tr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
	tr.TraceQueryEnd(plain, nil, pgx.TraceQueryEndData{})
	if len(recorded.Ended()) != 3 {
		t.Error("a query outside a trace left a span")
	}
}
