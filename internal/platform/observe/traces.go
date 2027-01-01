package observe

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// ExporterNone is telemetry.traces.exporter's default: no trace leaves the
// process.
const ExporterNone = "none"

// TracesConfig is telemetry.traces.
type TracesConfig struct {
	// Exporter is none, or otlp, which sends sampled traces to the OTLP
	// endpoint.
	Exporter string `mapstructure:"exporter"`
	// SampleRatio is the share of the traces the process begins that are
	// sampled, from 0 to 1.
	SampleRatio float64 `mapstructure:"sample_ratio"`
	// TrustIncoming continues an API client's own trace, which then decides
	// whether the request is sampled.
	TrustIncoming bool `mapstructure:"trust_incoming"`
}

// Traces is a process's tracer provider.
type Traces struct {
	provider *sdktrace.TracerProvider
}

// NewTraces builds the process's tracer provider beside m, whose resource it
// shares and which counts the exports that fail. With no exporter it still
// gives every request and job a trace ID for their log lines, and samples
// nothing. An OTLP exporter that can't be built is logged and left out, as
// NewMetrics leaves out its own.
//
// ref: decision 0017 § "Traces"
func NewTraces(ctx context.Context, c TelemetryConfig, m *Metrics, log *slog.Logger) *Traces {
	options := []sdktrace.TracerProviderOption{sdktrace.WithResource(m.resource), sdktrace.WithSampler(sdktrace.NeverSample())}
	if c.Traces.Exporter == ExporterOTLP {
		exporter, err := otlpTraces(ctx, c.OTLP)
		if err != nil {
			log.ErrorContext(ctx, "traces are not exported: the OTLP exporter is misconfigured", "error", err)
		} else {
			options = append(options,
				sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(c.Traces.SampleRatio))),
				sdktrace.WithBatcher(&countedSpans{exporter, &m.traceFailures, NewWarnings(log, time.Now)}))
		}
	}
	return &Traces{provider: sdktrace.NewTracerProvider(options...)}
}

// otlpTraces is the exporter c and the standard variables name.
func otlpTraces(ctx context.Context, c OTLPConfig) (sdktrace.SpanExporter, error) {
	switch protocol := protocolOf(c, "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL"); protocol {
	case "", ProtocolGRPC:
		var o []otlptracegrpc.Option
		if c.Endpoint != "" {
			o = append(o, otlptracegrpc.WithEndpointURL(c.Endpoint))
		}
		return otlptracegrpc.New(ctx, o...) //nolint:wrapcheck // logged as it is
	case ProtocolHTTP:
		var o []otlptracehttp.Option
		if c.Endpoint != "" {
			endpoint, err := url.JoinPath(c.Endpoint, "v1", "traces")
			if err != nil {
				return nil, fmt.Errorf("telemetry.otlp.endpoint: %w", err)
			}
			o = append(o, otlptracehttp.WithEndpointURL(endpoint))
		}
		return otlptracehttp.New(ctx, o...) //nolint:wrapcheck // logged as it is
	default:
		return nil, fmt.Errorf("%w: OTLP protocol %q", ErrTelemetryConfig, protocol)
	}
}

// Provider starts the spans no other span is the parent of. A span below one
// comes from its parent's provider.
func (t *Traces) Provider() trace.TracerProvider { return t.provider }

// Shutdown exports what is not exported yet, for at most flushTimeout, even
// when ctx has ended.
func (t *Traces) Shutdown(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), flushTimeout)
	defer cancel()
	if err := t.provider.Shutdown(ctx); err != nil {
		return fmt.Errorf("observe: flush traces: %w", err)
	}
	return nil
}

// countedSpans is counted for traces.
type countedSpans struct {
	sdktrace.SpanExporter

	failures interface{ Add(int64) int64 }
	warnings *Warnings
}

// ExportSpans counts and logs an export that fails, and answers no error,
// which the SDK would print to stderr outside the process's logger.
func (c *countedSpans) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	if err := c.SpanExporter.ExportSpans(ctx, spans); err != nil {
		c.failures.Add(1)
		c.warnings.Warn(ctx, "otlp", "trace export failed", "error", err)
	}
	return nil
}

// TraceContext is the W3C trace context of ctx's span, for work that carries
// it on later, as a job and a run do; empty without one.
func TraceContext(ctx context.Context) (parent, state string) {
	c := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, c)
	return c["traceparent"], c["tracestate"]
}
