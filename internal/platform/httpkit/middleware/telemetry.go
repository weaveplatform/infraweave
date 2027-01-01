package middleware

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// methods are the request methods a label may hold. Any other is a word the
// client chose.
var methods = []string{
	http.MethodConnect, http.MethodDelete, http.MethodGet, http.MethodHead, http.MethodOptions,
	http.MethodPatch, http.MethodPost, http.MethodPut, http.MethodTrace,
}

// Telemetry measures and traces the requests a listener answers. The zero
// Telemetry does neither.
type Telemetry struct {
	duration metric.Float64Histogram
	tracer   trace.Tracer
	trust    bool
}

// NewTelemetry measures on meter and traces with tracer. trust continues a
// client's own trace. Without it the request's trace only links to the
// client's, so no caller decides what is sampled.
//
// ref: decision 0017 § "Traces"
func NewTelemetry(meter metric.Meter, tracer trace.Tracer, trust bool) (Telemetry, error) {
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
	return Telemetry{duration: d, tracer: tracer, trust: trust}, nil
}

// Requests records each request's span and duration under its method, route
// pattern and status. route finds the pattern that serves a request, empty for none:
// chi's own route context names it only once the request has passed every
// control, so those a control refuses would all count as unrouted.
func (t Telemetry) Requests(route func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if t.duration == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received, pattern, start := r.Context(), route(r), time.Now()
			ctx, span := t.span(received, r, pattern)
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			finished := false
			defer func() {
				status := statusOf(ww, finished)
				attributes := requestAttributes(r, pattern, status)
				t.duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(attributes...))
				span.SetAttributes(attributes...)
				if status >= http.StatusInternalServerError {
					span.SetStatus(codes.Error, "")
				}
				span.End()
			}()
			next.ServeHTTP(ww, r.WithContext(ctx))
			finished = true
		})
	}
}

// span starts r's span. Its name and attributes hold the route's pattern
// and never the path, whose segments a client chooses.
func (t Telemetry) span(ctx context.Context, r *http.Request, route string) (context.Context, trace.Span) {
	options := []trace.SpanStartOption{
		trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(attribute.String("infraweave.request_id", RequestIDFrom(ctx))),
	}
	sent := propagation.TraceContext{}.Extract(ctx, propagation.HeaderCarrier(r.Header))
	if caller := trace.SpanContextFromContext(sent); t.trust {
		ctx = sent
	} else if caller.IsValid() {
		options = append(options, trace.WithLinks(trace.Link{SpanContext: caller}))
	}
	return t.tracer.Start(ctx, strings.TrimSpace(methodOf(r)+" "+route), options...) //nolint:spancheck // the caller ends it
}

// methodOf is r's method as a label or a span may hold it.
func methodOf(r *http.Request) string {
	if !slices.Contains(methods, r.Method) {
		return "_OTHER"
	}
	return r.Method
}

func requestAttributes(r *http.Request, route string, status int) []attribute.KeyValue {
	out := []attribute.KeyValue{
		attribute.String("http.request.method", methodOf(r)),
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
