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

	"github.com/weaveplatform/infraweave/test/lab/suite"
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
func readFeatures(root string, p *suite.Partitions) ([]feature, error) {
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

func parseFeature(file, rel string, p *suite.Partitions) (feature, error) {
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
func (f feature) pullRequestPartitions(p *suite.Partitions) []string {
	var out []string
	for _, q := range p.PullRequest {
		if slices.ContainsFunc(f.scenarios, func(s scenario) bool { return s.partition == q.Name }) {
			out = append(out, q.Name)
		}
	}
	return out
}

// runs reports whether the suite s runs one of the feature's scenarios:
// one under its features path, in its partition (or, with none, in a pull
// request partition, as a run of none excludes the labs), that its tag
// expression accepts.
func (f feature) runs(s suite.Suite, p *suite.Partitions) (bool, error) {
	if f.path != s.Features && !strings.HasPrefix(f.path, s.Features+"/") {
		return false, nil
	}
	var expr tagexpressions.Evaluatable
	if s.Tags != "" {
		e, err := tagexpressions.Parse(s.Tags)
		if err != nil {
			return false, fmt.Errorf("%w: suite %s tags %q: %w", errFeatures, s.Name, s.Tags, err)
		}
		expr = e
	}
	for _, sc := range f.scenarios {
		in := sc.partition == s.Partition
		if s.Partition == "" {
			in = slices.ContainsFunc(p.PullRequest, func(q suite.Partition) bool { return q.Name == sc.partition })
		}
		if in && (expr == nil || expr.Evaluate(sc.tags)) {
			return true, nil
		}
	}
	return false, nil
}

// repoPath is the feature's path relative to the repository.
func (f feature) repoPath() string { return path.Join(AcceptanceDir, f.path) }

// SuiteFeatures returns the feature files with scenarios selected by s.
func SuiteFeatures(root string, s suite.Suite) ([]string, error) {
	catalog, err := suite.Load()
	if err != nil {
		return nil, fmt.Errorf("load suites: %w", err)
	}
	features, err := readFeatures(root, catalog.Partitions())
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, feature := range features {
		selected, err := feature.runs(s, catalog.Partitions())
		if err != nil {
			return nil, err
		}
		if selected {
			paths = append(paths, feature.path)
		}
	}
	return paths, nil
}

// GateFeatures lists the features covered by the partition jobs and the
// runner-local Terraform suites. External providers and the separately
// installed SCIM conformance tool have their own workflows.
func GateFeatures(root string) ([]string, error) {
	catalog, err := suite.Load()
	if err != nil {
		return nil, fmt.Errorf("load suites: %w", err)
	}
	features, err := readFeatures(root, catalog.Partitions())
	if err != nil {
		return nil, err
	}
	var names []string
	for _, feature := range features {
		if slices.ContainsFunc(catalog.Suites(), func(s suite.Suite) bool {
			if !s.Platform.RunnerLocal() || s.Kind == suite.KindPackages || s.Name == "scim-compliance" {
				return false
			}
			runs, _ := feature.runs(s, catalog.Partitions())
			return runs
		}) {
			names = append(names, feature.path)
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("%w: no features run in the required jobs", errFeatures)
	}
	return names, nil
}
