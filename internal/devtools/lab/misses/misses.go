package misses

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
)

// The files a job's results hold: a features run's cucumber report and
// infraweave-lab run's result record, which names the capability profile
// and parallel job partition.
const (
	CucumberFile = "cucumber.json"
	ResultFile   = "result.json"
)

// What a failed feature did when it ran again on the base.
const (
	BaseFailed   = "failed"
	BasePassed   = "passed"
	BaseNotRerun = "not rerun"
)

// Why a feature that failed on the base too is not a confirmed miss.
const (
	// ReasonSetup is a feature whose every failure on one side came
	// before its gherkin feature scenarios' own steps ran: an outage on
	// the runner, not main.
	ReasonSetup = "failed in setup"
	// ReasonDifferent is a feature with no failing gherkin feature scenario
	// that failed in the same step of its own on both sides.
	ReasonDifferent = "failed differently on the base"
)

// Schema is the format of the misses file Output writes.
const Schema = 1

// ErrInput is returned for results or a base the report cannot read.
var ErrInput = errors.New("miss report")

// FailedScenario is a gherkin feature scenario that failed, and where it failed:
// the signature the pull request's failure and the base's are compared
// by.
type FailedScenario struct {
	// Name is the gherkin feature scenario's name.
	Name string `json:"name"`
	// Keyword, Text and Line are the gherkin feature scenario's first
	// failed or undefined step's, as the cucumber report gives them; Line is in the feature
	// file.
	Keyword string `json:"keyword"`
	Text    string `json:"text"`
	Line    int    `json:"line"`
	// Setup is true when the failure came before the
	// gherkin feature scenario's own steps ran: in a Before hook, which godog reports on
	// the first step, or in starting a dependency its tags name, which the
	// harness starts in the first step that uses it, a Background's step
	// or the gherkin feature scenario's own.
	Setup bool `json:"setup"`
}

// Failure is a feature that failed in a pull request's run.
type Failure struct {
	// Feature is the feature file, relative to test/acceptance.
	Feature string `json:"feature"`
	// CapabilityProfile, ParallelJobPartition and FIPS are how the failing
	// run ran it, from its result record: the capability profile's ID, the
	// parallel job partition when it ran one, and the FIPS mode. An empty
	// CapabilityProfile cannot run again.
	CapabilityProfile    string `json:"capabilityProfile"`
	ParallelJobPartition string `json:"parallelJobPartition,omitempty"`
	FIPS                 bool   `json:"fips"`
	// Sources are the result directories it failed in, such as
	// results-local-machine-product-feature-acceptance-core.
	Sources []string `json:"sources"`
	// FailedScenarios are its failing gherkin feature scenarios in the pull
	// request's run, in the order its reports give them.
	FailedScenarios []FailedScenario `json:"scenarios"`
	// Base is BaseFailed, BasePassed or BaseNotRerun.
	Base string `json:"base"`
	// Reason is ReasonSetup or ReasonDifferent for a feature that failed on
	// the base too but is not a confirmed miss, and empty otherwise.
	Reason string `json:"reason,omitempty"`
	// MergedIn is the number of the merged pull request whose own run
	// failed the feature the same way, and empty when none did. Main is
	// red, but the test selection selected the feature, so it is no miss.
	MergedIn string `json:"mergedIn,omitempty"`
}

// Miss is a confirmed selection miss: a feature that failed the same way
// on the pull request and on its base, so an earlier change broke it
// while no test selection selected it. It names how the pull request ran it, which
// the selector-miss issue reports.
type Miss struct {
	Feature              string `json:"feature"`
	CapabilityProfile    string `json:"capabilityProfile"`
	ParallelJobPartition string `json:"parallelJobPartition,omitempty"`
	FIPS                 bool   `json:"fips"`
}

// Output is the misses file: the confirmed misses of a run against Base.
type Output struct {
	Schema int    `json:"schema"`
	Base   string `json:"base"`
	Misses []Miss `json:"misses"`
}

// Report is a pull request's failed features, what each did on the base,
// and the confirmed misses among them.
type Report struct {
	Base     string    `json:"base"`
	Failures []Failure `json:"failures"`
	Misses   []Miss    `json:"misses"`
}

// Inputs are what Build reads.
type Inputs struct {
	// Results holds the pull request's results, BaseResults the reruns on
	// the base, each a directory per job.
	Results, BaseResults string
	// MergedResults holds the results of the pull requests that merged up
	// to the base, a directory per pull request number, each laid out as
	// Results; empty compares with none.
	MergedResults string
	// Base is the commit the reruns tested.
	Base string
}

// Rerun is one run the base needs: the failed features of a capability
// profile, and of its parallel job partition when it ran one, as the pull
// request ran them.
type Rerun struct {
	CapabilityProfile    string   `json:"capabilityProfile"`
	ParallelJobPartition string   `json:"parallelJobPartition,omitempty"`
	FIPS                 bool     `json:"fips"`
	Features             []string `json:"features"`
}

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Failed returns the features that failed in results, a directory per
// job: each source's cucumber reports give the features with a failed or
// undefined step and the signature of each failing
// gherkin feature scenario, and its result record the capability profile, parallel job partition and FIPS
// mode they ran in.
func Failed(results string) ([]Failure, error) {
	outcomes, err := read(results)
	if err != nil {
		return nil, err
	}
	failed := map[string]*Failure{}
	for _, o := range outcomes {
		for feature, run := range o.features {
			if run.passed {
				continue
			}
			f, seen := failed[feature]
			if !seen {
				f = &Failure{
					Feature: feature, CapabilityProfile: o.capabilityProfile, ParallelJobPartition: o.parallelJobPartition,
					FIPS: o.fips, Sources: []string{}, FailedScenarios: []FailedScenario{}, Base: BaseNotRerun,
				}
				failed[feature] = f
			}
			if f.CapabilityProfile == "" {
				f.CapabilityProfile, f.ParallelJobPartition = o.capabilityProfile, o.parallelJobPartition
			}
			f.Sources = append(f.Sources, o.source)
			f.FailedScenarios = append(f.FailedScenarios, run.scenarios...)
		}
	}
	out := make([]Failure, 0, len(failed))
	for _, name := range slices.Sorted(maps.Keys(failed)) {
		f := failed[name]
		slices.Sort(f.Sources)
		out = append(out, *f)
	}
	return out, nil
}

// Reruns groups the failures by the capability profile,
// parallel job partition and FIPS mode they ran in, for the runs on the base; a failure
// whose capability profile is unknown cannot run.
func Reruns(failures []Failure) []Rerun {
	out := []Rerun{}
	for _, f := range failures {
		if f.CapabilityProfile == "" {
			continue
		}
		i := slices.IndexFunc(out, func(r Rerun) bool {
			return r.CapabilityProfile == f.CapabilityProfile && r.ParallelJobPartition == f.ParallelJobPartition && r.FIPS == f.FIPS
		})
		if i < 0 {
			out = append(out, Rerun{CapabilityProfile: f.CapabilityProfile, ParallelJobPartition: f.ParallelJobPartition, FIPS: f.FIPS, Features: []string{}})
			i = len(out) - 1
		}
		out[i].Features = append(out[i].Features, f.Feature)
	}
	slices.SortFunc(out, func(a, b Rerun) int {
		return cmp.Or(strings.Compare(a.CapabilityProfile, b.CapabilityProfile), strings.Compare(a.ParallelJobPartition, b.ParallelJobPartition))
	})
	return out
}

// Build reads the pull request's failures and the base's reruns, and
// confirms as a miss each feature that failed the same way on both: in a
// gherkin feature scenario that failed on both sides in the same step of its own, the
// same keyword, text and line, and in neither side's setup. A feature
// that failed on the base too but not the same way keeps the reason in
// Reason and is no miss, and one that a merged pull request's own run
// failed the same way keeps its number in MergedIn and is no miss either.
func Build(in Inputs) (*Report, error) {
	if !commitPattern.MatchString(in.Base) {
		return nil, fmt.Errorf("%w: base %q is not a full commit hash", ErrInput, in.Base)
	}
	failures, err := Failed(in.Results)
	if err != nil {
		return nil, err
	}
	base, err := read(in.BaseResults)
	if err != nil {
		return nil, err
	}
	merged, err := readMerged(in.MergedResults)
	if err != nil {
		return nil, err
	}
	r := &Report{Base: in.Base, Failures: failures, Misses: []Miss{}}
	for i, f := range r.Failures {
		// A failure in any rerun outweighs a pass in another.
		var failedOnBase []FailedScenario
		for _, o := range base {
			res, ran := o.features[f.Feature]
			switch {
			case !ran:
			case !res.passed:
				r.Failures[i].Base = BaseFailed
				failedOnBase = append(failedOnBase, res.scenarios...)
			case r.Failures[i].Base == BaseNotRerun:
				r.Failures[i].Base = BasePassed
			}
		}
		if r.Failures[i].Base != BaseFailed {
			continue
		}
		if r.Failures[i].Reason = unconfirmed(f.FailedScenarios, failedOnBase); r.Failures[i].Reason != "" {
			continue
		}
		if r.Failures[i].MergedIn = mergedIn(merged, f.Feature, failedOnBase); r.Failures[i].MergedIn == "" {
			r.Misses = append(r.Misses, Miss{Feature: f.Feature, CapabilityProfile: f.CapabilityProfile, ParallelJobPartition: f.ParallelJobPartition, FIPS: f.FIPS})
		}
	}
	return r, nil
}

// mergedRun is the results of one merged pull request's run.
type mergedRun struct {
	number   string
	outcomes []outcome
}

// readMerged reads the directory of each merged pull request in dir, or
// nothing when dir is empty.
func readMerged(dir string) ([]mergedRun, error) {
	if dir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: merged results: %w", ErrInput, err)
	}
	var out []mergedRun
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		outcomes, err := read(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("pull request #%s: %w", e.Name(), err)
		}
		out = append(out, mergedRun{number: e.Name(), outcomes: outcomes})
	}
	return out, nil
}

// mergedIn is the number of a merged pull request whose own run failed
// feature as the base does, or empty when none did.
func mergedIn(merged []mergedRun, feature string, base []FailedScenario) string {
	for _, m := range merged {
		for _, o := range m.outcomes {
			if run, ran := o.features[feature]; ran && !run.passed && unconfirmed(run.scenarios, base) == "" {
				return m.number
			}
		}
	}
	return ""
}

// unconfirmed is why a feature that failed in the pull request's
// gherkin feature scenarios pr and the base's base is no miss, or empty
// when it is one.
// A side whose every failure came in setup reached none of the feature's
// own steps, so it says nothing of what main does.
func unconfirmed(pr, base []FailedScenario) string {
	ownStep := func(s FailedScenario) bool { return !s.Setup }
	if !slices.ContainsFunc(pr, ownStep) || !slices.ContainsFunc(base, ownStep) {
		return ReasonSetup
	}
	for _, s := range pr {
		if !s.Setup && slices.Contains(base, s) {
			return ""
		}
	}
	return ReasonDifferent
}

// Unconfirmed returns the features that failed on the base too but are no
// confirmed miss, each with its Reason.
func (r *Report) Unconfirmed() []Failure {
	out := []Failure{}
	for _, f := range r.Failures {
		if f.Reason != "" {
			out = append(out, f)
		}
	}
	return out
}

// Output returns the misses file of r.
func (r *Report) Output() Output {
	return Output{Schema: Schema, Base: r.Base, Misses: r.Misses}
}

// outcome is what one source's reports hold: each feature that ran, and
// the capability profile and parallel job partition its result record
// names.
type outcome struct {
	source               string
	capabilityProfile    string
	parallelJobPartition string
	fips                 bool
	features             map[string]*featureRun
}

// featureRun is how one feature ran in a source: whether it passed, and its
// failing gherkin feature scenarios when it did not.
type featureRun struct {
	passed    bool
	scenarios []FailedScenario
}

// read walks a results directory: each top-level directory is a source,
// whose cucumber reports and result record it reads wherever they lie.
func read(results string) ([]outcome, error) {
	by := map[string]*outcome{}
	err := filepath.WalkDir(results, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || (d.Name() != CucumberFile && d.Name() != ResultFile) {
			return err
		}
		rel, err := filepath.Rel(results, file)
		if err != nil {
			return err //nolint:wrapcheck // wrapped below with ErrInput
		}
		source, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		o, ok := by[source]
		if !ok {
			o = &outcome{source: source, features: map[string]*featureRun{}}
			by[source] = o
		}
		raw, err := os.ReadFile(file) //nolint:gosec // a result a job uploaded
		if err != nil {
			return err //nolint:wrapcheck // wrapped below with ErrInput
		}
		if d.Name() == ResultFile {
			var result struct {
				CapabilityProfile    string `json:"capabilityProfile"`
				ParallelJobPartition string `json:"parallelJobPartition"`
				FIPS                 bool   `json:"fips"`
			}
			if err := json.Unmarshal(raw, &result); err != nil {
				return fmt.Errorf("%s: %w", rel, err)
			}
			o.capabilityProfile, o.parallelJobPartition, o.fips = result.CapabilityProfile, result.ParallelJobPartition, result.FIPS
			return nil
		}
		if err := features(raw, o.features); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: results: %w", ErrInput, err)
	}
	out := make([]outcome, 0, len(by))
	for _, name := range slices.Sorted(maps.Keys(by)) {
		out = append(out, *by[name])
	}
	return out, nil
}

// beforeHook is the start of the error godog reports on a step when a
// Before hook failed ahead of it: godog runs a gherkin feature scenario's
// Before hooks
// with its first step and a step's with the step, and wraps their error
// in "before scenario hook failed: " or "before step hook failed: ".
var beforeHook = regexp.MustCompile(`^before (scenario|step) hook failed: `)

// dependencyRefused matches a dependency the acceptance harness starts for
// a gherkin feature scenario's tag, such as @postgres, failing because the Docker daemon
// refused its container, as when a registry refuses the runner's login or
// rate-limits its pulls. The harness prefixes each dependency's errors with
// its tag, and a step that runs the features nested carries the nested run's
// output, so the match may lie past the error's first line.
var dependencyRefused = regexp.MustCompile(`@[a-z][a-z0-9-]*: [^\n]*Error response from daemon`)

// setup reports whether a failed step's error came before the
// gherkin feature scenario's own steps: from a Before hook, or from a
// dependency that did not start.
func setup(message string) bool {
	return beforeHook.MatchString(message) || dependencyRefused.MatchString(message)
}

// cucumberStep is a step of a cucumber report's
// gherkin feature scenario. godog lists a Background's steps first among
// each gherkin feature scenario's own.
type cucumberStep struct {
	Keyword string `json:"keyword"`
	Name    string `json:"name"`
	Line    int    `json:"line"`
	Result  struct {
		Status       string `json:"status"`
		ErrorMessage string `json:"error_message"` //nolint:tagliatelle // the cucumber report's field name
	} `json:"result"`
}

// features adds each feature of a cucumber report to into, relative to
// test/acceptance: passed false when a step failed or is undefined, which
// a failure elsewhere in the report also keeps, with each failing
// gherkin feature scenario's signature.
func features(raw []byte, into map[string]*featureRun) error {
	var report []struct {
		URI      string `json:"uri"`
		Elements []struct {
			Name  string         `json:"name"`
			Steps []cucumberStep `json:"steps"`
		} `json:"elements"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return err //nolint:wrapcheck // the caller names the file
	}
	for _, f := range report {
		name := strings.TrimPrefix(path.Clean(f.URI), testselection.AcceptanceDir+"/")
		r, ok := into[name]
		if !ok {
			r = &featureRun{passed: true}
			into[name] = r
		}
		for _, e := range f.Elements {
			i := slices.IndexFunc(e.Steps, func(s cucumberStep) bool {
				return s.Result.Status == "failed" || s.Result.Status == "undefined"
			})
			if i < 0 {
				continue
			}
			s := e.Steps[i]
			r.passed = false
			r.scenarios = append(r.scenarios, FailedScenario{
				Name: e.Name, Keyword: strings.TrimSpace(s.Keyword), Text: s.Name, Line: s.Line, Setup: setup(s.Result.ErrorMessage),
			})
		}
	}
	return nil
}

// WriteMarkdown writes the report for a job summary: each failed feature,
// where it failed and what it did on the base, then each confirmed miss,
// which makes main red and is a bug the selector's code is to be fixed
// for, then each feature that failed on the base too but not the same
// way, with its reason.
func (r *Report) WriteMarkdown(w io.Writer) error {
	var b strings.Builder
	b.WriteString("### Miss report\n\n")
	if len(r.Failures) == 0 {
		b.WriteString("No feature failed.\n")
	} else {
		fmt.Fprintf(&b, "%d features failed; %d failed the same way on the base %s too, each a confirmed miss: main is red.\n\n",
			len(r.Failures), len(r.Misses), r.Base)
		b.WriteString("| Feature | Capability profile | Failed in | On the base |\n|---|---|---|---|\n")
		for _, f := range r.Failures {
			base := f.Base
			switch {
			case f.Reason != "":
				base = "failed, not confirmed: " + f.Reason
			case f.MergedIn != "":
				base = "failed, no miss: failed in #" + f.MergedIn + " before it merged"
			case base == BaseFailed:
				base = "**failed: a confirmed miss**"
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", f.Feature, cmp.Or(f.CapabilityProfile, "unknown"), strings.Join(f.Sources, ", "), base)
		}
	}
	for _, m := range r.Misses {
		fmt.Fprintf(&b, "\n`%s` fails on the base %s too, so main is red, and no test selection selected it for the change that broke it: "+
			"fix the selector so that change selects it.\n", m.Feature, r.Base)
	}
	if slices.ContainsFunc(r.Failures, func(f Failure) bool { return f.MergedIn != "" }) {
		b.WriteString("\n#### Merged while failing\n\n" +
			"Each of these fails on the base, so main is red, and it failed the same way in the run of a pull request that has merged. " +
			"The test selection selected it, so none is a miss, and none files an issue: fix main.\n\n")
		for _, f := range r.Failures {
			if f.MergedIn != "" {
				fmt.Fprintf(&b, "- `%s` (%s): failed in #%s before it merged.\n", f.Feature, cmp.Or(f.CapabilityProfile, "unknown"), f.MergedIn)
			}
		}
	}
	if unconfirmed := r.Unconfirmed(); len(unconfirmed) > 0 {
		b.WriteString("\n#### Not confirmed\n\n" +
			"Each of these failed on the base too, but not the same way: a miss fails in the same gherkin feature scenario and the same step " +
			"on both sides, a step of the feature's own that ran past setup. None is a miss, and none files an issue.\n\n")
		for _, f := range unconfirmed {
			fmt.Fprintf(&b, "- `%s` (%s): not confirmed: %s.\n", f.Feature, cmp.Or(f.CapabilityProfile, "unknown"), f.Reason)
		}
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the report: %w", err)
	}
	return nil
}
