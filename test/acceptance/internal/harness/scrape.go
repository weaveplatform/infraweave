package harness

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/deps"
)

// Series is a scrape's series, each named as Prometheus writes it: the name,
// then its labels in order.
type Series map[string]float64

// Scrape reads GET path of the admin listener at addr.
func Scrape(ctx context.Context, addr, path string) (Series, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		return nil, fmt.Errorf("scrape: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("scrape: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("scrape: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: GET %s answered %d: %s", ErrStep, path, resp.StatusCode, body)
	}
	parser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse the scrape: %w", err)
	}
	series := Series{}
	for name, family := range families {
		for _, m := range family.GetMetric() {
			labels := make([]string, 0, len(m.GetLabel()))
			for _, l := range m.GetLabel() {
				labels = append(labels, l.GetName()+"="+strconv.Quote(l.GetValue()))
			}
			slices.Sort(labels)
			series[name+"{"+strings.Join(labels, ",")+"}"] = sample(family.GetType(), m)
		}
	}
	return series, nil
}

// sample is a sample's value, or a histogram's count.
func sample(kind dto.MetricType, m *dto.Metric) float64 {
	switch kind { //nolint:exhaustive // the exporter serves these kinds
	case dto.MetricType_COUNTER:
		return m.GetCounter().GetValue()
	case dto.MetricType_HISTOGRAM:
		return float64(m.GetHistogram().GetSampleCount())
	default:
		return m.GetGauge().GetValue()
	}
}

// Shown waits until the series that scrape reads hold series at a value ok
// takes, which want names. A series named without labels is any of the
// metric's.
func Shown(ctx context.Context, scrape func(context.Context) (Series, error), series, want string, ok func(float64) bool) error {
	//nolint:wrapcheck // names what it waited for
	return deps.Eventually(ctx, "the scrape to show "+series, func(ctx context.Context) (bool, error) {
		got, err := scrape(ctx)
		if err != nil {
			return false, err
		}
		metric, _, _ := strings.Cut(series, "{")
		var others []string
		for name := range got {
			if strings.HasPrefix(name, metric+"{") {
				others = append(others, name)
			}
		}
		slices.Sort(others)
		found := fmt.Errorf("%w: no such series among %q", ErrStep, others)
		for name, v := range got {
			if name != series && !strings.HasPrefix(name, series+"{") {
				continue
			}
			if ok(v) {
				return true, nil
			}
			found = fmt.Errorf("%w: %s is %v, want it %s", ErrStep, name, v, want)
		}
		return false, found
	})
}

// At takes the value want, or any for an empty one.
func At(want string) func(float64) bool {
	return func(v float64) bool { return want == "" || strconv.FormatFloat(v, 'f', -1, 64) == want }
}

// Bounded holds s to the cardinality rule: an ID a caller creates is never a
// label's value, save a worker pool's.
func (s Series) Bounded() error {
	for name := range s {
		for _, label := range strings.Split(name, `"`) {
			var id kernel.ULID
			if id.UnmarshalText([]byte(label)) == nil && !strings.Contains(name, `worker_pool_id="`+label) {
				return fmt.Errorf("%w: %s holds an ID", ErrStep, name)
			}
		}
	}
	return nil
}
