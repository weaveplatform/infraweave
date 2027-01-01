package observe

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"
	collector "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/protobuf/proto"
)

func scrape(t *testing.T, m *Metrics) string {
	t.Helper()
	w := httptest.NewRecorder()
	Admin(slog.New(slog.DiscardHandler), NewHealth(time.Now), Routes{Metrics: m}).
		ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /metrics answered %d: %s", w.Code, w.Body)
	}
	return w.Body.String()
}

func pushing(endpoint, protocol string) TelemetryConfig {
	c := TelemetryDefaults()
	c.Metrics.Exporter, c.OTLP = ExporterOTLP, OTLPConfig{Endpoint: endpoint, Protocol: protocol}
	return c
}

func TestUnitTelemetryConfig(t *testing.T) {
	t.Parallel()
	if err := TelemetryDefaults().Validate(); err != nil {
		t.Errorf("the defaults are refused: %v", err)
	}
	if err := pushing("https://collector:4318/base", ProtocolHTTP).Validate(); err != nil {
		t.Errorf("a full configuration is refused: %v", err)
	}
	err := TelemetryConfig{
		Metrics: MetricsConfig{Exporter: "datadog"}, OTLP: OTLPConfig{Endpoint: "collector:4317", Protocol: "http/json"},
	}.Validate()
	if !errors.Is(err, ErrTelemetryConfig) {
		t.Fatalf("got %v", err)
	}
	for _, key := range []string{"telemetry.metrics.exporter", "telemetry.otlp.endpoint", "telemetry.otlp.protocol"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("%v does not name %s", err, key)
		}
	}
}

// TestUnitMetricsScrape checks that a scrape serves a domain's instrument
// beside the process's own, without the scope's labels.
func TestUnitMetricsScrape(t *testing.T) {
	t.Parallel()
	for mode, service := range map[string]string{"serve,scheduler": "infraweave", "scheduler": "infraweave-scheduler"} {
		m, err := NewMetrics(t.Context(), TelemetryDefaults(), mode, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		c, err := m.Provider().Meter("test").Int64Counter("infraweave.test.things")
		if err != nil {
			t.Fatal(err)
		}
		c.Add(t.Context(), 2, metric.WithAttributes(attribute.String("kind", "a")))
		got := scrape(t, m)
		for _, want := range []string{
			`infraweave_test_things_total{kind="a"} 2`, `infraweave_build_info{commit=`,
			`infraweave_telemetry_export_failures_total{signal="metrics"} 0`, `service_name="` + service + `"`,
			"\ngo_goroutine_count ", "\ngo_memory_used_bytes{", "\nprocess_memory_usage_bytes ",
			`process_cpu_time_seconds_total{cpu_mode="user"}`, `process_cpu_time_seconds_total{cpu_mode="system"}`,
		} {
			if !strings.Contains(got, want) {
				t.Errorf("%s: no %s in\n%s", mode, want, got)
			}
		}
		if err := m.Shutdown(t.Context()); err != nil {
			t.Error(err)
		}
	}
}

// TestUnitMetricsPush checks that shutdown pushes to the collector at the
// endpoint's own path, and that a refused push is counted and logged while
// the scrape still answers.
func TestUnitMetricsPush(t *testing.T) {
	t.Parallel()
	got := make(chan *collector.ExportMetricsServiceRequest, 1)
	r := chi.NewRouter()
	r.Post("/base/v1/metrics", func(_ http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		var in collector.ExportMetricsServiceRequest
		if err := proto.Unmarshal(body, &in); err != nil {
			t.Error(err)
		}
		got <- &in
	})
	r.Post("/refusing/v1/metrics", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) })
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	m, err := NewMetrics(t.Context(), pushing(srv.URL+"/base", ProtocolHTTP), "serve", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.Shutdown(ended); err != nil {
		t.Fatal(err)
	}
	in := <-got
	if len(in.GetResourceMetrics()) != 1 {
		t.Errorf("pushed %v", in)
	}

	var logged bytes.Buffer
	m, err = NewMetrics(t.Context(), pushing(srv.URL+"/refusing", ProtocolHTTP), "serve",
		slog.New(slog.NewTextHandler(&logged, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.provider.ForceFlush(t.Context()); err != nil {
		t.Errorf("a refused push is an error: %v", err)
	}
	if got := scrape(t, m); !strings.Contains(got, `infraweave_telemetry_export_failures_total{signal="metrics"} 1`) {
		t.Errorf("the failure is not counted:\n%s", got)
	}
	if !strings.Contains(logged.String(), "metrics export failed") {
		t.Errorf("logged %q", logged.String())
	}
}

// TestUnitMetricsMisconfigured checks that an exporter that can't be built
// is logged and leaves the scrape working. It sets the environment, so it
// does not run in parallel.
func TestUnitMetricsMisconfigured(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/json")
	var logged bytes.Buffer
	m, err := NewMetrics(t.Context(), pushing("", ""), "serve", slog.New(slog.NewTextHandler(&logged, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logged.String(), "metrics are not pushed") || !strings.Contains(scrape(t, m), "infraweave_build_info") {
		t.Errorf("logged %q", logged.String())
	}
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "")
	if e, err := otlpMetrics(t.Context(), OTLPConfig{Endpoint: "http://127.0.0.1:1"}); err != nil || e == nil {
		t.Errorf("gRPC is not the default: %v", err)
	}
	if _, err := otlpMetrics(t.Context(), OTLPConfig{Endpoint: "http://[", Protocol: ProtocolHTTP}); err == nil {
		t.Error("an endpoint that is no URL is accepted")
	}
}

// TestUnitGauge checks that each Set replaces every series, and that they
// leave the scrape once they are older than the gauge keeps them.
func TestUnitGauge(t *testing.T) {
	t.Parallel()
	m, err := NewMetrics(t.Context(), TelemetryDefaults(), "serve", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_000_000, 0)
	g, err := NewGauge(m.Provider().Meter("test"), "infraweave.test.held", "Held", "", time.Minute,
		func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	of := func(v string) []attribute.KeyValue { return []attribute.KeyValue{attribute.String("of", v)} }
	g.Set([]Reading{{Value: 3, Attributes: of("a")}})
	if got := scrape(t, m); !strings.Contains(got, `infraweave_test_held{of="a"} 3`) {
		t.Errorf("not served:\n%s", got)
	}
	g.Set([]Reading{{Value: 4, Attributes: of("b")}})
	if got := scrape(t, m); strings.Contains(got, `of="a"`) || !strings.Contains(got, `infraweave_test_held{of="b"} 4`) {
		t.Errorf("the series are not replaced:\n%s", got)
	}
	now = now.Add(time.Minute + time.Second)
	if got := scrape(t, m); strings.Contains(got, "infraweave_test_held{") {
		t.Errorf("a stale figure is served:\n%s", got)
	}
	cause := errors.New("instrument refused")
	if _, err := NewGauge(refusedGauge{err: cause}, "infraweave.test.held", "", "", 0, time.Now); !errors.Is(err, cause) {
		t.Errorf("got %v", err)
	}
}

type refusedGauge struct {
	noop.Meter

	err error
}

func (m refusedGauge) Float64ObservableGauge(string, ...metric.Float64ObservableGaugeOption) (metric.Float64ObservableGauge, error) {
	return nil, m.err
}

// TestUnitExemplars serves the trace of a latency measured inside a sampled
// span to a scraper that asks for OpenMetrics, and to no other, and none for
// a span that isn't sampled.
func TestUnitExemplars(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		flags  trace.TraceFlags
		accept string
		want   bool
	}{
		"sampled":               {trace.FlagsSampled, "application/openmetrics-text", true},
		"sampled, plain format": {trace.FlagsSampled, "", false},
		"not sampled":           {0, "application/openmetrics-text", false},
	} {
		m, err := NewMetrics(t.Context(), TelemetryDefaults(), "serve", slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		h, err := m.Provider().Meter("test").Float64Histogram("infraweave.test.duration")
		if err != nil {
			t.Fatal(err)
		}
		h.Record(trace.ContextWithSpanContext(t.Context(), trace.NewSpanContext(trace.SpanContextConfig{
			TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}, TraceFlags: c.flags,
		})), 1)
		w := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil)
		r.Header.Set("Accept", c.accept)
		m.ServeHTTP(w, r)
		if got := strings.Contains(w.Body.String(), `trace_id="01000000000000000000000000000000"`); got != c.want {
			t.Errorf("%s: an exemplar is served: %v, want %v", name, got, c.want)
		}
		if got := w.Header().Get("Content-Type"); strings.Contains(got, "openmetrics") != (c.accept != "") {
			t.Errorf("%s: answered as %s", name, got)
		}
	}
}
