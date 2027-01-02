package launcher

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/weaveplatform/infraweave/internal/agent/client"
	"github.com/weaveplatform/infraweave/internal/agent/wire"
)

// StartupBounds are the histogram bounds, in seconds, of the time a run takes
// to start, which downloads and image pulls take most of.
var StartupBounds = []float64{1, 2.5, 5, 10, 30, 60, 120, 300, 600, 900}

// metrics are a launcher's own figures. No attribute names a run, a stack or
// a worker.
//
// ref: decision 0017 § "Workers"
type metrics struct {
	polls    metric.Int64Counter
	polling  metric.Float64Histogram
	runs     metric.Int64Counter
	starting metric.Float64Histogram
	// used is what the host used at the last poll, nil without figures.
	used atomic.Pointer[wire.Resources]
}

// newMetrics registers the instruments on meter, which is nil for none. busy
// reports whether the launcher executes a run.
func newMetrics(meter metric.Meter, busy func() bool) (*metrics, error) {
	if meter == nil {
		meter = noop.Meter{}
	}
	m := &metrics{}
	errs := make([]error, 6, 10)
	m.polls, errs[0] = meter.Int64Counter("infraweave.launcher.polls",
		metric.WithDescription("Polls for a run, by how the server answered"), metric.WithUnit("{poll}"))
	m.polling, errs[1] = meter.Float64Histogram("infraweave.launcher.poll.duration",
		metric.WithDescription("Time a poll took, which the server holds while it has no run"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.05, .1, .5, 1, 5, 10, 30, 60, 90, 120))
	m.runs, errs[2] = meter.Int64Counter("infraweave.launcher.runs",
		metric.WithDescription("Run containers that ended, by why"), metric.WithUnit("{run}"))
	m.starting, errs[3] = meter.Float64Histogram("infraweave.launcher.run.startup.duration",
		metric.WithDescription("Time from a run's assignment to its container's start"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(StartupBounds...))
	_, errs[4] = meter.Int64ObservableGauge("infraweave.launcher.busy",
		metric.WithDescription("1 while the launcher executes a run, else 0"),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			var n int64
			if busy() {
				n = 1
			}
			o.Observe(n)
			return nil
		}))
	_, errs[5] = meter.Float64ObservableGauge("infraweave.launcher.cpu.utilization",
		metric.WithDescription("Share of its host's or container's CPU in use, from 0 to 1"), metric.WithUnit("1"),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			if r := m.used.Load(); r != nil {
				o.Observe(r.CpuUtilization)
			}
			return nil
		}))
	for _, g := range []struct {
		name, description string
		of                func(*wire.Resources) int64
	}{
		{"memory.used", "Memory in use", func(r *wire.Resources) int64 { return r.MemoryUsedBytes }},
		{"memory.total", "Memory there is", func(r *wire.Resources) int64 { return r.MemoryTotalBytes }},
		{"disk.used", "Space in use on the cache directory's disk", func(r *wire.Resources) int64 { return r.DiskUsedBytes }},
		{"disk.total", "Size of the cache directory's disk", func(r *wire.Resources) int64 { return r.DiskTotalBytes }},
	} {
		_, err := meter.Int64ObservableGauge("infraweave.launcher."+g.name,
			metric.WithDescription(g.description), metric.WithUnit("By"),
			metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
				if r := m.used.Load(); r != nil {
					o.Observe(g.of(r))
				}
				return nil
			}))
		errs = append(errs, err)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("launcher: metrics: %w", err)
	}
	return m, nil
}

// polled records a poll that took d and ended with err.
func (m *metrics) polled(ctx context.Context, d time.Duration, err error) {
	m.polls.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", pollOutcome(err))))
	m.polling.Record(ctx, d.Seconds())
}

// pollOutcome names how a poll ended as a server names how its own calls do.
//
// ref: decision 0017 § "Outgoing dependencies"
func pollOutcome(err error) string {
	if err == nil {
		return "ok"
	}
	switch status := client.Status(err); {
	case status == 0:
		return "unreachable"
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return "unauthorized"
	case status == http.StatusTooManyRequests:
		return "throttled"
	case status >= http.StatusInternalServerError:
		return "server_error"
	}
	return "client_error"
}

// ended records a run container that ended for reason.
func (m *metrics) ended(ctx context.Context, reason wire.ContainerExitReason) {
	m.runs.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", string(reason))))
}
