package observe

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	collector "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	logsv1 "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"
)

func logging(endpoint, protocol string) TelemetryConfig {
	c := TelemetryDefaults()
	c.Logs.Exporter = ExporterOTLP
	c.OTLP = OTLPConfig{Endpoint: endpoint, Protocol: protocol}
	return c
}

// exporting are c's logs over a logger at info that writes to w.
func exporting(t *testing.T, c TelemetryConfig, w io.Writer) (*Logs, *slog.LevelVar, *Metrics) {
	t.Helper()
	log, level, err := NewLogger(w, LogDefaults(), "serve")
	if err != nil {
		t.Fatal(err)
	}
	m, err := NewMetrics(t.Context(), c, "serve", log)
	if err != nil {
		t.Fatal(err)
	}
	return NewLogs(t.Context(), c, "serve", m, log), level, m
}

func attributesOf(r *logsv1.LogRecord) map[string]string {
	out := map[string]string{}
	for _, a := range r.GetAttributes() {
		out[a.GetKey()] = a.GetValue().GetStringValue()
	}
	return out
}

func TestUnitLogsExport(t *testing.T) {
	t.Parallel()
	got := make(chan *collector.ExportLogsServiceRequest, 1)
	r := chi.NewRouter()
	r.Post("/base/v1/logs", func(_ http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		var in collector.ExportLogsServiceRequest
		if err := proto.Unmarshal(body, &in); err != nil {
			t.Error(err)
		}
		got <- &in
	})
	r.Post("/refusing/v1/logs", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) })
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	var stdout bytes.Buffer
	logs, level, _ := exporting(t, logging(srv.URL+"/base", ProtocolHTTP), &stdout)
	traces, _ := built(t, TelemetryDefaults(), io.Discard)
	ctx, span := traces.Provider().Tracer("test").Start(t.Context(), "x")
	log := logs.Logger.With("token", "hunter2").WithGroup("job")
	log.DebugContext(ctx, "below the level")
	log.WarnContext(ctx, "a line", "kind", "audit.ship")
	logs.Logger.InfoContext(Unexported(ctx), "plan output")
	level.Set(slog.LevelError)
	log.WarnContext(ctx, "below the new level")
	if err := logs.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	in := <-got
	records := in.GetResourceLogs()[0].GetScopeLogs()[0].GetLogRecords()
	if len(records) != 1 {
		t.Fatalf("%d records: %v", len(records), records)
	}
	record, id := records[0], span.SpanContext()
	if record.GetBody().GetStringValue() != "a line" || record.GetSeverityNumber() != logsv1.SeverityNumber_SEVERITY_NUMBER_WARN ||
		!bytes.Equal(record.GetTraceId(), traceBytes(id.TraceID())) || !bytes.Equal(record.GetSpanId(), spanBytes(id.SpanID())) {
		t.Errorf("record %v", record)
	}
	a := attributesOf(record)
	if a["service"] != Service || a["mode"] != "serve" || a["version"] == "" || a["token"] != Redacted || a["trace_id"] != "" {
		t.Errorf("attributes %v", a)
	}
	if text := in.String(); !strings.Contains(text, "audit.ship") || strings.Contains(text, "hunter2") || !strings.Contains(text, "infraweave-serve") {
		t.Errorf("exported %s", text)
	}
	out := stdout.String()
	if strings.Count(out, "\n") != 2 || !strings.Contains(out, `"msg":"a line"`) || !strings.Contains(out, `"msg":"plan output"`) ||
		!strings.Contains(out, id.TraceID().String()) {
		t.Errorf("stdout %s", out)
	}

	stdout.Reset()
	logs, _, m := exporting(t, logging(srv.URL+"/refusing", ProtocolHTTP), &stdout)
	logs.Logger.Info("refused")
	if err := logs.Shutdown(t.Context()); err != nil {
		t.Errorf("a refused export is an error: %v", err)
	}
	if text := scrape(t, m); !strings.Contains(text, `infraweave_telemetry_export_failures_total{signal="logs"} 1`) {
		t.Errorf("the failure is not counted:\n%s", text)
	}
	if !strings.Contains(stdout.String(), "log export failed") {
		t.Errorf("stdout %s", stdout.String())
	}
}

func traceBytes(id [16]byte) []byte { return id[:] }
func spanBytes(id [8]byte) []byte   { return id[:] }

// TestUnitLogsMisconfigured sets the environment, so it does not run in
// parallel.
func TestUnitLogsMisconfigured(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_PROTOCOL", "http/json")
	var stdout bytes.Buffer
	logs, _, _ := exporting(t, logging("", ""), &stdout)
	logs.Logger.Info("still here")
	if out := stdout.String(); !strings.Contains(out, "logs are not exported") || !strings.Contains(out, "still here") {
		t.Errorf("stdout %s", out)
	}
	if err := logs.Shutdown(t.Context()); err != nil {
		t.Error(err)
	}
	t.Setenv("OTEL_EXPORTER_OTLP_LOGS_PROTOCOL", "")
	if e, err := otlpLogs(t.Context(), OTLPConfig{Endpoint: "http://127.0.0.1:1"}); err != nil || e == nil {
		t.Errorf("gRPC is not the default: %v", err)
	}
	if _, err := otlpLogs(t.Context(), OTLPConfig{Endpoint: "http://[", Protocol: ProtocolHTTP}); err == nil {
		t.Error("an endpoint that is no URL is accepted")
	}
	c := TelemetryDefaults()
	c.Logs.Exporter = "loki"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "telemetry.logs.exporter") {
		t.Errorf("an unknown exporter: %v", err)
	}
}
