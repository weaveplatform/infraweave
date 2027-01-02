package instruments

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/prometheus/otlptranslator"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// The files that list the metrics of each kind of process.
const (
	Server = "deploy/monitoring/instruments/server.txt"
	Agent  = "deploy/monitoring/instruments/agent.txt"
)

// The types of metric, as Prometheus names them.
const (
	Counter   = "counter"
	Gauge     = "gauge"
	Histogram = "histogram"
)

// Metric is one metric as Prometheus shows it.
type Metric struct {
	Name, Type string
	Labels     []string
}

// String is the metric's line in a file.
func (m Metric) String() string {
	return strings.Join(append([]string{m.Name, m.Type}, slices.Sorted(slices.Values(m.Labels))...), " ")
}

// Of is the metric that an OpenTelemetry instrument named name, which measures
// in unit, becomes on /metrics.
func Of(name, unit, kind string, labels ...string) Metric {
	types := map[string]otlptranslator.MetricType{
		Counter:   otlptranslator.MetricTypeMonotonicCounter,
		Gauge:     otlptranslator.MetricTypeGauge,
		Histogram: otlptranslator.MetricTypeHistogram,
	}
	namer := otlptranslator.NewMetricNamer("", otlptranslator.UnderscoreEscapingWithSuffixes)
	//nolint:errcheck // a name without a letter fails and is then empty, which no list holds
	family, _ := namer.Build(otlptranslator.Metric{Name: name, Unit: unit, Type: types[kind]})
	return Metric{Name: family, Type: kind, Labels: labels}
}

// Listed are the metrics of file whose names start with prefix, in its order.
func Listed(tb testing.TB, file, prefix string) []Metric {
	tb.Helper()
	raw, err := repofiles.Read(tb, file)
	if err != nil {
		tb.Fatal(err)
	}
	var out []Metric
	for line := range bytes.Lines(raw) {
		f := strings.Fields(string(line))
		if len(f) >= 2 && strings.HasPrefix(f[0], prefix) {
			out = append(out, Metric{Name: f[0], Type: f[1], Labels: f[2:]})
		}
	}
	return out
}
