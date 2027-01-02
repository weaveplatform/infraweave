package agenttest

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// Metrics takes the metrics of what it is given to and reads them back.
type Metrics struct {
	reader   *sdkmetric.ManualReader
	provider *sdkmetric.MeterProvider
}

// NewMetrics takes metrics in memory.
func NewMetrics() *Metrics {
	reader := sdkmetric.NewManualReader()
	return &Metrics{reader, sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))}
}

// Meter is the meter to measure with.
func (m *Metrics) Meter() metric.Meter { return m.provider.Meter("test") }

// Read answers each series there is, named <instrument>{<key>=<value>,…}: the
// value of a counter or a gauge, and of a histogram how many it holds.
func (m *Metrics) Read(ctx context.Context) (map[string]float64, error) {
	var got metricdata.ResourceMetrics
	if err := m.reader.Collect(ctx, &got); err != nil {
		return nil, fmt.Errorf("read the metrics: %w", err)
	}
	out := map[string]float64{}
	add := func(name string, of attribute.Set, v float64) {
		labels := make([]string, 0, of.Len())
		for _, kv := range of.ToSlice() {
			labels = append(labels, string(kv.Key)+"="+kv.Value.String())
		}
		out[name+"{"+strings.Join(labels, ",")+"}"] = v
	}
	for _, scope := range got.ScopeMetrics {
		for _, i := range scope.Metrics {
			switch data := i.Data.(type) {
			case metricdata.Sum[int64]:
				for _, p := range data.DataPoints {
					add(i.Name, p.Attributes, float64(p.Value))
				}
			case metricdata.Gauge[int64]:
				for _, p := range data.DataPoints {
					add(i.Name, p.Attributes, float64(p.Value))
				}
			case metricdata.Gauge[float64]:
				for _, p := range data.DataPoints {
					add(i.Name, p.Attributes, p.Value)
				}
			case metricdata.Histogram[float64]:
				for _, p := range data.DataPoints {
					add(i.Name, p.Attributes, float64(p.Count))
				}
			}
		}
	}
	return out, nil
}

var (
	values = regexp.MustCompile(`=[^,}]*`)
	named  = regexp.MustCompile(`^infraweave(\.[a-z][a-z0-9_]*){2,}\{`)
)

// Faults is what is wrong with series, as Read answers them, against want:
// every instrument a process has, with its attributes' keys, such as
// infraweave.launcher.polls{outcome}.
//
// ref: decision 0017 § "Metrics"
func Faults(series map[string]float64, want ...string) []string {
	got := map[string]bool{}
	for s := range series {
		got[values.ReplaceAllString(s, "")] = true
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(got)) {
		if !named.MatchString(name) {
			out = append(out, name+" is not named infraweave.<area>.<name>")
		}
		if !slices.Contains(want, name) {
			out = append(out, name+" is not in the list")
		}
	}
	for _, name := range want {
		if !got[name] {
			out = append(out, name+" has no series")
		}
	}
	return out
}
