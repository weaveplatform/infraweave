package monitoringfiles

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/rulefmt"
	"github.com/prometheus/prometheus/promql/parser"
	"go.yaml.in/yaml/v3"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/instruments"
)

const (
	dashboardFile = "deploy/monitoring/dashboards/platform-health.json"
	rulesFile     = "deploy/monitoring/alerts/infraweave.rules.yaml"
	collectorFile = "deploy/monitoring/collector/otel-collector.yaml"
	accountsFile  = "internal/platform/observe/testdata/account_metrics.golden"
	pageFile      = "docs/implementation/monitoring.md"
)

var (
	promqlParser = parser.NewParser(parser.Options{})
	discard      = slog.New(slog.DiscardHandler)
)

func read(t *testing.T, file string) string {
	t.Helper()
	raw, err := repofiles.Read(t, file)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n") // as a Windows checkout has them
}

// served are the labels of each series infraweave serves, by its name in a
// query.
func served(t *testing.T) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, file := range []string{instruments.Server, instruments.Agent, accountsFile} {
		for _, m := range instruments.Listed(t, file, "") {
			if m.Type != instruments.Histogram {
				out[m.Name] = append(out[m.Name], m.Labels...)
				continue
			}
			out[m.Name+"_bucket"] = append(slices.Clone(m.Labels), "le")
			out[m.Name+"_sum"], out[m.Name+"_count"] = m.Labels, m.Labels
		}
	}
	return out
}

// target are the labels a scraper or the collector adds to each series.
var target = []string{"job", "instance"}

// queryFaults are what is wrong with query: what doesn't parse, and the metrics
// and labels that no process serves.
func queryFaults(query string, served map[string][]string) []string {
	// Grafana's own variable stands for a duration.
	expr, err := promqlParser.ParseExpr(strings.ReplaceAll(query, "$__rate_interval", "5m"))
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", query, err)}
	}
	var out []string
	known := func(label string, of []string) {
		if !slices.Contains(of, label) && !slices.Contains(target, label) {
			out = append(out, fmt.Sprintf("%s: no metric in it has the label %s", query, label))
		}
	}
	selected := func(n parser.Node) []string {
		var all []string
		parser.Inspect(n, func(n parser.Node, _ []parser.Node) error {
			if s, ok := n.(*parser.VectorSelector); ok {
				all = append(all, served[s.Name]...)
			}
			return nil
		})
		return all
	}
	parser.Inspect(expr, func(n parser.Node, _ []parser.Node) error {
		switch n := n.(type) {
		case *parser.VectorSelector:
			if _, ok := served[n.Name]; !ok {
				out = append(out, fmt.Sprintf("%s: nothing serves %s", query, n.Name))
				return nil
			}
			for _, m := range n.LabelMatchers {
				if m.Name != model.MetricNameLabel {
					known(m.Name, served[n.Name])
				}
			}
		case *parser.AggregateExpr:
			for _, label := range n.Grouping {
				known(label, selected(n.Expr))
			}
		}
		return nil
	})
	return out
}

// ruleFaults are what is wrong with a rules file, whose alerts page explains.
func ruleFaults(raw, page string, served map[string][]string) []string {
	groups, errs := rulefmt.Parse([]byte(raw), false, model.UTF8Validation, promqlParser, discard)
	if len(errs) > 0 {
		return []string{fmt.Sprint(errs)}
	}
	var out []string
	for _, g := range groups.Groups {
		for _, r := range g.Rules {
			out = append(out, queryFaults(r.Expr, served)...)
			if r.Annotations["summary"] == "" || r.Annotations["action"] == "" || r.Labels["severity"] == "" {
				out = append(out, r.Alert+" lacks a summary, an action or a severity")
			}
			if !strings.HasSuffix(r.Annotations["runbook_url"], "/"+pageFile+"#"+strings.ToLower(r.Alert)) ||
				!strings.Contains(page, "\n### "+r.Alert+"\n") {
				out = append(out, r.Alert+" has no section in "+pageFile+", or doesn't link to it")
			}
		}
	}
	return out
}

type panel struct {
	ID      int     `json:"id"`
	Title   string  `json:"title"`
	Type    string  `json:"type"`
	Panels  []panel `json:"panels"`
	Targets []struct {
		Expr string `json:"expr"`
	} `json:"targets"`
}

func dashboardFaults(raw string, served map[string][]string) []string {
	var dashboard struct {
		Panels []panel `json:"panels"`
	}
	if err := json.Unmarshal([]byte(raw), &dashboard); err != nil {
		return []string{err.Error()}
	}
	var out []string
	seen := map[int]bool{}
	var check func([]panel)
	check = func(panels []panel) {
		for _, p := range panels {
			if p.ID == 0 || seen[p.ID] {
				out = append(out, fmt.Sprintf("%s: the panel ID %d is used twice or missing", p.Title, p.ID))
			}
			seen[p.ID] = true
			if p.Type != "row" && len(p.Targets) == 0 {
				out = append(out, p.Title+" has no query")
			}
			for _, q := range p.Targets {
				out = append(out, queryFaults(q.Expr, served)...)
			}
			check(p.Panels)
		}
	}
	check(dashboard.Panels)
	if len(seen) == 0 {
		out = append(out, "the dashboard has no panel")
	}
	return out
}

// collectorFaults are what is wrong with a collector's configuration: what
// isn't YAML, and the components of a pipeline that it doesn't define.
func collectorFaults(raw string) []string {
	var c struct {
		Receivers  map[string]any `yaml:"receivers"`
		Processors map[string]any `yaml:"processors"`
		Exporters  map[string]any `yaml:"exporters"`
		Service    struct {
			Pipelines map[string]struct {
				Receivers  []string `yaml:"receivers"`
				Processors []string `yaml:"processors"`
				Exporters  []string `yaml:"exporters"`
			} `yaml:"pipelines"`
		} `yaml:"service"`
	}
	if err := yaml.Unmarshal([]byte(raw), &c); err != nil {
		return []string{err.Error()}
	}
	var out []string
	for _, signal := range []string{"logs", "metrics", "traces"} {
		p, ok := c.Service.Pipelines[signal]
		if !ok || len(p.Receivers) == 0 || len(p.Exporters) == 0 {
			out = append(out, "no pipeline takes "+signal)
		}
		for _, of := range []struct {
			names   []string
			defined map[string]any
		}{{p.Receivers, c.Receivers}, {p.Processors, c.Processors}, {p.Exporters, c.Exporters}} {
			for _, name := range of.names {
				if _, ok := of.defined[name]; !ok {
					out = append(out, signal+": "+name+" is not defined")
				}
			}
		}
	}
	return out
}

func TestUnitMonitoringFilesMatchInstruments(t *testing.T) {
	t.Parallel()
	metrics := served(t)
	for file, faults := range map[string][]string{
		dashboardFile: dashboardFaults(read(t, dashboardFile), metrics),
		rulesFile:     ruleFaults(read(t, rulesFile), read(t, pageFile), metrics),
		collectorFile: collectorFaults(read(t, collectorFile)),
	} {
		if len(faults) > 0 {
			t.Errorf("%s:\n%s", file, strings.Join(faults, "\n"))
		}
	}
	collector := read(t, collectorFile)
	for _, path := range []string{"/metrics", "/metrics/accounts"} {
		if !strings.Contains(collector, "metrics_path: "+path+"\n") {
			t.Errorf("%s doesn't scrape %s", collectorFile, path)
		}
	}
}

// TestUnitMonitoringFaults holds the checks to files that are wrong.
func TestUnitMonitoringFaults(t *testing.T) {
	t.Parallel()
	metrics := map[string][]string{"jobs": {"queue"}, "took_bucket": {"le"}}
	rule := func(expr, rest string) string {
		return "groups:\n  - name: g\n    rules:\n      - alert: Late\n        expr: " + expr + "\n" + rest
	}
	const complete = `        labels: {severity: warning}
        annotations: {summary: s, action: a, runbook_url: "https://x/docs/implementation/monitoring.md#late"}
`
	page := "# Monitoring\n\n### Late\n"
	for name, c := range map[string]struct {
		faults []string
		want   string
	}{
		"a sound rule":      {ruleFaults(rule(`sum by (queue, job) (jobs{queue="a"}) > 1`, complete), page, metrics), ""},
		"an unknown metric": {ruleFaults(rule("job > 1", complete), page, metrics), "nothing serves job"},
		"an unknown label":  {ruleFaults(rule(`jobs{kind="a"} > 1`, complete), page, metrics), "has the label kind"},
		"an unknown group":  {ruleFaults(rule(`sum by (kind) (jobs) > 1`, complete), page, metrics), "has the label kind"},
		"a broken query":    {ruleFaults(rule("jobs >", complete), page, metrics), "parse error"},
		"a broken file":     {ruleFaults("groups: [", page, metrics), "yaml"},
		"an unknown field":  {ruleFaults(rule("jobs > 1", "        four: 5m\n"+complete), page, metrics), "four"},
		"no action":         {ruleFaults(rule("jobs > 1", ""), page, metrics), "lacks a summary"},
		"no section":        {ruleFaults(rule("jobs > 1", complete), "", metrics), "has no section"},

		"a sound dashboard": {dashboardFaults(
			`{"panels":[{"id":1,"type":"row","panels":[{"id":2,"targets":[{"expr":"rate(took_bucket[$__rate_interval])"}]}]}]}`, metrics), ""},
		"no JSON":          {dashboardFaults("{", metrics), "unexpected end"},
		"no panel":         {dashboardFaults("{}", metrics), "no panel"},
		"an ID used twice": {dashboardFaults(`{"panels":[{"id":1,"type":"row"},{"id":1,"type":"row"}]}`, metrics), "used twice"},
		"no query":         {dashboardFaults(`{"panels":[{"id":1,"title":"Jobs"}]}`, metrics), "Jobs has no query"},
		"a wrong query":    {dashboardFaults(`{"panels":[{"id":1,"targets":[{"expr":"gone"}]}]}`, metrics), "nothing serves gone"},

		"no YAML":      {collectorFaults("\t"), "yaml"},
		"no pipelines": {collectorFaults("receivers: {otlp: }"), "no pipeline takes logs"},
		"an undefined exporter": {collectorFaults(
			"receivers: {otlp: }\nservice: {pipelines: {logs: {receivers: [otlp], exporters: [otlphttp]}}}"), "logs: otlphttp is not defined"},
	} {
		got := strings.Join(c.faults, "\n")
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
