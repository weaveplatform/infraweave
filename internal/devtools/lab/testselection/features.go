package testselection

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	gherkin "github.com/cucumber/gherkin/go/v42"
	messages "github.com/cucumber/messages/go/v34"
	tagexpressions "github.com/cucumber/tag-expressions/go/v6"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// AcceptanceDir is the directory, relative to the repository, that a
// capability profile's gherkin feature path is relative to.
const AcceptanceDir = "test/acceptance"

// errFeatures is returned for a feature file that does not parse or a
// gherkin feature scenario no parallel job partition or capability profile
// tag group places.
var errFeatures = errors.New("features")

// feature is one feature file and where each of its
// gherkin feature scenarios is placed.
type feature struct {
	// path is relative to AcceptanceDir: features/<area>/<topic>.feature.
	path      string
	scenarios []scenario
}

type scenario struct {
	tags      []string
	partition string
}

// readFeatures parses every .feature file under AcceptanceDir/features in
// root and places each gherkin feature scenario.
func readFeatures(root string, p *capabilityprofile.Placement) ([]feature, error) {
	base := filepath.Join(root, filepath.FromSlash(AcceptanceDir))
	var out []feature
	err := filepath.WalkDir(filepath.Join(base, "features"), func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(file, ".feature") {
			return nil
		}
		rel, err := filepath.Rel(base, file)
		if err != nil {
			return fmt.Errorf("place %s: %w", file, err)
		}
		f, err := parseFeature(file, filepath.ToSlash(rel), p)
		if err != nil {
			return err
		}
		out = append(out, f)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errFeatures, err)
	}
	return out, nil
}

func parseFeature(file, rel string, p *capabilityprofile.Placement) (feature, error) {
	f := feature{path: rel}
	r, err := os.Open(file)
	if err != nil {
		return f, fmt.Errorf("read %s: %w", rel, err)
	}
	defer func() { _ = r.Close() }()
	doc, err := gherkin.ParseGherkinDocument(r, (&messages.Incrementing{}).NewId)
	if err != nil {
		return f, fmt.Errorf("%s: %w", rel, err)
	}
	for _, pk := range gherkin.Pickles(*doc, rel, (&messages.Incrementing{}).NewId) {
		s := scenario{}
		for _, t := range pk.Tags {
			s.tags = append(s.tags, t.Name)
		}
		if s.partition, err = p.Place(s.tags); err != nil {
			return f, fmt.Errorf("%s: %s: %w", rel, pk.Name, err)
		}
		f.scenarios = append(f.scenarios, s)
	}
	return f, nil
}

// pullRequestPartitions are the pull-request parallel job partitions the
// feature's gherkin feature scenarios run in, in placement order.
func (f feature) pullRequestPartitions(p *capabilityprofile.Placement) []string {
	var out []string
	for _, q := range p.ParallelJobPartitions {
		if slices.ContainsFunc(f.scenarios, func(s scenario) bool { return s.partition == q.Name }) {
			out = append(out, q.Name)
		}
	}
	return out
}

// runs reports whether the definition s runs one of the feature's
// gherkin feature scenarios: one under its feature path, in its reserved
// group (or, with none or placed in the parallel job partitions, in a
// pull-request parallel job partition, as a run of none excludes the
// reserved groups), that its tag expression accepts.
func (f feature) runs(s capabilityprofile.Definition, p *capabilityprofile.Placement) (bool, error) {
	if f.path != s.GherkinFeaturePath && !strings.HasPrefix(f.path, s.GherkinFeaturePath+"/") {
		return false, nil
	}
	var expr tagexpressions.Evaluatable
	if s.GherkinTagExpression != "" {
		e, err := tagexpressions.Parse(s.GherkinTagExpression)
		if err != nil {
			return false, fmt.Errorf("%w: capability profile %s tags %q: %w", errFeatures, s.ID(), s.GherkinTagExpression, err)
		}
		expr = e
	}
	for _, sc := range f.scenarios {
		in := sc.partition == s.GherkinPlacement
		if s.GherkinPlacement == "" || s.GherkinPlacement == capabilityprofile.PlacementParallelJobPartitions {
			in = slices.ContainsFunc(p.ParallelJobPartitions, func(q capabilityprofile.PlacementGroup) bool { return q.Name == sc.partition })
		}
		if in && (expr == nil || expr.Evaluate(sc.tags)) {
			return true, nil
		}
	}
	return false, nil
}

// repoPath is the feature's path relative to the repository.
func (f feature) repoPath() string { return path.Join(AcceptanceDir, f.path) }

// Features are a checkout's parsed feature files, each
// gherkin feature scenario placed as the test selection places it.
type Features struct {
	files     []feature
	placement *capabilityprofile.Placement
}

// ReadFeatures parses every feature file under AcceptanceDir/features of
// the checkout at root and places its gherkin feature scenarios by p.
func ReadFeatures(root string, p *capabilityprofile.Placement) (*Features, error) {
	files, err := readFeatures(root, p)
	if err != nil {
		return nil, err
	}
	return &Features{files: files, placement: p}, nil
}

// RunBy returns the repository paths of the feature files of which d runs
// a gherkin feature scenario, in the order they were read.
func (f *Features) RunBy(d capabilityprofile.Definition) ([]string, error) {
	var out []string
	for _, file := range f.files {
		runs, err := file.runs(d, f.placement)
		if err != nil {
			return nil, err
		}
		if runs {
			out = append(out, file.repoPath())
		}
	}
	return out, nil
}
