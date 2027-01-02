package harness

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"

	"github.com/go-chi/chi/v5"
	logscollector "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	metricscollector "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	tracecollector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	logsv1 "go.opentelemetry.io/proto/otlp/logs/v1"
	metricsv1 "go.opentelemetry.io/proto/otlp/metrics/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// maxExport bounds one export a Collector reads.
const maxExport = 64 << 20

// Collector is an OpenTelemetry collector for OTLP over HTTP with protobuf,
// which keeps every metric, span and log record it is sent.
type Collector struct {
	// URL is its base address, a telemetry.otlp.endpoint.
	URL string

	server *http.Server

	mu      sync.Mutex
	metrics []*metricsv1.Metric
	spans   []*tracev1.Span
	logs    []LogRecord
}

// LogRecord is a log record and the service.name of the process it came from.
type LogRecord struct {
	Service string
	Record  *logsv1.LogRecord
}

// Attribute is the record's attribute key as text, empty when it has none.
func (l LogRecord) Attribute(key string) string {
	for _, a := range l.Record.GetAttributes() {
		if a.GetKey() == key {
			return a.GetValue().GetStringValue()
		}
	}
	return ""
}

// StartCollector serves a Collector on a loopback port.
func StartCollector(ctx context.Context) (*Collector, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("collector: %w", err)
	}
	c := &Collector{URL: "http://" + l.Addr().String()}
	r := chi.NewRouter()
	r.Post("/v1/metrics", func(w http.ResponseWriter, req *http.Request) {
		var in metricscollector.ExportMetricsServiceRequest
		if !export(w, req, &in, &metricscollector.ExportMetricsServiceResponse{}) {
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, resource := range in.GetResourceMetrics() {
			for _, scope := range resource.GetScopeMetrics() {
				c.metrics = append(c.metrics, scope.GetMetrics()...)
			}
		}
	})
	r.Post("/v1/traces", func(w http.ResponseWriter, req *http.Request) {
		var in tracecollector.ExportTraceServiceRequest
		if !export(w, req, &in, &tracecollector.ExportTraceServiceResponse{}) {
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, resource := range in.GetResourceSpans() {
			for _, scope := range resource.GetScopeSpans() {
				c.spans = append(c.spans, scope.GetSpans()...)
			}
		}
	})
	r.Post("/v1/logs", func(w http.ResponseWriter, req *http.Request) {
		var in logscollector.ExportLogsServiceRequest
		if !export(w, req, &in, &logscollector.ExportLogsServiceResponse{}) {
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, resource := range in.GetResourceLogs() {
			service := LogRecord{Record: &logsv1.LogRecord{Attributes: resource.GetResource().GetAttributes()}}.Attribute("service.name")
			for _, scope := range resource.GetScopeLogs() {
				for _, record := range scope.GetLogRecords() {
					c.logs = append(c.logs, LogRecord{Service: service, Record: record})
				}
			}
		}
	})
	c.server = &http.Server{Handler: r} //nolint:gosec // one scenario's loopback server
	go func() { _ = c.server.Serve(l) }()
	return c, nil
}

// export reads one export into in and answers out, and reports whether the
// body was one.
func export(w http.ResponseWriter, req *http.Request, in, out proto.Message) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxExport))
	if err == nil {
		err = proto.Unmarshal(body, in)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	answer, err := proto.Marshal(out)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return false
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
	_, _ = w.Write(answer)
	return true
}

// Metrics are the metrics received so far, in order.
func (c *Collector) Metrics() []*metricsv1.Metric {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*metricsv1.Metric(nil), c.metrics...)
}

// Spans are the spans received so far, in order.
func (c *Collector) Spans() []*tracev1.Span {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*tracev1.Span(nil), c.spans...)
}

// Logs are the log records received so far, in order.
func (c *Collector) Logs() []LogRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]LogRecord(nil), c.logs...)
}

// Close stops the collector.
func (c *Collector) Close() error {
	if err := c.server.Close(); err != nil {
		return fmt.Errorf("collector: %w", err)
	}
	return nil
}
