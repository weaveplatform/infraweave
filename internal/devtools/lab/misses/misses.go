package misses

import (
	"cmp"
	"context"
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
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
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
const Schema = 1

// ErrInput is returned for results, maps or a misses file the report
// cannot read.
var ErrInput = errors.New("miss report")

// Git runs git with args in the repository and returns its standard
// output.
type Git func(ctx context.Context, args ...string) (string, error)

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
// request and on its base, so an earlier change broke it unselected.
type Miss struct {
	Feature string `json:"feature"`
	// Recorded is the commit whose run recorded the feature's entry in
	// main's maps, its last pass, or empty when the maps hold none.
	Recorded string `json:"recorded"`
	// Paths are the paths changed between Recorded and the base, among
	// them the change that broke the feature.
	Paths []string `json:"paths"`
	// Note says why Paths is empty.
	Note string `json:"note,omitempty"`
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
	// Maps holds main's features.json, which the pull request's plan read;
	// empty when the plan found no maps.
	Maps string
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
// confirms as a miss each feature that failed on both. A miss's paths are
// those changed between the feature's recorded commit in main's maps and
// the base, through git; a feature main's maps lack, or a diff git cannot
// make, leaves them empty with a note.
func Build(ctx context.Context, git Git, in Inputs) (*Report, error) {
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
	var features map[string]selection.Feature
	if in.Maps != "" {
		raw, err := os.ReadFile(filepath.Join(in.Maps, selection.FeaturesFile)) //nolint:gosec // the maps the caller names
		if err != nil {
			return nil, fmt.Errorf("%w: main's maps: %w", ErrInput, err)
		}
		m, err := selection.ParseFeatures(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: main's maps: %w", ErrInput, err)
		}
		features = m.Features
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
			r.Misses = append(r.Misses, miss(ctx, git, f.Feature, features, in.Base))
		}
	}
	return r, nil
}

// miss confirms feature, with the paths changed since its last pass.
func miss(ctx context.Context, git Git, feature string, features map[string]selection.Feature, base string) Miss {
	m := Miss{Feature: feature, Paths: []string{}}
	entry, ok := features[feature]
	if !ok {
		m.Note = "main's maps hold no entry for it, so nothing records its last pass"
		return m
	}
	m.Recorded = entry.Commit
	out, err := git(ctx, "diff", "--no-renames", "--name-only", "-z", entry.Commit, base)
	if err != nil {
		m.Note = fmt.Sprintf("git cannot compare %s with the base: %v", entry.Commit, err)
		return m
	}
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			m.Paths = append(m.Paths, p)
		}
	}
	slices.Sort(m.Paths)
	if len(m.Paths) == 0 {
		m.Note = "no path changed since its last pass"
	}
	return m
}

// Output returns the misses file of r.
func (r *Report) Output() Output {
	return Output{Schema: Schema, Base: r.Base, Misses: r.Misses}
}

// ReadOutput reads and checks a misses file: its schema, a full base
// commit, and each miss's clean relative feature and paths.
func ReadOutput(file string) (*Output, error) {
	raw, err := os.ReadFile(file) //nolint:gosec // a misses file the caller names
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInput, err)
	}
	var o Output
	if err := json.Unmarshal(raw, &o); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInput, file, err)
	}
	if o.Schema != Schema {
		return nil, fmt.Errorf("%w: %s has schema %d; this reader decodes %d", ErrInput, file, o.Schema, Schema)
	}
	if !commitPattern.MatchString(o.Base) {
		return nil, fmt.Errorf("%w: %s base %q is not a full commit hash", ErrInput, file, o.Base)
	}
	for _, m := range o.Misses {
		for _, p := range append([]string{m.Feature}, m.Paths...) {
			if !clean(p) {
				return nil, fmt.Errorf("%w: %s path %q is not clean and relative", ErrInput, file, p)
			}
		}
	}
	return &o, nil
}

func clean(p string) bool {
	return p != "" && p != "." && path.Clean(p) == p && !path.IsAbs(p) && !strings.HasPrefix(p, "../") && p != ".." &&
		!strings.Contains(p, "\\")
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
// where it failed and what it did on the base, then each confirmed miss
// with the paths that join its entry.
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
	const shown = 20
	for _, m := range r.Misses {
		fmt.Fprintf(&b, "\n`%s`", m.Feature)
		if m.Note != "" {
			fmt.Fprintf(&b, ": %s.\n", m.Note)
			continue
		}
		fmt.Fprintf(&b, ", last passed at %s: %d paths changed since, which join its entry in the next maps main publishes:", m.Recorded, len(m.Paths))
		for _, p := range m.Paths[:min(len(m.Paths), shown)] {
			fmt.Fprintf(&b, " `%s`", p)
		}
		if len(m.Paths) > shown {
			fmt.Fprintf(&b, " and %d more", len(m.Paths)-shown)
		}
		b.WriteString(".\n")
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the report: %w", err)
	}
	return nil
}
