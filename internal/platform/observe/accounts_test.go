package observe

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

//go:embed testdata/account_metrics.golden
var accountMetricNames string

// supplied are sources with figures of one account each.
func supplied() AccountSources {
	acme, limit := Tenant{Account: "dev", Organization: "acme"}, int64(4)
	return AccountSources{
		PublicWorkerPools: func(context.Context) ([]PublicWorkerPool, error) {
			return []PublicWorkerPool{
				{Tenant: acme, Pending: 2, Busy: 1, Parallelism: &limit},
				{Tenant: Tenant{Account: "free", Organization: "acme"}},
			}, nil
		},
		WorkerPools: func(context.Context) ([]WorkerPool, error) {
			return []WorkerPool{{Tenant: acme, ID: "01", Name: "Builders", Pending: 5, Busy: 2, Workers: 3, Drained: 1}}, nil
		},
		Usage: func(context.Context) ([]Usage, error) {
			return []Usage{{
				Tenant: acme, From: time.Unix(86400, 0), To: time.Unix(172800, 0),
				Private: 90 * time.Second, Public: time.Minute, Seats: 7,
			}}, nil
		},
	}
}

func accountScrape(t *testing.T, edit func(*AccountMetricsConfig), s AccountSources) (int, string) {
	t.Helper()
	c := TelemetryDefaults().AccountMetrics
	edit(&c)
	w := httptest.NewRecorder()
	NewAccountMetrics(c, s, slog.New(slog.DiscardHandler)).
		ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics/accounts", nil))
	return w.Code, w.Body.String()
}

// TestUnitAccountMetricNames holds the series to testdata, written from the
// exporter's own table.
//
// ref: report 19 § 10
func TestUnitAccountMetricNames(t *testing.T) {
	t.Parallel()
	code, body := accountScrape(t, func(*AccountMetricsConfig) {}, supplied())
	if code != http.StatusOK {
		t.Fatalf("answered %d: %s", code, body)
	}
	parser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := parser.TextToMetricFamilies(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(families))
	for name, f := range families {
		line := []string{name, strings.ToLower(f.GetType().String())}
		for _, l := range f.GetMetric()[0].GetLabel() {
			line = append(line, l.GetName())
		}
		slices.Sort(line[2:])
		got = append(got, strings.Join(line, " "))
	}
	slices.Sort(got)
	if strings.Join(got, "\n")+"\n" != accountMetricNames {
		t.Errorf("serves\n%s\nwant\n%s", strings.Join(got, "\n"), accountMetricNames)
	}
	for _, series := range []string{
		`infraweave_public_worker_pool_parallelism{account="dev",organization="acme"} 4`,
		`infraweave_worker_pool_workers_drained{account="dev",organization="acme",worker_pool_id="01",worker_pool_name="Builders"} 1`,
		`infraweave_current_billing_period_used_private_seconds{account="dev",organization="acme"} 90`,
		`infraweave_current_billing_period_start_timestamp_seconds{account="dev",organization="acme"} 86400`,
	} {
		if !strings.Contains(body, series+"\n") {
			t.Errorf("no %s in\n%s", series, body)
		}
	}
	if strings.Contains(body, `parallelism{account="free"`) {
		t.Error("an account without a limit has one")
	}
}

func TestUnitAccountCollectors(t *testing.T) {
	t.Parallel()
	stalled := func(ctx context.Context) ([]Usage, error) { select {} } //nolint:revive // it ignores its deadline
	failing := func(context.Context) ([]Usage, error) { return nil, errors.New("database is away") }
	panicking := func(context.Context) ([]Usage, error) { panic("no figures") }
	for name, tc := range map[string]struct {
		usage      func(context.Context) ([]Usage, error)
		collectors []string
		partial    bool
		code       int
		want       []string
		not        string
	}{
		"strict": {
			usage: failing, code: 500, want: []string{"collector usage: database is away"}, not: "infraweave_",
		},
		"strict, stalled": {
			usage: stalled, code: 500, want: []string{"collector usage: context deadline exceeded"}, not: "infraweave_",
		},
		"strict, panicking": {
			usage: panicking, code: 500, want: []string{"collector usage: panicked: no figures"}, not: "infraweave_",
		},
		"partial": {
			usage: stalled, partial: true, code: 200,
			want: []string{
				`infraweave_scrape_collector_success{collector="usage"} 0`,
				`infraweave_scrape_collector_supported{collector="usage"} 1`,
				`infraweave_scrape_collector_success{collector="workerpools"} 1`,
				`infraweave_worker_pool_workers{`,
			},
			not: "infraweave_current_",
		},
		"partial, none left": {
			usage: failing, collectors: []string{CollectUsage, CollectAggregates}, partial: true, code: 500,
			want: []string{"collector aggregates: not supported", "collector usage: database is away"}, not: "infraweave_",
		},
		"strict, unsupported": {
			collectors: []string{CollectWorkerPools, CollectAggregates}, code: 500,
			want: []string{"collector aggregates: not supported"}, not: "infraweave_",
		},
		"partial, unsupported": {
			collectors: []string{CollectWorkerPools, CollectAggregates}, partial: true, code: 200,
			want: []string{
				`infraweave_scrape_collector_supported{collector="aggregates"} 0`,
				`infraweave_scrape_collector_success{collector="aggregates"} 0`,
				`infraweave_scrape_collector_supported{collector="workerpools"} 1`,
			},
			not: `collector="usage"`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := supplied()
			if tc.usage != nil {
				s.Usage = tc.usage
			}
			code, body := accountScrape(t, func(c *AccountMetricsConfig) {
				c.PartialScrapes, c.ScrapeTimeout = tc.partial, 50*time.Millisecond
				if tc.collectors != nil {
					c.Collectors = tc.collectors
				}
			}, s)
			if code != tc.code || strings.Contains(body, tc.not) {
				t.Errorf("answered %d, want %d without %q:\n%s", code, tc.code, tc.not, body)
			}
			for _, want := range tc.want {
				if !strings.Contains(body, want) {
					t.Errorf("no %q in\n%s", want, body)
				}
			}
		})
	}
}

func TestUnitAccountMetricsConfig(t *testing.T) {
	t.Parallel()
	for i, tc := range []struct {
		edit func(*AccountMetricsConfig)
		want string
	}{
		{func(c *AccountMetricsConfig) { c.Collectors = []string{"stacks"} }, "collectors"},
		{func(c *AccountMetricsConfig) { c.Collectors = []string{CollectUsage, CollectUsage} }, "collectors"},
		{func(c *AccountMetricsConfig) { c.Collectors = nil }, "collectors"},
		{func(c *AccountMetricsConfig) { c.ScrapeTimeout = 0 }, "scrape_timeout"},
		{func(c *AccountMetricsConfig) { c.Enabled, c.Collectors = false, nil }, ""},
	} {
		c := TelemetryDefaults()
		tc.edit(&c.AccountMetrics)
		err := c.Validate()
		if (tc.want == "") != (err == nil) || !strings.Contains(fmt.Sprint(err), tc.want) {
			t.Errorf("%d: got %v, want it to name %q", i, err, tc.want)
		}
	}
}
