package misses

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
)

// The kinds of failure a report lists.
const (
	KindPackage = "package"
	KindFeature = "feature"
	KindSuite   = "suite"
)

// CucumberFile is the name of a features run's report among the results.
const CucumberFile = "cucumber.json"

// ErrInput is returned for plans or results the report cannot read.
var ErrInput = errors.New("miss report")

// Failure is one package or feature that failed in the queue's run.
type Failure struct {
	Kind string `json:"kind"`
	// Name is an import path, or a feature path relative to
	// test/acceptance.
	Name string `json:"name"`
	// Sources are the result directories it failed in, such as
	// results-unit-ubuntu-latest.
	Sources []string `json:"sources"`
	// SelectedBy are the plans that selected it; none makes it a miss.
	SelectedBy []string `json:"selectedBy"`
}

// Miss reports whether no grouped pull request's plan selected the
// failure.
func (f Failure) Miss() bool { return len(f.SelectedBy) == 0 }

// Report is every failure of a queue run against the plans of the pull
// requests grouped in it.
type Report struct {
	// Plans are the plans' labels, the file names without .json.
	Plans    []string  `json:"plans"`
	Failures []Failure `json:"failures"`
}

// Misses are the failures no plan selected.
func (r *Report) Misses() []Failure {
	return slices.DeleteFunc(slices.Clone(r.Failures), func(f Failure) bool { return !f.Miss() })
}

// Build reads every plan file in plans and every result under results,
// and returns the failures, each with the plans that selected it. A
// result directory's first component names its source. cucumber.json is
// a features run's report; any other file is go test output, as -json
// events or as text, whose failed packages it lists.
func Build(plans, results string) (*Report, error) {
	labelled, err := readPlans(plans)
	if err != nil {
		return nil, err
	}
	failed := map[string]*Failure{}
	add := func(kind, name, source string) {
		key := kind + ":" + name
		f, ok := failed[key]
		if !ok {
			f = &Failure{Kind: kind, Name: name, Sources: []string{}, SelectedBy: []string{}}
			failed[key] = f
		}
		if !slices.Contains(f.Sources, source) {
			f.Sources = append(f.Sources, source)
		}
	}
	err = filepath.WalkDir(results, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(results, file)
		if err != nil {
			return err //nolint:wrapcheck // wrapped below with ErrInput
		}
		source, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		raw, err := os.ReadFile(file) //nolint:gosec // a result the queue's jobs uploaded
		if err != nil {
			return err //nolint:wrapcheck // wrapped below with ErrInput
		}
		if name, isSuite := strings.CutPrefix(source, "results-lab-"); isSuite && d.Name() == "result.json" {
			var outcome struct {
				Passed *bool `json:"passed"`
			}
			if err := json.Unmarshal(raw, &outcome); err != nil || outcome.Passed == nil {
				return fmt.Errorf("%w: malformed suite outcome in %s", ErrInput, rel)
			}
			if !*outcome.Passed {
				add(KindSuite, name, source)
			}
			return nil
		}
		if d.Name() == CucumberFile {
			features, err := failedFeatures(raw)
			if err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
			for _, name := range features {
				add(KindFeature, name, source)
			}
			return nil
		}
		for _, name := range failedPackages(raw) {
			add(KindPackage, name, source)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: results: %w", ErrInput, err)
	}
	r := &Report{Plans: make([]string, 0, len(labelled)), Failures: make([]Failure, 0, len(failed))}
	for _, l := range labelled {
		r.Plans = append(r.Plans, l.label)
	}
	for _, f := range failed {
		for _, l := range labelled {
			if selects(l.plan, f.Kind, f.Name) {
				f.SelectedBy = append(f.SelectedBy, l.label)
			}
		}
		slices.Sort(f.Sources)
		r.Failures = append(r.Failures, *f)
	}
	slices.SortFunc(r.Failures, func(a, b Failure) int {
		return strings.Compare(a.Kind+":"+a.Name, b.Kind+":"+b.Name)
	})
	return r, nil
}

type labelledPlan struct {
	label string
	plan  *plan.Plan
}

func readPlans(dir string) ([]labelledPlan, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: plans: %w", ErrInput, err)
	}
	var out []labelledPlan
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		p, err := plan.Read(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInput, err)
		}
		out = append(out, labelledPlan{label: strings.TrimSuffix(e.Name(), ".json"), plan: p})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s holds no plan, so no failure can be judged", ErrInput, dir)
	}
	return out, nil
}

// selects reports whether p selected the package or feature: everything
// selects both, a package is selected through its unit or acc entry, and
// a feature through any partition's.
func selects(p *plan.Plan, kind, name string) bool {
	if kind == KindSuite {
		return slices.ContainsFunc(p.Suites.Entries, func(item plan.Entry) bool { return item.Name == name })
	}
	if p.Everything != nil {
		return true
	}
	named := func(e plan.Entry) bool { return e.Name == name }
	if kind == KindPackage {
		return slices.ContainsFunc(p.Unit.Entries, named) || slices.ContainsFunc(p.Acc.Entries, named)
	}
	return slices.ContainsFunc(p.Features.Partitions, func(q plan.Partition) bool { return slices.ContainsFunc(q.Entries, named) })
}

// textFail is go test's line for a failed package: FAIL, a tab or spaces,
// the import path, then its time or "[build failed]".
var textFail = regexp.MustCompile(`^FAIL\s+(\S+/\S+)`)

// failedPackages lists the packages go test output reports as failed,
// from a -json event of Action fail without a Test, or a text FAIL line.
func failedPackages(raw []byte) []string {
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		var event struct {
			Action  string `json:"Action"`  //nolint:tagliatelle // go test's event field
			Package string `json:"Package"` //nolint:tagliatelle // go test's event field
			Test    string `json:"Test"`    //nolint:tagliatelle // go test's event field
		}
		name := ""
		if json.Unmarshal(line, &event) == nil {
			if event.Action == "fail" && event.Test == "" {
				name = event.Package
			}
		} else if m := textFail.FindSubmatch(line); m != nil {
			name = string(m[1])
		}
		if name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// failedFeatures lists the features of a cucumber report with a step that
// failed or is undefined, each relative to test/acceptance.
func failedFeatures(raw []byte) ([]string, error) {
	var report []struct {
		URI      string `json:"uri"`
		Elements []struct {
			Steps []struct {
				Result struct {
					Status string `json:"status"`
				} `json:"result"`
			} `json:"steps"`
		} `json:"elements"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, err //nolint:wrapcheck // the caller names the file
	}
	var out []string
	for _, f := range report {
		failed := false
		for _, e := range f.Elements {
			for _, s := range e.Steps {
				failed = failed || s.Result.Status == "failed" || s.Result.Status == "undefined"
			}
		}
		name := strings.TrimPrefix(path.Clean(f.URI), plan.AcceptanceDir+"/")
		if failed && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out, nil
}

// WriteMarkdown writes the report for a job summary: each failure, where
// it failed and which plans selected it, misses first named as such.
func (r *Report) WriteMarkdown(w io.Writer) error {
	var b strings.Builder
	b.WriteString("### Miss report\n\n")
	fmt.Fprintf(&b, "Plans: %s.\n\n", strings.Join(r.Plans, ", "))
	if len(r.Failures) == 0 {
		b.WriteString("No package or feature failed.\n")
	} else {
		fmt.Fprintf(&b, "%d failed; %d outside every grouped pull request's plan, each a selector bug.\n\n", len(r.Failures), len(r.Misses()))
		b.WriteString("| Failure | Kind | Failed in | Selected by |\n|---|---|---|---|\n")
		for _, f := range r.Failures {
			by := strings.Join(f.SelectedBy, ", ")
			if f.Miss() {
				by = "**none: a miss**"
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", f.Name, f.Kind, strings.Join(f.Sources, ", "), by)
		}
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the report: %w", err)
	}
	return nil
}
