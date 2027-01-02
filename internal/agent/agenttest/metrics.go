package agenttest

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/weaveplatform/infraweave/test/instruments"
)

// Metrics takes the metrics of what it is given to and reads them back.
type Metrics struct {
	reader   *sdkmetric.ManualReader
	provider *sdkmetric.MeterProvider
	// instruments are those that Read met, by name.
	instruments map[string]instrument
}

type instrument struct{ unit, kind string }

// NewMetrics takes metrics in memory.
func NewMetrics() *Metrics {
	reader := sdkmetric.NewManualReader()
	return &Metrics{reader, sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)), map[string]instrument{}}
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
			of := instrument{i.Unit, instruments.Gauge}
			switch data := i.Data.(type) {
			case metricdata.Sum[int64]:
				of.kind = instruments.Counter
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
				of.kind = instruments.Histogram
				for _, p := range data.DataPoints {
					add(i.Name, p.Attributes, float64(p.Count))
				}
			}
			m.instruments[i.Name] = of
		}
	}
	return out, nil
}

// Served are the metrics there are, as /metrics names them, by name.
func (m *Metrics) Served(ctx context.Context) ([]instruments.Metric, error) {
	series, err := m.Read(ctx)
	if err != nil {
		return nil, err
	}
	var out []instruments.Metric
	for _, s := range slices.Sorted(maps.Keys(series)) {
		name, labels, _ := strings.Cut(strings.TrimSuffix(s, "}"), "{")
		of := m.instruments[name]
		metric := instruments.Of(name, of.unit, of.kind, keys(labels)...)
		if !slices.ContainsFunc(out, func(o instruments.Metric) bool { return o.String() == metric.String() }) {
			out = append(out, metric)
		}
	}
	slices.SortFunc(out, func(a, b instruments.Metric) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// keys are those of labels, as Read writes them.
func keys(labels string) []string {
	var out []string
	for kv := range strings.SplitSeq(labels, ",") {
		if k, _, ok := strings.Cut(kv, "="); ok {
			out = append(out, k)
		}
	}
	return out
}
