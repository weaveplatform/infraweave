package platform

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cucumber/godog"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	metricsv1 "go.opentelemetry.io/proto/otlp/metrics/v1"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// metricSteps scrape the scenario's first server and read what an
// OpenTelemetry collector was sent.
//
// ref: decision 0017 § "Metrics"
type metricSteps struct {
	w         *harness.World
	collector *harness.Collector
}

func (s *metricSteps) register(sc *godog.ScenarioContext) {
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if s.collector != nil {
			return ctx, s.collector.Close()
		}
		return ctx, nil
	})
	harness.ProcessOnly(sc, `^a scrape of the server eventually shows ["']([^']+?)["'](?: at (\d+))?$`, s.shows)
	harness.ProcessOnly(sc, `^a scrape of the server eventually shows ["']([^']+?)["'] above 0$`, s.above)
	harness.ProcessOnly(sc, `^the scrape of the accounts shows ["']([^']+?)["'](?: at (\d+))?$`, s.accountShows)
	harness.ProcessOnly(sc, `^an infraweave server that serves no account metrics$`, s.withoutAccounts)
	harness.ProcessOnly(sc, `^an object of (\d+) bytes is stored in "([a-z-]+)"$`, s.stored)
	harness.ProcessOnly(sc, `^no label of the scrape but worker_pool_id holds an ID$`, s.bounded)
	harness.ProcessOnly(sc, `^a state lock is held for a stack and a run that are gone$`, s.orphanLock)
	harness.ProcessOnly(sc, `^an OpenTelemetry collector$`, s.collect)
	harness.ProcessOnly(sc, `^a running infraweave server that pushes its metrics to the collector by "([^"]+)"$`, s.pushing)
	harness.ProcessOnly(sc, `^the collector has the metric "([^"]+)"$`, s.collected)
}

// scrape reads GET path as its series, each written as Prometheus writes it:
// the name, then its labels in order.
func (s *metricSteps) scrape(ctx context.Context, path string) (map[string]float64, error) {
	resp, err := s.w.Send(ctx, http.MethodGet, "admin", path)
	if err != nil {
		return nil, err
	}
	if resp.Status != http.StatusOK {
		return nil, fmt.Errorf("%w: GET %s answered %d: %s", harness.ErrStep, path, resp.Status, resp.Body)
	}
	parser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(resp.Body))
	if err != nil {
		return nil, fmt.Errorf("parse the scrape: %w", err)
	}
	series := map[string]float64{}
	for name, family := range families {
		for _, m := range family.GetMetric() {
			labels := make([]string, 0, len(m.GetLabel()))
			for _, l := range m.GetLabel() {
				labels = append(labels, l.GetName()+"="+strconv.Quote(l.GetValue()))
			}
			slices.Sort(labels)
			series[name+"{"+strings.Join(labels, ",")+"}"] = value(family.GetType(), m)
		}
	}
	return series, nil
}

// value is a sample's value, or a histogram's count.
func value(kind dto.MetricType, m *dto.Metric) float64 {
	switch kind { //nolint:exhaustive // the exporter serves these kinds
	case dto.MetricType_COUNTER:
		return m.GetCounter().GetValue()
	case dto.MetricType_HISTOGRAM:
		return float64(m.GetHistogram().GetSampleCount())
	default:
		return m.GetGauge().GetValue()
	}
}

// shows waits for series, at want when the step names a value. A series
// named without labels is any of the metric's.
func (s *metricSteps) shows(ctx context.Context, series, want string) error {
	return s.eventually(ctx, "/metrics", series, "at "+want, at(want))
}

// accountShows is shows for the accounts' scrape.
func (s *metricSteps) accountShows(ctx context.Context, series, want string) error {
	return s.eventually(ctx, "/metrics/accounts", series, "at "+want, at(want))
}

func at(want string) func(float64) bool {
	return func(v float64) bool { return want == "" || strconv.FormatFloat(v, 'f', -1, 64) == want }
}

func (s *metricSteps) withoutAccounts(ctx context.Context) error {
	s.w.Settings["telemetry"] = map[string]any{"account_metrics": map[string]any{"enabled": false}}
	_, err := s.w.StartServer(ctx, nil)
	return err
}

func (s *metricSteps) above(ctx context.Context, series string) error {
	return s.eventually(ctx, "/metrics", series, "above 0", func(v float64) bool { return v > 0 })
}

func (s *metricSteps) eventually(ctx context.Context, path, series, want string, ok func(float64) bool) error {
	series = s.w.Resolve(series)
	return deps.Eventually(ctx, "the scrape to show "+series, func(ctx context.Context) (bool, error) {
		got, err := s.scrape(ctx, path)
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
		found := fmt.Errorf("%w: no such series among %q", harness.ErrStep, others)
		for name, v := range got {
			if name != series && !strings.HasPrefix(name, series+"{") {
				continue
			}
			if ok(v) {
				return true, nil
			}
			found = fmt.Errorf("%w: %s is %v, want it %s", harness.ErrStep, name, v, want)
		}
		return false, found
	})
}

// stored records an object as a store's writer does once its upload ended.
func (s *metricSteps) stored(ctx context.Context, size int, store string) error {
	_, err := s.w.Query(ctx, fmt.Sprintf(`INSERT INTO blob_objects (store, key, size, sha256, state)
		VALUES ('%s', '%s/object', %d, sha256('object'), 'live')`, store, kernel.NewULID(), size))
	return err
}

// bounded holds the scrape to the cardinality rule: an ID a caller creates is
// never a label's value.
func (s *metricSteps) bounded(ctx context.Context) error {
	series, err := s.scrape(ctx, "/metrics")
	if err != nil {
		return err
	}
	for name := range series {
		for _, label := range strings.Split(name, `"`) {
			var id kernel.ULID
			if id.UnmarshalText([]byte(label)) == nil && !strings.Contains(name, `worker_pool_id="`+label) {
				return fmt.Errorf("%w: %s holds an ID", harness.ErrStep, name)
			}
		}
	}
	return nil
}

func (s *metricSteps) orphanLock(ctx context.Context) error {
	acct, stack, run := kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	_, err := s.w.Query(ctx, fmt.Sprintf(`INSERT INTO state_workspaces (account_id, id, stack_id, name)
			VALUES ('%[1]s', '%[2]s', '%[3]s', 'default');
		INSERT INTO state_locks (account_id, stack_id, workspace, lock_id, mode, run_id, triggered_by, info)
			VALUES ('%[1]s', '%[3]s', 'default', 'orphan', 'exclusive', '%[4]s', 'test', '{}')`,
		acct.UUID(), kernel.NewULID().UUID(), stack.UUID(), run.UUID()))
	return err
}

func (s *metricSteps) collect(ctx context.Context) error {
	c, err := harness.StartCollector(ctx)
	if err != nil {
		return err //nolint:wrapcheck // names the collector
	}
	u, err := url.Parse(c.URL)
	if err != nil {
		return fmt.Errorf("%w: the collector's URL: %w", harness.ErrStep, err)
	}
	s.collector, s.w.IDs["collector"] = c, c.URL
	s.w.HostPorts = append(s.w.HostPorts, u.Port())
	return nil
}

func (s *metricSteps) pushing(ctx context.Context, protocol string) error {
	s.w.Settings["telemetry"] = map[string]any{
		"metrics": map[string]any{"exporter": "otlp"},
		"otlp":    map[string]any{"endpoint": s.collector.URL, "protocol": protocol},
	}
	_, err := s.w.StartServer(ctx, nil)
	return err
}

func (s *metricSteps) collected(name string) error {
	if !slices.ContainsFunc(s.collector.Metrics(), func(m *metricsv1.Metric) bool { return m.GetName() == name }) {
		return fmt.Errorf("%w: the collector has no %s", harness.ErrStep, name)
	}
	return nil
}
