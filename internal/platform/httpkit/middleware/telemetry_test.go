package middleware

import (
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestUnitRequestsAreMeasuredByRoutePattern holds the labels to what the
// server bounds: a path, a Host or a method of the client's own makes no
// series.
func TestUnitRequestsAreMeasuredByRoutePattern(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	tel, err := NewTelemetry(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	refuse := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/things/refused" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, req)
		})
	}
	find := func(req *http.Request) string { return r.Find(chi.NewRouteContext(), req.Method, req.URL.Path) }
	r.Use(tel.Requests(find), refuse, Recover(discard()))
	r.NotFound(NotFound)
	r.MethodNotAllowed(MethodNotAllowed)
	r.Get("/things/{id}", func(http.ResponseWriter, *http.Request) {})
	r.Get("/panics", func(http.ResponseWriter, *http.Request) { panic("x") })
	for _, req := range [][2]string{
		{http.MethodGet, "/things/1"},
		{http.MethodGet, "http://other.example/things/2"},
		{http.MethodGet, "/things/refused"},
		{http.MethodGet, "/panics"},
		{"BREW", "/nowhere"},
	} {
		serve(t, r, req[0], req[1])
	}
	var got metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &got); err != nil {
		t.Fatal(err)
	}
	m := got.ScopeMetrics[0].Metrics[0]
	h, ok := m.Data.(metricdata.Histogram[float64])
	if m.Name != "http.server.request.duration" || m.Unit != "s" || !ok {
		t.Fatalf("recorded %+v", m)
	}
	counts := map[attribute.Distinct]uint64{}
	for _, p := range h.DataPoints {
		counts[p.Attributes.Equivalent()] = p.Count
	}
	series := func(method string, status int, route ...attribute.KeyValue) attribute.Distinct {
		s := attribute.NewSet(append(route,
			attribute.String("http.request.method", method), attribute.Int("http.response.status_code", status))...)
		return s.Equivalent()
	}
	for key, want := range map[attribute.Distinct]uint64{
		series("GET", 200, attribute.String("http.route", "/things/{id}")): 2,
		series("GET", 401, attribute.String("http.route", "/things/{id}")): 1,
		series("GET", 500, attribute.String("http.route", "/panics")):      1,
		series("_OTHER", 405): 1,
	} {
		if counts[key] != want {
			t.Errorf("want %d requests of one series, got %+v", want, h.DataPoints)
		}
	}
	if len(counts) != 4 {
		t.Errorf("%d series, want 4: %+v", len(counts), h.DataPoints)
	}
}

func TestUnitTheZeroTelemetryMeasuresNothing(t *testing.T) {
	t.Parallel()
	served := false
	serve(t, Telemetry{}.Requests(nil)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true })), http.MethodGet, "/")
	if !served {
		t.Error("the handler did not run")
	}
}
