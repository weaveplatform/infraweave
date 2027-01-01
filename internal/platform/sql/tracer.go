package sql

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/metric"
)

// tracer is what both pools tell about their work. It records nothing until
// DB.Measure.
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

// TraceQueryStart is part of pgx.QueryTracer, which a connection's tracer
// must be.
func (*tracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

// TraceQueryEnd is TraceQueryStart's other half.
func (*tracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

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
