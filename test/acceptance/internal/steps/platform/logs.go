package platform

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// logSteps read the log records the metric steps' collector was sent.
//
// ref: decision 0017 § "Logs over OTLP"
type logSteps struct {
	*traceSteps
}

func (s *logSteps) register(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^a running infraweave server that sends the collector its logs and all its traces$`,
		func(ctx context.Context) error {
			return s.startWith(ctx, map[string]any{
				"traces": map[string]any{"exporter": "otlp", "sample_ratio": 1}, "logs": map[string]any{"exporter": "otlp"},
			})
		})
	harness.ProcessOnly(sc, `^the OpenTelemetry collector stops$`, func() error { return s.collector.Close() })
	harness.ProcessOnly(sc, `^the collector eventually has the "([^"]+)" log record of "([^"]+)", in that span's trace$`, s.record)
	harness.ProcessOnly(sc, `^the collector eventually has the "([^"]+)" log record of the service "([^"]+)"$`, s.ofService)
	harness.ProcessOnly(sc, `^the collector has no log record$`, func() error { return s.noRecord("") })
	harness.ProcessOnly(sc, `^no log record of the collector holds "([^"]+)"$`, s.noRecord)
}

func (s *logSteps) record(ctx context.Context, message, request string) error {
	trace := hex.EncodeToString(s.found.GetTraceId())
	return s.has(ctx, message, func(l harness.LogRecord) bool {
		return l.Attribute("request_id") == request && hex.EncodeToString(l.Record.GetTraceId()) == trace
	})
}

func (s *logSteps) ofService(ctx context.Context, message, service string) error {
	return s.has(ctx, message, func(l harness.LogRecord) bool { return l.Service == service })
}

func (s *logSteps) has(ctx context.Context, message string, ok func(harness.LogRecord) bool) error {
	return deps.Eventually(ctx, "the collector to have the log record "+message, func(context.Context) (bool, error) {
		messages := map[string]int{}
		for _, l := range s.collector.Logs() {
			body := l.Record.GetBody().GetStringValue()
			messages[body]++
			if body == message && ok(l) {
				return true, nil
			}
		}
		return false, fmt.Errorf("%w: the collector has %v", harness.ErrStep, messages)
	})
}

// noRecord holds the collector to no record with text, or to none at all for
// an empty one.
func (s *logSteps) noRecord(text string) error {
	for _, l := range s.collector.Logs() {
		if strings.Contains(l.Record.String(), text) {
			return fmt.Errorf("%w: the collector has %q", harness.ErrStep, l.Record.String())
		}
	}
	return nil
}
