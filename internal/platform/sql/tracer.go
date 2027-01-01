package sql

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// tracer is what both pools tell about their work: a span for each query
// below a sampled one and, from DB.Measure on, each wait for a connection.
type tracer struct {
	acquired atomic.Pointer[metric.Float64Histogram]
}

var (
	_ pgx.QueryTracer       = (*tracer)(nil)
	_ pgxpool.AcquireTracer = (*tracer)(nil)
)

type acquireStart struct{}

// TraceAcquireStart notes when the caller began to wait for a connection.
func (t *tracer) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	if t.acquired.Load() == nil {
		return ctx
	}
	return context.WithValue(ctx, acquireStart{}, time.Now())
}

// TraceAcquireEnd records the wait, a failed one's too: a wait that ends at
// its caller's deadline is the longest there is.
func (t *tracer) TraceAcquireEnd(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireEndData) {
	h := t.acquired.Load()
	start, ok := ctx.Value(acquireStart{}).(time.Time)
	if h == nil || !ok {
		return
	}
	(*h).Record(ctx, time.Since(start).Seconds())
}

// TraceQueryStart starts a query's span below its context's. It holds the
// statement and never the arguments.
//
// ref: decision 0017 § "Traces"
func (*tracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	parent := trace.SpanFromContext(ctx)
	if !parent.IsRecording() {
		return ctx
	}
	text := strings.TrimSpace(q.SQL)
	operation, _, _ := strings.Cut(text, " ")
	operation = strings.ToUpper(strings.TrimSpace(operation))
	ctx, _ = parent.TracerProvider().Tracer("infraweave/sql").Start(ctx, operation, //nolint:spancheck // TraceQueryEnd ends it
		trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(
			attribute.String("db.system.name", "postgresql"),
			attribute.String("db.operation.name", operation),
			attribute.String("db.query.text", text),
		))
	return context.WithValue(ctx, querySpan{}, true)
}

// querySpan marks a context whose span TraceQueryStart began.
type querySpan struct{}

// TraceQueryEnd ends the query's span. A failed one carries PostgreSQL's
// error code alone, because its message can quote an argument.
func (*tracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryEndData) {
	if ctx.Value(querySpan{}) == nil {
		return
	}
	span := trace.SpanFromContext(ctx)
	defer span.End()
	var refused *pgconn.PgError
	switch {
	case errors.As(q.Err, &refused):
		span.SetAttributes(attribute.String("db.response.status_code", refused.Code))
		span.SetStatus(codes.Error, "SQLSTATE "+refused.Code)
	case q.Err != nil:
		span.SetStatus(codes.Error, fmt.Sprintf("%T", q.Err))
	}
}

// Measure records on meter how long callers wait for a connection of
// either pool.
func (db *DB) Measure(meter metric.Meter) error {
	h, err := meter.Float64Histogram("infraweave.db.pool.acquire_duration",
		metric.WithDescription("Time a caller waited for a PostgreSQL connection"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.0001, .001, .005, .01, .05, .1, .5, 1, 5, 15, 30))
	if err != nil {
		return fmt.Errorf("database metrics: %w", err)
	}
	db.tracer.acquired.Store(&h)
	return nil
}

// Size is the database's size on the primary's disk, in bytes.
func (db *DB) Size(ctx context.Context) (int64, error) {
	var n int64
	if err := db.primary.QueryRow(ctx, "SELECT pg_database_size(current_database())").Scan(&n); err != nil {
		return 0, fmt.Errorf("database size: %w", Unavailable(err))
	}
	return n, nil
}
