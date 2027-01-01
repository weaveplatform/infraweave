package platform

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/cucumber/godog"
	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// traceSteps read the spans the metric steps' collector was sent.
//
// ref: decision 0017 § "Traces"
type traceSteps struct {
	*metricSteps

	// found is the span the last step that looked for one settled on.
	found *tracev1.Span
}

func (s *traceSteps) register(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^a running infraweave server that sends the collector a share of ([01]) of its traces$`,
		func(ctx context.Context, ratio int) error {
			return s.start(ctx, map[string]any{"exporter": "otlp", "sample_ratio": ratio})
		})
	harness.ProcessOnly(sc, `^a running infraweave server that trusts its callers' traces and sends the collector a share of 0 of its own$`,
		func(ctx context.Context) error {
			return s.start(ctx, map[string]any{"exporter": "otlp", "sample_ratio": 0, "trust_incoming": true})
		})
	harness.ProcessOnly(sc, `^a running infraweave server that sends the collector its metrics and all its traces$`,
		func(ctx context.Context) error {
			return s.startWith(ctx, map[string]any{
				"traces": map[string]any{"exporter": "otlp", "sample_ratio": 1}, "metrics": map[string]any{"exporter": "otlp"},
			})
		})
	harness.ProcessOnly(sc, `^an OpenMetrics scrape eventually links "([^"]+)" to a span of the collector named "([^"]+)"$`, s.linksTo)
	harness.ProcessOnly(sc, `^an OpenMetrics scrape eventually shows "([^"]+)" and links nothing to a trace$`, s.linksNothing)
	harness.ProcessOnly(sc, `^the collector's metric "([^"]+)" links to a span it has named "([^"]+)"$`, s.pushedLink)
	harness.ProcessOnly(sc, `^a running infraweave server that exports no traces to the collector$`,
		func(ctx context.Context) error { return s.start(ctx, map[string]any{"exporter": "none"}) })
	harness.ProcessOnly(sc, `^"GET ([^"]+)" is sent on the API listener with the traceparent "([^"]+)"$`, s.send)
	harness.ProcessOnly(sc, `^the collector eventually has the span "([^"]+)" with "([^"]+)" as "([^"]+)"$`, s.with)
	harness.ProcessOnly(sc, `^the collector eventually has a child "([^"]+)" of that span with "([^"]+)" as "([^"]+)"$`, s.child)
	harness.ProcessOnly(sc, `^the collector eventually has the span "([^"]+)" linked to the trace "([0-9a-f]+)"$`, s.linked)
	harness.ProcessOnly(sc, `^the collector eventually has the span "([^"]+)" in the trace "([0-9a-f]+)"$`, s.within)
	harness.ProcessOnly(sc, `^the collector eventually has a job linked to that span$`, s.job)
	harness.ProcessOnly(sc, `^the collector has no span$`, s.none)
	harness.ProcessOnly(sc, `^no span holds "([^"]+)"$`, s.without)
	harness.ProcessOnly(sc, `^the trace of the last request is kept as "(\w+)"$`, s.keep)
	harness.ProcessOnly(sc, `^the collector eventually has the run's span "([^"]+)" in the trace "([^"]+)"$`,
		func(ctx context.Context, name, trace string) error { return s.within(ctx, name, s.w.Resolve(trace)) })
	harness.ProcessOnly(sc, `^the "request" log line of "([^"]+)" names (that span's|a) trace$`, s.logged)
}

func (s *traceSteps) start(ctx context.Context, traces map[string]any) error {
	return s.startWith(ctx, map[string]any{"traces": traces})
}

func (s *traceSteps) startWith(ctx context.Context, telemetry map[string]any) error {
	telemetry["otlp"] = map[string]any{"endpoint": s.collector.URL, "protocol": "http/protobuf"}
	s.w.Settings["telemetry"] = telemetry
	_, err := s.w.StartServer(ctx, nil)
	return err
}

func (s *traceSteps) send(ctx context.Context, path, traceparent string) error {
	resp, _ := s.w.API.Do(ctx, http.MethodGet, path, nil, sdk.Header{Name: "traceparent", Value: traceparent})
	if resp == nil {
		return fmt.Errorf("%w: GET %s got no answer", harness.ErrStep, path)
	}
	return nil
}

// eventually waits for a span named name that ok accepts, and keeps it.
func (s *traceSteps) eventually(ctx context.Context, name string, ok func(*tracev1.Span) bool) error {
	return deps.Eventually(ctx, "the collector to have the span "+name, func(context.Context) (bool, error) {
		names := map[string]int{}
		for _, span := range s.collector.Spans() {
			names[span.GetName()]++
			if span.GetName() == name && ok(span) {
				s.found = span
				return true, nil
			}
		}
		return false, fmt.Errorf("%w: the collector has %v", harness.ErrStep, names)
	})
}

func (s *traceSteps) with(ctx context.Context, name, key, value string) error {
	return s.eventually(ctx, name, func(span *tracev1.Span) bool { return attributeOf(span, key) == value })
}

func (s *traceSteps) child(ctx context.Context, name, key, value string) error {
	parent := s.found
	err := s.eventually(ctx, name, func(span *tracev1.Span) bool {
		return bytes.Equal(span.GetParentSpanId(), parent.GetSpanId()) && attributeOf(span, key) == value
	})
	s.found = parent
	return err
}

func (s *traceSteps) linked(ctx context.Context, name, trace string) error {
	return s.eventually(ctx, name, func(span *tracev1.Span) bool {
		return hex.EncodeToString(span.GetTraceId()) != trace && links(span, trace)
	})
}

func (s *traceSteps) within(ctx context.Context, name, trace string) error {
	return s.eventually(ctx, name, func(span *tracev1.Span) bool {
		return hex.EncodeToString(span.GetTraceId()) == trace && len(span.GetLinks()) == 0
	})
}

// job waits for any job the found request asked for: which kind it is, the
// domains decide.
func (s *traceSteps) job(ctx context.Context) error {
	trace := hex.EncodeToString(s.found.GetTraceId())
	return deps.Eventually(ctx, "a job linked to the trace "+trace, func(context.Context) (bool, error) {
		return slices.ContainsFunc(s.collector.Spans(), func(span *tracev1.Span) bool {
			return strings.HasPrefix(span.GetName(), "JOB ") && links(span, trace)
		}), nil
	})
}

func (s *traceSteps) none() error {
	if spans := s.collector.Spans(); len(spans) > 0 {
		return fmt.Errorf("%w: the collector has %d spans, the first %q", harness.ErrStep, len(spans), spans[0].GetName())
	}
	return nil
}

func (s *traceSteps) without(text string) error {
	for _, span := range s.collector.Spans() {
		if strings.Contains(span.String(), text) {
			return fmt.Errorf("%w: the span %q holds %q", harness.ErrStep, span.GetName(), text)
		}
	}
	return nil
}

func (s *traceSteps) logged(ctx context.Context, id, whose string) error {
	observed := &observeSteps{w: s.w}
	return deps.Eventually(ctx, "the access log line of "+id, func(context.Context) (bool, error) {
		lines, err := observed.lines()
		if err != nil {
			return false, err
		}
		for _, l := range lines {
			if l["msg"] != "request" || l["request_id"] != id {
				continue
			}
			trace, _ := l["trace_id"].(string)
			span, _ := l["span_id"].(string)
			if len(trace) != 32 || len(span) != 16 || whose != "a" && trace != hex.EncodeToString(s.found.GetTraceId()) {
				return false, fmt.Errorf("%w: the line names the trace %q and the span %q", harness.ErrStep, trace, span)
			}
			return true, nil
		}
		return false, nil
	})
}

// keep keeps the trace ID that the last request's access log line names, on
// whichever server took it, as {name}.
func (s *traceSteps) keep(ctx context.Context, name string) error {
	id := s.w.Last().Header.Get("X-Request-Id")
	return deps.Eventually(ctx, "the access log line of "+id, func(context.Context) (bool, error) {
		for _, srv := range s.w.Servers {
			for line := range bytes.Lines(srv.Stdout()) {
				var l struct {
					Msg     string `json:"msg"`
					Request string `json:"request_id"` //nolint:tagliatelle // the log's own name
					Trace   string `json:"trace_id"`   //nolint:tagliatelle // the log's own name
				}
				if json.Unmarshal(line, &l) == nil && l.Msg == "request" && l.Request == id && l.Trace != "" {
					s.w.IDs[name] = l.Trace
					return true, nil
				}
			}
		}
		return false, nil
	})
}

func links(span *tracev1.Span, trace string) bool {
	for _, l := range span.GetLinks() {
		if hex.EncodeToString(l.GetTraceId()) == trace {
			return true
		}
	}
	return false
}

// attributeOf is span's attribute key as text, empty when it has none.
func attributeOf(span *tracev1.Span, key string) string {
	for _, a := range span.GetAttributes() {
		if a.GetKey() != key {
			continue
		}
		switch v := a.GetValue().GetValue().(type) {
		case *commonv1.AnyValue_StringValue:
			return v.StringValue
		case *commonv1.AnyValue_IntValue:
			return strconv.FormatInt(v.IntValue, 10)
		}
	}
	return ""
}
