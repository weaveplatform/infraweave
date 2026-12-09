package featuremap

import (
	"bufio"
	"bytes"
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
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
)

// The layout a recorded run leaves below its coverage directory. These are
// test/acceptance/internal/harness's FeatureCoverDir, SharedCoverDir and
// FeatureStepsFile.
const (
	FeatureCoverDir  = "by-feature"
	SharedCoverDir   = "by-feature-shared"
	FeatureStepsFile = "feature-steps.json"
)

// EnvFeatureCoverage is the harness's variable that records each
// feature's coverage apart.
const EnvFeatureCoverage = "INFRAWEAVE_ACCEPT_FEATURE_COVERAGE"

// ErrRecord is returned for a recorded run whose map cannot be written.
var ErrRecord = errors.New("feature map")

// covdataBound bounds each go tool covdata call.
const covdataBound = 10 * time.Minute

// Recorder runs go tool covdata over a recorded run's coverage.
type Recorder struct {
	Commands command.Runner
	// Go is the go executable.
	Go string
	// Dir is where go runs: the repository.
	Dir string
}

// Record writes the map of the recorded run whose coverage is in cover,
// at commit, to file, and removes FeatureStepsFile, which the map holds.
// The per-feature directories stay: the coverage baseline keeps one entry
// per feature, and make cover reads every GOCOVERDIR below cover.
func (r Recorder) Record(ctx context.Context, cover, commit, file string) (*selection.Features, error) {
	m, err := r.Map(ctx, cover, commit)
	if err != nil {
		return nil, err
	}
	if err := Write(file, m); err != nil {
		return nil, err
	}
	if err := os.Remove(filepath.Join(cover, FeatureStepsFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	return m, nil
}

// Map reads the recorded run in cover: each feature's covered packages,
// with the shared processes' credited to every feature, and the step
// packages FeatureStepsFile records for it.
func (r Recorder) Map(ctx context.Context, cover, commit string) (*selection.Features, error) {
	steps := map[string][]string{}
	raw, err := os.ReadFile(filepath.Join(cover, FeatureStepsFile)) //nolint:gosec // the run's own coverage directory
	if err != nil {
		return nil, fmt.Errorf("%w: the recorded run's steps: %w", ErrRecord, err)
	}
	if err := json.Unmarshal(raw, &steps); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrRecord, FeatureStepsFile, err)
	}
	dirs, err := FeatureDirs(filepath.Join(cover, FeatureCoverDir))
	if err != nil {
		return nil, err
	}
	shared, err := r.Covered(ctx, filepath.Join(cover, SharedCoverDir))
	if err != nil {
		return nil, err
	}
	m := &selection.Features{Schema: selection.Schema, Commit: commit, Features: map[string]selection.Feature{}}
	for _, name := range slices.Sorted(maps.Keys(steps)) {
		m.Features[name] = selection.Feature{Packages: slices.Clone(shared), Steps: slices.Sorted(slices.Values(steps[name])), Commit: commit}
	}
	for _, name := range slices.Sorted(maps.Keys(dirs)) {
		covered, err := r.Covered(ctx, dirs[name])
		if err != nil {
			return nil, err
		}
		f := m.Features[name]
		f.Packages, f.Commit = union(shared, covered), commit
		if f.Steps == nil {
			f.Steps = []string{}
		}
		m.Features[name] = f
	}
	if err := check(m); err != nil {
		return nil, err
	}
	return m, nil
}

// RecordCapabilityProfile writes the map of suite's recorded run, whose coverage is in
// cover, at commit, to file: the suite's entry alone, covering every
// package that ran in any GOCOVERDIR below cover. A run against a
// deployment records this way, as its servers' coverage has no feature.
func (r Recorder) RecordCapabilityProfile(ctx context.Context, cover, suite, commit, file string) (*selection.Features, error) {
	dirs, err := CoverDirs(cover)
	if err != nil {
		return nil, err
	}
	covered, err := r.covered(ctx, dirs)
	if err != nil {
		return nil, err
	}
	if len(covered) == 0 {
		return nil, fmt.Errorf("%w: suite %s covered no package in %s", ErrRecord, suite, cover)
	}
	m := &selection.Features{
		Schema: selection.Schema, Commit: commit, Features: map[string]selection.Feature{},
		CapabilityProfiles: map[string]selection.CapabilityProfile{suite: {Packages: covered, Commit: commit}},
	}
	if err := Write(file, m); err != nil {
		return nil, err
	}
	return m, nil
}

// CoverDirs are the directories at or below root that hold coverage, in
// walk order.
func CoverDirs(root string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(dir string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		ok, err := hasCoverage(dir)
		if ok {
			out = append(out, dir)
		}
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: the suite's coverage: %w", ErrRecord, err)
	}
	return out, nil
}

// FeatureDirs are the per-feature directories below root, by the feature
// path each stands for: a directory whose name ends in .feature.
func FeatureDirs(root string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(root, func(dir string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() || !strings.HasSuffix(d.Name(), ".feature") {
			return nil
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return err //nolint:wrapcheck // wrapped below
		}
		out[filepath.ToSlash(rel)] = dir
		return filepath.SkipDir
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: the per-feature coverage: %w", ErrRecord, err)
	}
	return out, nil
}

// hasCoverage reports whether dir holds a coverage meta-data file, which
// every process that wrote coverage there leaves.
func hasCoverage(dir string) (bool, error) {
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	if !info.IsDir() {
		return false, fmt.Errorf("%w: %s is not a directory", ErrRecord, dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	return slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return strings.HasPrefix(e.Name(), "covmeta.") }), nil
}

// Covered are the packages with a statement that ran in the coverage of
// dir, sorted. go tool covdata pkglist would list every package the
// binaries were built to cover, run or not, so the counters are read
// through textfmt instead.
func (r Recorder) Covered(ctx context.Context, dir string) ([]string, error) {
	ok, err := hasCoverage(dir)
	if err != nil || !ok {
		return []string{}, err
	}
	return r.covered(ctx, []string{dir})
}

// covered are the packages with a statement that ran in the coverage of
// dirs, each of which holds coverage, read through one textfmt.
func (r Recorder) covered(ctx context.Context, dirs []string) ([]string, error) {
	if len(dirs) == 0 {
		return []string{}, nil
	}
	in := strings.Join(dirs, ",")
	tmp, err := os.MkdirTemp("", "infraweave-featuremap-")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	file := filepath.Join(tmp, "profile.txt")
	var stderr bytes.Buffer
	if err := command.Run(ctx, r.Commands, command.Spec{
		Path: r.Go, Args: []string{"tool", "covdata", "textfmt", "-i=" + in, "-o=" + file},
		Dir: r.Dir, Env: append(os.Environ(), "GOWORK=off"), Stderr: &stderr, Bound: covdataBound,
	}); err != nil {
		return nil, fmt.Errorf("%w: go tool covdata textfmt -i=%s: %w: %s", ErrRecord, in, err, strings.TrimSpace(stderr.String()))
	}
	profile, err := os.Open(file) //nolint:gosec // the profile covdata just wrote
	if err != nil {
		return nil, fmt.Errorf("%w: the coverage profile: %w", ErrRecord, err)
	}
	defer func() { _ = profile.Close() }()
	return ranPackages(profile)
}

// ranPackages reads a text coverage profile and returns the packages of
// the blocks whose count is above zero.
func ranPackages(profile io.Reader) ([]string, error) {
	ran := map[string]bool{}
	lines := bufio.NewScanner(profile)
	lines.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for lines.Scan() {
		line := lines.Text()
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		// file.go:line.col,line.col statements count
		fields := strings.Fields(line)
		colon := -1
		if len(fields) == 3 {
			colon = strings.LastIndex(fields[0], ":")
		}
		if colon < 0 {
			return nil, fmt.Errorf("%w: a coverage profile line %q is not file:range statements count", ErrRecord, line)
		}
		if fields[2] != "0" {
			ran[path.Dir(fields[0][:colon])] = true
		}
	}
	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("%w: the coverage profile: %w", ErrRecord, err)
	}
	return slices.Sorted(maps.Keys(ran)), nil
}

// Join joins the maps of several partitions' and suites' runs at one
// commit: a feature whose scenarios run in several partitions covers what
// each run recorded, and so does a suite. A feature or suite that covers
// no package is refused: the plan would select a feature only when its
// own file or steps change, and a suite only by its file, roots and
// platform.
func Join(parts ...*selection.Features) (*selection.Features, error) {
	if len(parts) == 0 {
		return nil, fmt.Errorf("%w: no map to join", ErrRecord)
	}
	out := &selection.Features{
		Schema:             selection.Schema,
		Commit:             parts[0].Commit,
		Features:           map[string]selection.Feature{},
		CapabilityProfiles: map[string]selection.CapabilityProfile{},
	}
	for _, p := range parts {
		if p.Commit != out.Commit {
			return nil, fmt.Errorf("%w: the maps record commits %s and %s", ErrRecord, out.Commit, p.Commit)
		}
		for name, f := range p.Features {
			had := out.Features[name]
			out.Features[name] = selection.Feature{
				Packages: union(had.Packages, f.Packages), Steps: union(had.Steps, f.Steps),
				Commit: cmp.Or(f.Commit, p.Commit), Paths: unionPaths(had.Paths, f.Paths),
			}
		}
		for name, st := range p.CapabilityProfiles {
			out.CapabilityProfiles[name] = selection.CapabilityProfile{Packages: union(out.CapabilityProfiles[name].Packages, st.Packages), Commit: cmp.Or(st.Commit, p.Commit)}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(out.Features)) {
		if len(out.Features[name].Packages) == 0 {
			return nil, fmt.Errorf("%w: %s covers no package in any map", ErrRecord, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(out.CapabilityProfiles)) {
		if len(out.CapabilityProfiles[name].Packages) == 0 {
			return nil, fmt.Errorf("%w: suite %s covers no package in any map", ErrRecord, name)
		}
	}
	if err := check(out); err != nil {
		return nil, err
	}
	return out, nil
}

// Rebase joins run, the map a pull request's run recorded, with base, the
// map main published that the run's plan read: a feature or suite the run
// recorded takes the run's entry, a feature keeping the paths confirmed
// misses added to the base's; one the run skipped keeps the base's entry,
// commit and all; and only the feature files present, relative to
// test/acceptance, and the suites present keep an entry, so a deleted
// feature or suite drops out and a nested fixture's recording never
// joins. A nil list keeps every entry of its kind.
func Rebase(run, base *selection.Features, present, suites []string) *selection.Features {
	out := &selection.Features{Schema: selection.Schema, Commit: run.Commit, Features: map[string]selection.Feature{}, CapabilityProfiles: map[string]selection.CapabilityProfile{}}
	for _, m := range []*selection.Features{base, run} {
		for name, st := range m.CapabilityProfiles {
			if suites == nil || slices.Contains(suites, name) {
				out.CapabilityProfiles[name] = st
			}
		}
	}
	kept := func(name string) bool { return present == nil || slices.Contains(present, name) }
	for name, f := range base.Features {
		if kept(name) {
			out.Features[name] = f
		}
	}
	for name, f := range run.Features {
		if !kept(name) {
			continue
		}
		f.Paths = unionPaths(base.Features[name].Paths, f.Paths)
		out.Features[name] = f
	}
	return out
}

// AddPaths joins paths into the entry of feature, as a confirmed miss
// does, and reports whether m holds the feature. Adding paths an entry
// already has changes nothing.
func AddPaths(m *selection.Features, feature string, paths []string) bool {
	f, ok := m.Features[feature]
	if !ok {
		return false
	}
	f.Paths = unionPaths(f.Paths, paths)
	m.Features[feature] = f
	return true
}

func union(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(append([]string{}, out...))
}

// unionPaths is union, leaving no paths as none, so a feature without
// missed paths writes no "paths" key.
func unionPaths(a, b []string) []string {
	if len(a)+len(b) == 0 {
		return nil
	}
	return union(a, b)
}

// check holds m to what the plan reads: a commit, clean relative
// .feature paths and suite names.
func check(m *selection.Features) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRecord, err)
	}
	if _, err := selection.ParseFeatures(raw); err != nil {
		return fmt.Errorf("%w: %w", ErrRecord, err)
	}
	return nil
}

// Write writes m to file as indented JSON, readable by its owner alone; a
// feature or suite without a commit is written with the map's.
func Write(file string, m *selection.Features) error {
	for name, f := range m.Features {
		if f.Commit == "" {
			f.Commit = m.Commit
			m.Features[name] = f
		}
	}
	for name, st := range m.CapabilityProfiles {
		if st.Commit == "" {
			st.Commit = m.Commit
			m.CapabilityProfiles[name] = st
		}
	}
	if err := check(m); err != nil {
		return err
	}
	raw, err := evidence.MarshalJSON(m)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRecord, err)
	}
	if err := evidence.WritePrivate(file, raw); err != nil {
		return fmt.Errorf("%w: %w", ErrRecord, err)
	}
	return nil
}

// Read reads and validates the map in file.
func Read(file string) (*selection.Features, error) {
	raw, err := os.ReadFile(file) //nolint:gosec // a map the caller names
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	m, err := selection.ParseFeatures(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return m, nil
}
