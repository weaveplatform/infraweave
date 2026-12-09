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

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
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

// Schema is the format of the misses file Output writes.
const Schema = 2

// ErrInput is returned for results or a base the report cannot read.
var ErrInput = errors.New("miss report")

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
	// Base is BaseFailed, BasePassed or BaseNotRerun.
	Base string `json:"base"`
}

// Miss is a confirmed selection miss: a feature that failed on the pull
// request and on its base, so an earlier change broke it while no plan
// selected it. It names how the pull request ran it, which the
// selector-miss issue reports.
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
// undefined step, and its result record the capability profile, parallel
// job partition and FIPS mode they ran in.
func Failed(results string) ([]Failure, error) {
	outcomes, err := read(results)
	if err != nil {
		return nil, err
	}
	failed := map[string]*Failure{}
	for _, o := range outcomes {
		for feature, ok := range o.features {
			if ok {
				continue
			}
			f, seen := failed[feature]
			if !seen {
				f = &Failure{
					Feature: feature, CapabilityProfile: o.capabilityProfile, ParallelJobPartition: o.parallelJobPartition,
					FIPS: o.fips, Sources: []string{}, Base: BaseNotRerun,
				}
				failed[feature] = f
			}
			if f.CapabilityProfile == "" {
				f.CapabilityProfile, f.ParallelJobPartition = o.capabilityProfile, o.parallelJobPartition
			}
			f.Sources = append(f.Sources, o.source)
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

// Reruns groups the failures by the capability profile, parallel job
// partition and FIPS mode they ran in, for the runs on the base; a failure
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
// confirms as a miss each feature that failed on both.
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
	r := &Report{Base: in.Base, Failures: failures, Misses: []Miss{}}
	for i, f := range r.Failures {
		// A failure in any rerun outweighs a pass in another.
		for _, o := range base {
			passed, ran := o.features[f.Feature]
			switch {
			case !ran:
			case !passed:
				r.Failures[i].Base = BaseFailed
			case r.Failures[i].Base == BaseNotRerun:
				r.Failures[i].Base = BasePassed
			}
		}
		if r.Failures[i].Base == BaseFailed {
			r.Misses = append(r.Misses, Miss{Feature: f.Feature, CapabilityProfile: f.CapabilityProfile, ParallelJobPartition: f.ParallelJobPartition, FIPS: f.FIPS})
		}
	}
	return r, nil
}

// Output returns the misses file of r.
func (r *Report) Output() Output {
	return Output{Schema: Schema, Base: r.Base, Misses: r.Misses}
}

// outcome is what one source's reports hold: each feature that ran, true
// when it passed, and the capability profile and parallel job partition
// its result record names.
type outcome struct {
	source               string
	capabilityProfile    string
	parallelJobPartition string
	fips                 bool
	features             map[string]bool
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
			o = &outcome{source: source, features: map[string]bool{}}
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

// features adds each feature of a cucumber report to into, relative to
// test/acceptance: false when a step failed or is undefined, which a
// failure elsewhere in the report also keeps.
func features(raw []byte, into map[string]bool) error {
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
		return err //nolint:wrapcheck // the caller names the file
	}
	for _, f := range report {
		passed := true
		for _, e := range f.Elements {
			for _, s := range e.Steps {
				passed = passed && s.Result.Status != "failed" && s.Result.Status != "undefined"
			}
		}
		name := strings.TrimPrefix(path.Clean(f.URI), plan.AcceptanceDir+"/")
		if had, ok := into[name]; ok {
			passed = passed && had
		}
		into[name] = passed
	}
	return nil
}

// WriteMarkdown writes the report for a job summary: each failed feature,
// where it failed and what it did on the base, then each confirmed miss,
// which makes main red and is a bug the selector's code is to be fixed
// for.
func (r *Report) WriteMarkdown(w io.Writer) error {
	var b strings.Builder
	b.WriteString("### Miss report\n\n")
	if len(r.Failures) == 0 {
		b.WriteString("No feature failed.\n")
	} else {
		fmt.Fprintf(&b, "%d features failed; %d failed on the base %s too, each a confirmed miss: main is red.\n\n",
			len(r.Failures), len(r.Misses), r.Base)
		b.WriteString("| Feature | Capability profile | Failed in | On the base |\n|---|---|---|---|\n")
		for _, f := range r.Failures {
			base := f.Base
			if base == BaseFailed {
				base = "**failed: a confirmed miss**"
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", f.Feature, cmp.Or(f.CapabilityProfile, "unknown"), strings.Join(f.Sources, ", "), base)
		}
	}
	for _, m := range r.Misses {
		fmt.Fprintf(&b, "\n`%s` fails on the base %s too, so main is red, and no plan selected it for the change that broke it: "+
			"fix the selector so that change selects it.\n", m.Feature, r.Base)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the report: %w", err)
	}
	return nil
}
