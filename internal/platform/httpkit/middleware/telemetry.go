package middleware

import (
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// methods are the request methods a label may hold. Any other is a word the
// client chose.
var methods = []string{
	http.MethodConnect, http.MethodDelete, http.MethodGet, http.MethodHead, http.MethodOptions,
	http.MethodPatch, http.MethodPost, http.MethodPut, http.MethodTrace,
}

// Telemetry measures the requests a listener answers. The zero Telemetry
// measures nothing.
type Telemetry struct {
	duration metric.Float64Histogram
}

// NewTelemetry measures on meter.
func NewTelemetry(meter metric.Meter) (Telemetry, error) {
	// The semantic convention's name, attributes and bucket boundaries.
	// The server.address attribute is absent because a client chooses it,
	// in its Host header.
	// ref: decision 0017 § "Metrics"
	d, err := meter.Float64Histogram("http.server.request.duration",
		metric.WithDescription("Duration of HTTP server requests."), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.005, .01, .025, .05, .075, .1, .25, .5, .75, 1, 2.5, 5, 7.5, 10))
	if err != nil {
		return Telemetry{}, fmt.Errorf("http metrics: %w", err)
	}
	return Telemetry{duration: d}, nil
}

// Requests records each request's duration under its method, route pattern
// and status. route finds the pattern that serves a request, empty for none:
// chi's own route context names it only once the request has passed every
// control, so those a control refuses would all count as unrouted.
func (t Telemetry) Requests(route func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if t.duration == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, start := r.Context(), time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			finished := false
			pattern := route(r)
			defer func() {
				t.duration.Record(ctx, time.Since(start).Seconds(),
					metric.WithAttributes(requestAttributes(r, pattern, statusOf(ww, finished))...))
			}()
			next.ServeHTTP(ww, r)
			finished = true
		})
	}
}

func requestAttributes(r *http.Request, route string, status int) []attribute.KeyValue {
	method := r.Method
	if !slices.Contains(methods, method) {
		method = "_OTHER"
	}
	out := []attribute.KeyValue{
		attribute.String("http.request.method", method),
		attribute.Int("http.response.status_code", status),
	}
	if route != "" {
		out = append(out, attribute.String("http.route", route))
	}
	return out
}

// statusOf is the status ww's client got: 500 for a handler that did not
// finish, which Recover or net/http ends, and 200 for one that wrote none.
func statusOf(ww middleware.WrapResponseWriter, finished bool) int {
	switch {
	case !finished:
		return http.StatusInternalServerError
	case ww.Status() == 0:
		return http.StatusOK
	}
	return ww.Status()
}

// routeOf is the chi route pattern that served r, empty when none did.
func routeOf(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil {
		return rc.RoutePattern()
	}
	return ""
}
