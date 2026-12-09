package plan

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

// AcceptanceDir is the directory, relative to the repository, that a suite
// file's features and the feature map's paths are relative to.
const AcceptanceDir = "test/acceptance"

// errFeatures is returned for a feature file that does not parse or a
// scenario no partition places.
var errFeatures = errors.New("features")

// feature is one feature file and the partition of each of its scenarios.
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
// root and places each scenario.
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

// pullRequestPartitions are the pull request partitions the feature's
// scenarios run in, in placement order.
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
// scenarios: one under its feature path, in its reserved group (or, with
// none or placed in the parallel job partitions, in a pull request
// partition, as a run of none excludes the reserved groups), that its tag
// expression accepts.
func (f feature) runs(s capabilityprofile.Definition, p *capabilityprofile.Placement) (bool, error) {
	if f.path != s.GherkinFeaturePath && !strings.HasPrefix(f.path, s.GherkinFeaturePath+"/") {
		return false, nil
	}
	var expr tagexpressions.Evaluatable
	if s.GherkinTagExpression != "" {
		e, err := tagexpressions.Parse(s.GherkinTagExpression)
		if err != nil {
			return false, fmt.Errorf("%w: suite %s tags %q: %w", errFeatures, s.ID(), s.GherkinTagExpression, err)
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

// Mapped returns what the feature map must hold an entry for in the
// repository at root: each feature file with a scenario in a pull request
// partition, relative to AcceptanceDir, in walk order, and each suite of
// c that records its own entry. A feature that runs only in labs has
// none.
func Mapped(root string, c *capabilityprofile.Catalog) (features, suites []string, err error) {
	fs, err := readFeatures(root, c.Placement())
	if err != nil {
		return nil, nil, err
	}
	for _, f := range fs {
		if len(f.pullRequestPartitions(c.Placement())) > 0 {
			features = append(features, f.path)
		}
	}
	for _, st := range c.Definitions() {
		if RecordsCapabilityProfile(st) {
			suites = append(suites, st.ID())
		}
	}
	return features, suites, nil
}
