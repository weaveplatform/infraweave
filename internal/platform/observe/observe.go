package observe

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/pprof" //nolint:gosec // it also registers on http.DefaultServeMux, which nothing serves
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware"
)

// Check reports whether one dependency of the process is as it should be.
type Check func(ctx context.Context) error

// Each check runs for at most checkTimeout, a timeout counting as a
// failure, and its result is kept for cacheFor, so probes from several
// load balancers do not load the database.
//
// ref: decision 0017
const (
	checkTimeout = 2 * time.Second
	cacheFor     = time.Second
)

// Health holds a process's startup and readiness checks, which each
// process mode adds to.
type Health struct {
	now func() time.Time

	mu      sync.Mutex
	startup []named
	ready   []named
	// degrading checks leave the process ready when they fail.
	degrading []named
	cache     map[string]result
	// last are the results of the last Refresh, by name.
	last []Result

	started  atomic.Bool
	stopping atomic.Bool
}

type named struct {
	// key is the check's cache key, its kind and name; a startup and a
	// readiness check may share a name.
	key, name string
	check     Check
}

type result struct {
	err error
	at  time.Time
}

// NewHealth has no checks yet; now is the clock its cache runs by.
func NewHealth(now func() time.Time) *Health {
	return &Health{now: now, cache: map[string]result{}}
}

// Startup adds a check that must pass once before /startupz answers 200.
func (h *Health) Startup(name string, c Check) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.startup = append(h.startup, named{"startup/" + name, name, c})
}

// Ready adds a check that must pass for /readyz to answer 200.
func (h *Health) Ready(name string, c Check) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ready = append(h.ready, named{"ready/" + name, name, c})
}

// Degrading adds a check that /readyz?verbose reports and that leaves the
// process ready when it fails. Refresh alone runs it, so a dependency that
// hangs holds up no probe.
func (h *Health) Degrading(name string, c Check) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.degrading = append(h.degrading, named{"degrading/" + name, name, c})
}

// The states of a check.
const (
	CheckOK       = "ok"
	CheckDegraded = "degraded"
	CheckFailed   = "fail"
)

// Result is how a check last ended. Error is empty for one that passed.
type Result struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// Refresh runs every check and keeps the results for the gauge and for
// /readyz. A startup check that passed once is not run again and stays ok.
// Checks that share a name are one, which the worse result names.
func (h *Health) Refresh(ctx context.Context) []Result {
	merged := map[string]status{}
	merge := func(name string, s status) {
		if had, ok := merged[name]; !ok || had.Status == CheckOK || s.Status == CheckFailed {
			merged[name] = s
		}
	}
	for name, s := range h.startupReport(ctx).Checks {
		merge(name, s)
	}
	for name, s := range h.run(ctx, h.checks(readyChecks)).Checks {
		merge(name, s)
	}
	for name, s := range h.run(ctx, h.checks(degradingChecks)).Checks {
		if s.Status != CheckOK {
			s.Status = CheckDegraded
		}
		merge(name, s)
	}
	out := make([]Result, 0, len(merged))
	for _, name := range slices.Sorted(maps.Keys(merged)) {
		out = append(out, Result{Name: name, Status: merged[name].Status, Error: merged[name].Error})
	}
	h.mu.Lock()
	h.last = out
	h.mu.Unlock()
	return out
}

// latest are the results of the last Refresh.
func (h *Health) latest() []Result {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last
}

// Measure registers the gauge of the checks, which shows the results of the
// last Refresh.
func (h *Health) Measure(meter metric.Meter) error {
	_, err := meter.Int64ObservableGauge("infraweave.health.check",
		metric.WithDescription("1 for a health check that passes, 0 for one that fails or is degraded"),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			for _, r := range h.latest() {
				var v int64
				if r.Status == CheckOK {
					v = 1
				}
				o.Observe(v, metric.WithAttributes(attribute.String("check", r.Name)))
			}
			return nil
		}))
	if err != nil {
		return fmt.Errorf("observe: health: %w", err)
	}
	return nil
}

// Stop makes /readyz answer 503 from now on, as shutdown begins.
func (h *Health) Stop() { h.stopping.Store(true) }

// report is the verbose form of a probe's answer.
type report struct {
	Status string            `json:"status"`
	Checks map[string]status `json:"checks"`
}

type status struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// run runs checks concurrently, each from its cache when the cached result
// is fresh.
func (h *Health) run(ctx context.Context, checks []named) report {
	results := make([]error, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Go(func() { results[i] = h.result(ctx, c) })
	}
	wg.Wait()
	rep := report{Status: "ok", Checks: map[string]status{}}
	for i, c := range checks {
		s := status{Status: "ok"}
		if results[i] != nil {
			s = status{Status: "fail", Error: results[i].Error()}
			rep.Status = "fail"
		}
		rep.Checks[c.name] = s
	}
	return rep
}

func (h *Health) result(ctx context.Context, c named) error {
	h.mu.Lock()
	r, ok := h.cache[c.key]
	h.mu.Unlock()
	if ok && h.now().Sub(r.at) < cacheFor {
		return r.err
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	err := c.check(ctx)
	h.mu.Lock()
	h.cache[c.key] = result{err: err, at: h.now()}
	h.mu.Unlock()
	return err
}

// checks copies one of h's lists.
func (h *Health) checks(list func(*Health) []named) []named {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(list(h))
}

func startupChecks(h *Health) []named   { return h.startup }
func readyChecks(h *Health) []named     { return h.ready }
func degradingChecks(h *Health) []named { return h.degrading }

// startupReport is /startupz's answer: once every startup check has passed
// it passes for good.
func (h *Health) startupReport(ctx context.Context) report {
	checks := h.checks(startupChecks)
	if h.started.Load() {
		rep := report{Status: CheckOK, Checks: map[string]status{}}
		for _, c := range checks {
			rep.Checks[c.name] = status{Status: CheckOK}
		}
		return rep
	}
	rep := h.run(ctx, checks)
	if rep.Status == "ok" {
		h.started.Store(true)
	}
	return rep
}

// readyReport is /readyz's answer.
func (h *Health) readyReport(ctx context.Context) report {
	if h.stopping.Load() {
		return report{Status: "fail", Checks: map[string]status{
			"shutdown": {Status: "fail", Error: "shutting down"},
		}}
	}
	rep := h.run(ctx, h.checks(readyChecks))
	for _, r := range h.latest() {
		if _, shown := rep.Checks[r.Name]; r.Status == CheckDegraded && !shown {
			rep.Checks[r.Name] = status{Status: r.Status, Error: r.Error}
		}
	}
	return rep
}

// Probes is the admin listener's handler: GET /livez answers 200 while the
// process serves HTTP, /startupz and /readyz answer 200 or 503 from h's
// checks, as ok or fail, or as JSON with ?verbose. Every other path or
// method is a problem detail.
//
// ref: decision 0017
func Probes(log *slog.Logger, h *Health) http.Handler { return probes(log, h) }

// Routes are what an admin listener serves beside the probes.
type Routes struct {
	// Metrics answers GET /metrics; nil serves none.
	Metrics http.Handler
	// Accounts answers GET /metrics/accounts; nil serves none.
	Accounts http.Handler
	// Profiles serves Go's profiling routes under /debug/pprof/. A profile
	// can hold secrets from the process's memory.
	Profiles bool
}

// Admin is the handler of an admin listener: Probes' routes and those of
// routes.
func Admin(log *slog.Logger, h *Health, routes Routes) http.Handler {
	r := probes(log, h)
	if routes.Metrics != nil {
		r.Method(http.MethodGet, "/metrics", routes.Metrics)
	}
	if routes.Accounts != nil {
		r.Method(http.MethodGet, "/metrics/accounts", routes.Accounts)
	}
	if routes.Profiles {
		profiles(r)
	}
	return r
}

// profiles adds the profiling routes to r. Index answers each named profile,
// such as heap; the others are not among them.
func profiles(r chi.Router) {
	r.Get("/debug/pprof/", pprof.Index)
	r.Get("/debug/pprof/{profile}", pprof.Index)
	r.Get("/debug/pprof/cmdline", pprof.Cmdline)
	r.Get("/debug/pprof/profile", pprof.Profile)
	r.Get("/debug/pprof/symbol", pprof.Symbol)
	r.Post("/debug/pprof/symbol", pprof.Symbol)
	r.Get("/debug/pprof/trace", pprof.Trace)
}

func probes(log *slog.Logger, h *Health) chi.Router {
	r := middleware.NewRouter(log)
	r.Get("/livez", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	r.Get("/startupz", func(w http.ResponseWriter, req *http.Request) {
		write(w, req, h.startupReport(req.Context()))
	})
	r.Get("/readyz", func(w http.ResponseWriter, req *http.Request) {
		write(w, req, h.readyReport(req.Context()))
	})
	return r
}

func write(w http.ResponseWriter, r *http.Request, rep report) {
	code := http.StatusOK
	if rep.Status != "ok" {
		code = http.StatusServiceUnavailable
	}
	if r.URL.Query().Has("verbose") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(rep)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(rep.Status + "\n"))
}
