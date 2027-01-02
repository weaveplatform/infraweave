package observe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"

	"github.com/weaveplatform/infraweave/internal/platform/buildinfo"
)

// LogsConfig is telemetry.logs.
type LogsConfig struct {
	// Exporter is none, or otlp, which sends each log line to the OTLP
	// endpoint as well as to stdout.
	Exporter string `mapstructure:"exporter"`
}

// Validate rejects an exporter that does not exist. prefix is the settings'
// key, such as telemetry.logs.
func (c LogsConfig) Validate(prefix string) error {
	if e := c.Exporter; e != ExporterNone && e != ExporterOTLP {
		return fmt.Errorf("%w: %s.exporter must be %s or %s, got %q", ErrTelemetryConfig, prefix, ExporterNone, ExporterOTLP, e)
	}
	return nil
}

// Logs is a process's logger and the export of its lines.
type Logs struct {
	// Logger writes what the process's own logger writes, and exports it.
	Logger *slog.Logger

	// provider is nil with no exporter.
	provider *sdklog.LoggerProvider
}

// NewLogs adds the export of c to log, the logger NewLogger made for mode,
// beside m, whose resource it shares and which counts the exports that fail.
// A line about a failed export goes to log alone, so a collector that is down
// is not sent its own outage. An OTLP exporter that can't be built is logged
// and left out, as NewMetrics leaves out its own.
//
// ref: decision 0017 § "Logs over OTLP"
func NewLogs(ctx context.Context, c TelemetryConfig, mode string, m *Metrics, log *slog.Logger) *Logs {
	if c.Logs.Exporter != ExporterOTLP {
		return &Logs{Logger: log}
	}
	exporter, err := otlpLogs(ctx, c.OTLP)
	if err != nil {
		log.ErrorContext(ctx, "logs are not exported: the OTLP exporter is misconfigured", "error", err)
		return &Logs{Logger: log}
	}
	provider := sdklog.NewLoggerProvider(sdklog.WithResource(m.resource),
		sdklog.WithProcessor(sdklog.NewBatchProcessor(&countedLogs{exporter, &m.logFailures, NewWarnings(log, time.Now)})))
	bridge := otelslog.NewHandler("infraweave", otelslog.WithLoggerProvider(provider))
	// The record has the span's IDs of its own, so its attributes don't.
	exported := Redact(requestHandler{Handler: bridge, spanless: true}).WithAttrs(standard(mode))
	return &Logs{Logger: slog.New(both{log.Handler(), exported}), provider: provider}
}

// standard are the attributes of every line.
func standard(mode string) []slog.Attr {
	return []slog.Attr{
		slog.String("service", Service),
		slog.String("mode", mode),
		slog.String("version", buildinfo.Version()),
	}
}

// otlpLogs is the exporter c and the standard variables name.
func otlpLogs(ctx context.Context, c OTLPConfig) (sdklog.Exporter, error) {
	switch protocol := protocolOf(c, "OTEL_EXPORTER_OTLP_LOGS_PROTOCOL"); protocol {
	case "", ProtocolGRPC:
		var o []otlploggrpc.Option
		if c.Endpoint != "" {
			o = append(o, otlploggrpc.WithEndpointURL(c.Endpoint))
		}
		return otlploggrpc.New(ctx, o...) //nolint:wrapcheck // logged as it is
	case ProtocolHTTP:
		var o []otlploghttp.Option
		if c.Endpoint != "" {
			endpoint, err := url.JoinPath(c.Endpoint, "v1", "logs")
			if err != nil {
				return nil, fmt.Errorf("telemetry.otlp.endpoint: %w", err)
			}
			o = append(o, otlploghttp.WithEndpointURL(endpoint))
		}
		return otlploghttp.New(ctx, o...) //nolint:wrapcheck // logged as it is
	default:
		return nil, fmt.Errorf("%w: OTLP protocol %q", ErrTelemetryConfig, protocol)
	}
}

// Shutdown exports what is not exported yet, for at most flushTimeout, even
// when ctx has ended.
func (l *Logs) Shutdown(ctx context.Context) error {
	if l.provider == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), flushTimeout)
	defer cancel()
	if err := l.provider.Shutdown(ctx); err != nil {
		return fmt.Errorf("observe: flush logs: %w", err)
	}
	return nil
}

// countedLogs is counted for logs.
type countedLogs struct {
	sdklog.Exporter

	failures interface{ Add(int64) int64 }
	warnings *Warnings
}

// Export counts and logs an export that fails, and answers no error, which
// the SDK would print to stderr outside the process's logger.
func (c *countedLogs) Export(ctx context.Context, records []sdklog.Record) error {
	if err := c.Exporter.Export(ctx, records); err != nil {
		c.failures.Add(1)
		c.warnings.Warn(ctx, "otlp", "log export failed", "error", err)
	}
	return nil
}

type unexported struct{}

// Unexported marks the lines logged under ctx as product data, such as a
// run's output: they are written to stdout and never exported.
func Unexported(ctx context.Context) context.Context {
	return context.WithValue(ctx, unexported{}, true)
}

// both writes each line to stdout's handler, whose level decides for the two,
// and to the exporter's.
type both struct{ stdout, exported slog.Handler }

func (h both) Enabled(ctx context.Context, l slog.Level) bool { return h.stdout.Enabled(ctx, l) }

func (h both) Handle(ctx context.Context, r slog.Record) error {
	err := h.stdout.Handle(ctx, r.Clone())
	if ctx.Value(unexported{}) != nil {
		return err //nolint:wrapcheck // a handler's error is the caller's to ignore
	}
	return errors.Join(err, h.exported.Handle(ctx, r.Clone()))
}

func (h both) WithAttrs(as []slog.Attr) slog.Handler {
	return both{h.stdout.WithAttrs(as), h.exported.WithAttrs(as)}
}

func (h both) WithGroup(name string) slog.Handler {
	return both{h.stdout.WithGroup(name), h.exported.WithGroup(name)}
}
