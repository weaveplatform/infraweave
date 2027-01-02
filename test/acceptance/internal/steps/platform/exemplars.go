package platform

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	metricsv1 "go.opentelemetry.io/proto/otlp/metrics/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// exemplarOf finds the span in the exemplar OpenMetrics writes after a sample.
var exemplarOf = regexp.MustCompile(` # \{[^}]*span_id="([0-9a-f]{16})"`)

// openMetrics is the lines of a scrape that asks for OpenMetrics.
func (s *traceSteps) openMetrics(ctx context.Context) ([]string, error) {
	resp, err := s.w.Admin.Do(ctx, http.MethodGet, "/metrics", nil, sdk.Header{Name: "Accept", Value: "application/openmetrics-text"})
	if err != nil {
		return nil, fmt.Errorf("%w: an OpenMetrics scrape: %w", harness.ErrStep, err)
	}
	return strings.Split(string(resp.Body), "\n"), nil
}

// spanOf is the collector's span id named name.
func (s *traceSteps) spanOf(id []byte, name string) bool {
	return slices.ContainsFunc(s.collector.Spans(), func(span *tracev1.Span) bool {
		return bytes.Equal(span.GetSpanId(), id) && span.GetName() == name
	})
}

func (s *traceSteps) linksTo(ctx context.Context, metric, name string) error {
	return deps.Eventually(ctx, metric+" to link to the span "+name, func(ctx context.Context) (bool, error) {
		lines, err := s.openMetrics(ctx)
		if err != nil {
			return false, err
		}
		for _, l := range lines {
			if found := exemplarOf.FindStringSubmatch(l); found != nil && strings.HasPrefix(l, metric+"_bucket{") {
				if id, err := hex.DecodeString(found[1]); err == nil && s.spanOf(id, name) {
					return true, nil
				}
			}
		}
		return false, fmt.Errorf("%w: no bucket of %s links to a span the collector has", harness.ErrStep, metric)
	})
}

func (s *traceSteps) linksNothing(ctx context.Context, metric string) error {
	return deps.Eventually(ctx, metric+" to show", func(ctx context.Context) (bool, error) {
		lines, err := s.openMetrics(ctx)
		if err != nil {
			return false, err
		}
		if i := slices.IndexFunc(lines, exemplarOf.MatchString); i >= 0 {
			return false, fmt.Errorf("%w: %w: %s", deps.ErrPermanent, harness.ErrStep, lines[i])
		}
		return slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, metric+"_bucket{") }), nil
	})
}

func (s *traceSteps) pushedLink(metric, name string) error {
	for _, m := range s.collector.Metrics() {
		if m.GetName() != metric {
			continue
		}
		for _, p := range m.GetHistogram().GetDataPoints() {
			if slices.ContainsFunc(p.GetExemplars(), func(e *metricsv1.Exemplar) bool { return s.spanOf(e.GetSpanId(), name) }) {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: no measurement of %s the collector has links to its span %q", harness.ErrStep, metric, name)
}
