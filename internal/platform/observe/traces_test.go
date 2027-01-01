package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

func tracing(endpoint, protocol string, ratio float64) TelemetryConfig {
	c := TelemetryDefaults()
	c.Traces = TracesConfig{Exporter: ExporterOTLP, SampleRatio: ratio}
	c.OTLP = OTLPConfig{Endpoint: endpoint, Protocol: protocol}
	c.Environment = "staging"
	return c
}

// built are c's traces beside the metrics that count their failures.
func built(t *testing.T, c TelemetryConfig, w io.Writer) (*Traces, *Metrics) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(w, nil))
	m, err := NewMetrics(t.Context(), c, "serve", log)
	if err != nil {
		t.Fatal(err)
	}
	return NewTraces(t.Context(), c, m, log), m
}

func TestUnitTracesConfig(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		edit func(*TracesConfig)
		want string
	}{
		"exporter": {func(c *TracesConfig) { c.Exporter = "zipkin" }, "telemetry.traces.exporter"},
		"above":    {func(c *TracesConfig) { c.SampleRatio = 1.1 }, "telemetry.traces.sample_ratio"},
		"below":    {func(c *TracesConfig) { c.SampleRatio = -0.1 }, "telemetry.traces.sample_ratio"},
	} {
		c := TelemetryDefaults()
		tc.edit(&c.Traces)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want it to name %s", name, err, tc.want)
		}
	}
}

// TestUnitTracesExport checks that shutdown sends the sampled spans, with
// the process's resource, and that a refused export is counted and logged.
func TestUnitTracesExport(t *testing.T) {
	t.Parallel()
	got := make(chan *collector.ExportTraceServiceRequest, 1)
	r := chi.NewRouter()
	r.Post("/base/v1/traces", func(_ http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		var in collector.ExportTraceServiceRequest
		if err := proto.Unmarshal(body, &in); err != nil {
			t.Error(err)
		}
		got <- &in
	})
	r.Post("/refusing/v1/traces", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) })
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	traces, _ := built(t, tracing(srv.URL+"/base", ProtocolHTTP, 1), io.Discard)
	_, span := traces.Provider().Tracer("test").Start(t.Context(), "sampled")
	span.End()
	done, cancel := context.WithCancel(t.Context())
	cancel()
	if err := traces.Shutdown(done); err != nil {
		t.Fatal(err)
	}
	select {
	case in := <-got:
		text := in.String()
		for _, want := range []string{"sampled", "infraweave-serve", "deployment.environment.name", "staging", "service.instance.id"} {
			if !strings.Contains(text, want) {
				t.Errorf("no %s in %s", want, text)
			}
		}
	default:
		t.Error("shutdown sent nothing")
	}

	var logged bytes.Buffer
	traces, m := built(t, tracing(srv.URL+"/refusing", ProtocolHTTP, 1), &logged)
	_, span = traces.Provider().Tracer("test").Start(t.Context(), "refused")
	span.End()
	if err := traces.Shutdown(t.Context()); err != nil {
		t.Errorf("a refused export is an error: %v", err)
	}
	if text := scrape(t, m); !strings.Contains(text, `infraweave_telemetry_export_failures_total{signal="traces"} 1`) {
		t.Errorf("the failure is not counted:\n%s", text)
	}
	if !strings.Contains(logged.String(), "trace export failed") {
		t.Errorf("logged %q", logged.String())
	}
}

// TestUnitTracesMisconfigured sets the environment, so it does not run in
// parallel.
func TestUnitTracesMisconfigured(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "http/json")
	var logged bytes.Buffer
	traces, _ := built(t, tracing("", "", 1), &logged)
	if !strings.Contains(logged.String(), "traces are not exported") {
		t.Errorf("logged %q", logged.String())
	}
	if _, span := traces.Provider().Tracer("test").Start(t.Context(), "x"); span.IsRecording() || !span.SpanContext().IsValid() {
		t.Error("without an exporter a span is recorded, or has no ID")
	}
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "")
	if e, err := otlpTraces(t.Context(), OTLPConfig{Endpoint: "http://127.0.0.1:1"}); err != nil || e == nil {
		t.Errorf("gRPC is not the default: %v", err)
	}
	if _, err := otlpTraces(t.Context(), OTLPConfig{Endpoint: "http://[", Protocol: ProtocolHTTP}); err == nil {
		t.Error("an endpoint that is no URL is accepted")
	}
}

func TestUnitALogLineNamesItsTrace(t *testing.T) {
	t.Parallel()
	traces, _ := built(t, TelemetryDefaults(), io.Discard)
	ctx, span := traces.Provider().Tracer("test").Start(t.Context(), "x")
	var out bytes.Buffer
	log, _, err := NewLogger(&out, LogDefaults(), "serve")
	if err != nil {
		t.Fatal(err)
	}
	log.InfoContext(ctx, "inside")
	log.InfoContext(t.Context(), "outside")
	d := json.NewDecoder(&out)
	var inside, outside map[string]any
	if err := d.Decode(&inside); err != nil {
		t.Fatal(err)
	}
	if err := d.Decode(&outside); err != nil {
		t.Fatal(err)
	}
	sc := span.SpanContext()
	if inside["trace_id"] != sc.TraceID().String() || inside["span_id"] != sc.SpanID().String() {
		t.Errorf("the line is %v, want the trace %s", inside, sc.TraceID())
	}
	if outside["trace_id"] != nil || outside["span_id"] != nil {
		t.Errorf("a line outside a span names one: %v", outside)
	}
}
