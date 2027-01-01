package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
)

// figuresEvery is how often the gauges that read the database are refreshed,
// and figuresKept how long a scrape shows a figure that was not.
const (
	figuresEvery = 15 * time.Second
	figuresKept  = 4 * figuresEvery
)

// orphansKept lets a scrape show one night's orphan count until the next,
// on the replica that counted it.
const orphansKept = orphansEvery + time.Hour

// refresher reads one or more gauges' figures from the database.
type refresher func(context.Context) error

// gauges are the installation's figures a scrape serves from memory.
type gauges struct {
	refreshers []refresher
	orphans    *observe.Gauge
}

// measure registers the instruments that no single domain's constructor
// does: those of domains d, the queue q, the database and its objects.
func measure(meters metric.MeterProvider, d Domains, q *queue.Queue, db *sql.DB) (*gauges, error) {
	runs, runsErr := d.Runs.Measure(meters.Meter("infraweave/runs"), figuresKept)
	workers, workersErr := d.Workers.Measure(meters.Meter("infraweave/workers"), figuresKept)
	state, stateErr := d.State.Measure(meters.Meter("infraweave/state"), figuresKept)
	meter := meters.Meter("infraweave/app")
	depths, depthsErr := queueGauges(meter, q)
	stored, storedErr := storageGauges(meter, db)
	orphans, orphansErr := observe.NewGauge(meter, "infraweave.integrity.orphans",
		"IDs a column holds whose row is gone, at the last nightly count", "{id}", orphansKept, time.Now)
	if err := errors.Join(
		runsErr, workersErr, stateErr, depthsErr, storedErr, orphansErr,
		d.Policies.Measure(meters.Meter("infraweave/policies")),
		db.Measure(meter),
		outbound.Measure(meters.Meter("infraweave/outbound")),
		poolGauge(meter, db.Primary(), db.Read()),
	); err != nil {
		return nil, fmt.Errorf("metrics: %w", err)
	}
	return &gauges{refreshers: []refresher{runs, workers, state, depths, stored}, orphans: orphans}, nil
}

// queueGauges register how many jobs each queue holds, how many of them are
// dead and how long its oldest due job has waited, and answer what reads
// them.
func queueGauges(meter metric.Meter, q *queue.Queue) (refresher, error) {
	jobs, jobsErr := observe.NewGauge(meter, "infraweave.queue.jobs",
		"Pending and running jobs", "{job}", figuresKept, time.Now)
	oldest, oldestErr := observe.NewGauge(meter, "infraweave.queue.oldest_pending",
		"Time the queue's oldest due job has waited", "s", figuresKept, time.Now)
	dead, deadErr := observe.NewGauge(meter, "infraweave.queue.dead",
		"Jobs that used up their attempts and wait for an operator", "{job}", figuresKept, time.Now)
	if err := errors.Join(jobsErr, oldestErr, deadErr); err != nil {
		return nil, err //nolint:wrapcheck // names the instrument
	}
	return func(ctx context.Context) error {
		depths, err := q.Depths(ctx)
		if err != nil {
			return err //nolint:wrapcheck // names the read
		}
		ages, err := q.OldestPending(ctx)
		if err != nil {
			return err //nolint:wrapcheck // names the read
		}
		died, err := q.Dead(ctx)
		if err != nil {
			return err //nolint:wrapcheck // names the read
		}
		held := make([]observe.Reading, len(depths))
		for i, d := range depths {
			held[i] = observe.Reading{Value: float64(d.Jobs), Attributes: []attribute.KeyValue{
				attribute.String("queue", string(d.Queue)), attribute.String("kind", d.Kind),
				attribute.String("state", d.State),
			}}
		}
		waits := make([]observe.Reading, 0, len(ages))
		for name, age := range ages {
			waits = append(waits, observe.Reading{
				Value: age.Seconds(), Attributes: []attribute.KeyValue{attribute.String("queue", string(name))},
			})
		}
		lost := make([]observe.Reading, 0, len(died))
		for name, n := range died {
			lost = append(lost, observe.Reading{
				Value: float64(n), Attributes: []attribute.KeyValue{attribute.String("queue", string(name))},
			})
		}
		jobs.Set(held)
		dead.Set(lost)
		oldest.Set(waits)
		return nil
	}, nil
}

// storageGauges register the sizes of the database and of each object store,
// and answer what reads them.
func storageGauges(meter metric.Meter, db *sql.DB) (refresher, error) {
	size, sizeErr := observe.NewGauge(meter, "infraweave.db.size",
		"The database's size on disk", "By", figuresKept, time.Now)
	stored, storedErr := observe.NewGauge(meter, "infraweave.objectstore.bytes",
		"Size of the live objects, by their records in the database", "By", figuresKept, time.Now)
	objects, objectsErr := observe.NewGauge(meter, "infraweave.objectstore.objects",
		"Live objects, by their records in the database", "{object}", figuresKept, time.Now)
	if err := errors.Join(sizeErr, storedErr, objectsErr); err != nil {
		return nil, err //nolint:wrapcheck // names the instrument
	}
	return func(ctx context.Context) error {
		n, err := db.Size(ctx)
		if err != nil {
			return err //nolint:wrapcheck // names the read
		}
		usage, err := blobs.Stored(ctx, db.Primary())
		if err != nil {
			return err //nolint:wrapcheck // names the read
		}
		size.Set([]observe.Reading{{Value: float64(n)}})
		held, counted := make([]observe.Reading, 0, len(usage)), make([]observe.Reading, 0, len(usage))
		for name, u := range usage {
			store := []attribute.KeyValue{attribute.String("store", string(name))}
			held = append(held, observe.Reading{Value: float64(u.Bytes), Attributes: store})
			counted = append(counted, observe.Reading{Value: float64(u.Objects), Attributes: store})
		}
		stored.Set(held)
		objects.Set(counted)
		return nil
	}, nil
}

// poolGauge registers the process's database connections, which the pools
// count in memory.
func poolGauge(meter metric.Meter, pools ...*pgxpool.Pool) error {
	_, err := meter.Int64ObservableGauge("infraweave.db.pool.connections",
		metric.WithDescription("The process's PostgreSQL connections"), metric.WithUnit("{connection}"),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			var acquired, idle, total int64
			counted := map[*pgxpool.Pool]bool{}
			for _, p := range pools {
				if counted[p] {
					continue
				}
				counted[p] = true
				st := p.Stat()
				acquired += int64(st.AcquiredConns())
				idle += int64(st.IdleConns())
				total += int64(st.TotalConns())
			}
			for state, n := range map[string]int64{"acquired": acquired, "idle": idle, "total": total} {
				o.Observe(n, metric.WithAttributes(attribute.String("state", state)))
			}
			return nil
		}))
	if err != nil {
		return fmt.Errorf("database connections metric: %w", err)
	}
	return nil
}

// run refreshes the gauges now and every figuresEvery until ctx ends. Every
// replica with the scheduler role runs it, rather than one of them through
// the queue, so each replica's scrape shows the same figures.
func (g *gauges) run(ctx context.Context, log *slog.Logger) {
	warnings := observe.NewWarnings(log, time.Now)
	t := time.NewTicker(figuresEvery)
	defer t.Stop()
	for {
		for _, refresh := range g.refreshers {
			if err := refresh(ctx); err != nil && ctx.Err() == nil {
				warnings.Warn(ctx, "gauges", "metrics not refreshed", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
