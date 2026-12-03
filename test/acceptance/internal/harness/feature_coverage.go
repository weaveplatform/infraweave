package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/cucumber/godog"
	"github.com/cucumber/godog/formatters"
	messages "github.com/cucumber/messages/go/v34"
)

// EnvFeatureCoverage set to 1 records each feature's coverage apart: every
// subprocess a scenario starts writes to its feature's directory under
// FeatureCoverDir, and every subprocess several features share to
// SharedCoverDir, both below the suite's coverage directory.
const EnvFeatureCoverage = "INFRAWEAVE_ACCEPT_FEATURE_COVERAGE"

// The layout of a recorded run below the suite's coverage directory. These
// are internal/devtools/lab/featuremap's names.
const (
	// FeatureCoverDir holds one GOCOVERDIR per feature, at the feature's
	// path relative to test/acceptance.
	FeatureCoverDir = "by-feature"
	// SharedCoverDir is the GOCOVERDIR of the processes several features
	// share, such as the template database's migration; every feature of
	// the run is credited with it.
	SharedCoverDir = "by-feature-shared"
	// FeatureStepsFile maps each feature that ran to the packages of the
	// step definitions its steps matched.
	FeatureStepsFile = "feature-steps.json"
)

// featureStepsFormat is the godog formatter that writes FeatureStepsFile.
const featureStepsFormat = "infraweave-feature-steps"

// ErrFeaturePath is returned for a feature whose path cannot name a
// directory below the coverage directory.
var ErrFeaturePath = errors.New("feature path")

func init() {
	godog.Format(featureStepsFormat, "the step definition packages each feature's steps matched, as JSON",
		func(_ string, out io.Writer) formatters.Formatter { return newFeatureSteps(out) })
}

// recordFeatures reports whether EnvFeatureCoverage asks for a recorded run.
func recordFeatures() bool { return os.Getenv(EnvFeatureCoverage) == "1" }

// FeatureCover is the GOCOVERDIR of the feature at uri, relative to
// test/acceptance, below the coverage directory cover. It creates the
// directory, as a process given a missing GOCOVERDIR writes no coverage.
func FeatureCover(cover, uri string) (string, error) {
	uri = filepath.ToSlash(uri)
	if uri == "" || path.IsAbs(uri) || path.Clean(uri) != uri || uri == ".." || strings.HasPrefix(uri, "../") {
		return "", fmt.Errorf("%w: %q is not a clean relative path", ErrFeaturePath, uri)
	}
	dir := filepath.Join(cover, FeatureCoverDir, filepath.FromSlash(uri))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("feature coverage directory: %w", err)
	}
	return dir, nil
}

// sharedCover is the GOCOVERDIR of the processes the suite starts for
// several features: the coverage directory itself, or on a recorded run
// SharedCoverDir below it.
func (s *Suite) sharedCover() (string, error) {
	if !s.recordFeatures {
		return s.CoverDir, nil
	}
	dir := filepath.Join(s.CoverDir, SharedCoverDir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("shared coverage directory: %w", err)
	}
	return dir, nil
}

// scenarioCover is the GOCOVERDIR of a scenario of the feature at uri.
func (s *Suite) scenarioCover(uri string) (string, error) {
	if !s.recordFeatures {
		return s.CoverDir, nil
	}
	return FeatureCover(s.CoverDir, uri)
}

// featureSteps is the formatter behind featureStepsFormat. godog calls it
// from every concurrent scenario, so it locks.
type featureSteps struct {
	out io.Writer
	mu  sync.Mutex
	// steps are the step definition packages by feature path.
	steps map[string]map[string]bool
}

func newFeatureSteps(out io.Writer) *featureSteps {
	return &featureSteps{out: out, steps: map[string]map[string]bool{}}
}

// StepPackage is the import path of the package that declares handler,
// a function or method value: the part of its symbol name up to the first
// dot after the last slash.
func StepPackage(handler any) string {
	v := reflect.ValueOf(handler)
	if v.Kind() != reflect.Func || v.IsNil() {
		return ""
	}
	fn := runtime.FuncForPC(v.Pointer())
	if fn == nil {
		return ""
	}
	name := fn.Name()
	slash := strings.LastIndex(name, "/")
	if dot := strings.Index(name[slash+1:], "."); dot >= 0 {
		return name[:slash+1+dot]
	}
	return name
}

// Defined is called for every step godog matches, before it runs, so a
// step skipped after an earlier failure still counts as used.
func (f *featureSteps) Defined(p *messages.Pickle, _ *messages.PickleStep, def *formatters.StepDefinition) {
	if def == nil {
		return
	}
	pkg := StepPackage(def.Handler)
	if pkg == "" {
		return
	}
	uri := filepath.ToSlash(p.Uri)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.steps[uri] == nil {
		f.steps[uri] = map[string]bool{}
	}
	f.steps[uri][pkg] = true
}

// Summary writes the feature paths and their sorted step packages.
func (f *featureSteps) Summary() {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[string][]string, len(f.steps))
	for uri, pkgs := range f.steps {
		out[uri] = slices.Sorted(maps.Keys(pkgs))
	}
	enc := json.NewEncoder(f.out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		// godog gives a formatter no way to fail the run; the lab's map
		// step then fails on the missing or truncated file.
		fmt.Fprintf(os.Stderr, "acceptance: write %s: %v\n", FeatureStepsFile, err)
	}
}

func (*featureSteps) TestRunStarted()                                   {}
func (*featureSteps) Feature(*messages.GherkinDocument, string, []byte) {}
func (*featureSteps) Pickle(*messages.Pickle)                           {}
func (*featureSteps) Passed(*messages.Pickle, *messages.PickleStep, *formatters.StepDefinition) {
}

func (*featureSteps) Skipped(*messages.Pickle, *messages.PickleStep, *formatters.StepDefinition) {
}

func (*featureSteps) Undefined(*messages.Pickle, *messages.PickleStep, *formatters.StepDefinition) {
}

func (*featureSteps) Pending(*messages.Pickle, *messages.PickleStep, *formatters.StepDefinition) {
}

func (*featureSteps) Failed(*messages.Pickle, *messages.PickleStep, *formatters.StepDefinition, error) {
}

func (*featureSteps) Ambiguous(*messages.Pickle, *messages.PickleStep, *formatters.StepDefinition, error) {
}
