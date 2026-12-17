package harness

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/cucumber/godog"
)

// processOnlySteps are the expressions ProcessOnly registered, each
// compiled, by its text.
var processOnlySteps sync.Map

// ProcessOnly registers step for expr on sc, as sc.Step does, for a step
// that needs what only a server the scenario starts gives it: the
// operator key, the database, a server's settings, start, stop or
// restart, a fake clock or SQL seeding. On a deployed target, selection
// refuses a scenario that uses one before the run starts.
func ProcessOnly(sc *godog.ScenarioContext, expr string, step any) {
	sc.Step(expr, step)
	processOnlySteps.LoadOrStore(expr, regexp.MustCompile(expr))
}

// ProcessOnlySteps are the expressions every area's ProcessOnly steps
// register, sorted.
func ProcessOnlySteps(areas []func(*godog.ScenarioContext, *World)) []string {
	census(areas)
	var out []string
	processOnlySteps.Range(func(expr, _ any) bool {
		out = append(out, expr.(string)) //nolint:forcetypeassert // ProcessOnly stores strings
		return true
	})
	slices.Sort(out)
	return out
}

// census registers every area's steps once, on a run of no scenario, so
// processOnlySteps holds every ProcessOnly expression before a scenario
// starts. godog builds a ScenarioContext only inside a run, and the
// suite's own context is shared by no scenario of this run.
func census(areas []func(*godog.ScenarioContext, *World)) {
	godog.TestSuite{
		TestSuiteInitializer: func(ctx *godog.TestSuiteContext) {
			sc, w := ctx.ScenarioContext(), newWorld(&Suite{target: Process})
			for _, register := range areas {
				register(sc, w)
			}
		},
		Options: &godog.Options{
			Format: "progress", Output: io.Discard,
			FeatureContents: []godog.Feature{{Name: "census.feature", Contents: []byte("Feature: census\n")}},
		},
	}.Run()
}

// ProcessOnlyUse is a selected scenario's use of a process-only step.
type ProcessOnlyUse struct {
	// Feature is the scenario's feature file; Scenario and Step its name
	// and the step's text.
	Feature, Scenario, Step string
}

func (r ProcessOnlyUse) String() string {
	return fmt.Sprintf("%s: scenario %q uses the process-only step %q", r.Feature, r.Scenario, r.Step)
}

// ProcessOnlyUses are the steps of the scenarios of paths that tags selects
// which match a ProcessOnly expression of areas, in the features' order.
func ProcessOnlyUses(paths []string, tags string, areas []func(*godog.ScenarioContext, *World)) ([]ProcessOnlyUse, error) {
	steps := ProcessOnlySteps(areas)
	exprs := make([]*regexp.Regexp, 0, len(steps))
	for _, expr := range steps {
		re, _ := processOnlySteps.Load(expr)
		exprs = append(exprs, re.(*regexp.Regexp)) //nolint:forcetypeassert // ProcessOnly stores them
	}
	features, err := godog.TestSuite{Options: &godog.Options{Paths: paths, Tags: tags}}.RetrieveFeatures()
	if err != nil {
		return nil, fmt.Errorf("the features of %s: %w", strings.Join(paths, ", "), err)
	}
	var out []ProcessOnlyUse
	for _, f := range features {
		for _, p := range f.Pickles {
			for _, st := range p.Steps {
				if slices.ContainsFunc(exprs, func(re *regexp.Regexp) bool { return re.MatchString(st.Text) }) {
					out = append(out, ProcessOnlyUse{Feature: f.Uri, Scenario: p.Name, Step: st.Text})
				}
			}
		}
	}
	return out, nil
}

// refusalError is the error that refuses a deployed run its refusals,
// naming each.
func refusalError(refusals []ProcessOnlyUse) error {
	lines := make([]string, len(refusals))
	for i, r := range refusals {
		lines[i] = "  " + r.String()
	}
	return fmt.Errorf("%w: the deployed target refuses %d steps:\n%s", ErrProcessOnly, len(refusals),
		strings.Join(lines, "\n"))
}

// ansi matches the colour codes godog writes around each step definition
// it lists, whatever NoColors says.
var ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// UndefinedSteps are the steps of the scenarios of paths that no step
// expression of areas matches, each as a ProcessOnlyUse names it, in the
// features' order. The expressions are the step definitions godog lists
// for the areas, so no scenario runs.
func UndefinedSteps(paths []string, areas []func(*godog.ScenarioContext, *World)) ([]ProcessOnlyUse, error) {
	var listed strings.Builder
	godog.TestSuite{
		ScenarioInitializer: func(sc *godog.ScenarioContext) {
			w := newWorld(&Suite{target: Process})
			for _, register := range areas {
				register(sc, w)
			}
		},
		Options: &godog.Options{Format: "progress", ShowStepDefinitions: true, Output: &listed},
	}.Run()
	var exprs []*regexp.Regexp
	for line := range strings.Lines(ansi.ReplaceAllString(listed.String(), "")) {
		end := strings.LastIndex(line, " # ")
		if end < 0 {
			continue
		}
		expr := line[:end]
		re, err := regexp.Compile(strings.TrimSpace(expr))
		if err != nil {
			return nil, fmt.Errorf("the step definition %q: %w", expr, err)
		}
		exprs = append(exprs, re)
	}
	if len(exprs) == 0 {
		return nil, fmt.Errorf("godog listed no step definition of the areas: %q", listed.String())
	}
	features, err := godog.TestSuite{Options: &godog.Options{Paths: paths}}.RetrieveFeatures()
	if err != nil {
		return nil, fmt.Errorf("the features of %s: %w", strings.Join(paths, ", "), err)
	}
	var out []ProcessOnlyUse
	for _, f := range features {
		for _, p := range f.Pickles {
			for _, st := range p.Steps {
				if !slices.ContainsFunc(exprs, func(re *regexp.Regexp) bool { return re.MatchString(st.Text) }) {
					out = append(out, ProcessOnlyUse{Feature: f.Uri, Scenario: p.Name, Step: st.Text})
				}
			}
		}
	}
	return out, nil
}
