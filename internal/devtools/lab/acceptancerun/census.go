package acceptancerun

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// ErrCensus is returned for a cucumber report that does not show the run
// its capability profile requires.
var ErrCensus = errors.New("acceptance census")

// Census is what a cucumber report holds: its gherkin feature scenarios,
// their steps and how many passed, and the feature files they came from.
type Census struct {
	Scenarios, Steps, Passed int
	// Empty counts the gherkin feature scenarios without a step.
	Empty    int
	Features []string
}

// report is the part of godog's cucumber report a census reads.
type report []struct {
	URI      string `json:"uri"`
	Elements []struct {
		Type  string `json:"type"`
		Steps []struct {
			Result struct {
				Status string `json:"status"`
			} `json:"result"`
		} `json:"steps"`
	} `json:"elements"`
}

// ReadCensus counts the gherkin feature scenarios and steps of the
// cucumber report file.
func ReadCensus(file string) (Census, error) {
	raw, err := os.ReadFile(file) //nolint:gosec // the report the run wrote
	if err != nil {
		return Census{}, fmt.Errorf("%w: %w", ErrCensus, err)
	}
	var r report
	if err := json.Unmarshal(raw, &r); err != nil {
		return Census{}, fmt.Errorf("%w: %s: %w", ErrCensus, file, err)
	}
	var c Census
	for _, f := range r {
		counted := false
		for _, e := range f.Elements {
			if e.Type != "scenario" {
				continue
			}
			counted = true
			c.Scenarios++
			if len(e.Steps) == 0 {
				c.Empty++
			}
			for _, s := range e.Steps {
				c.Steps++
				if s.Result.Status == "passed" {
					c.Passed++
				}
			}
		}
		if uri := filepath.ToSlash(f.URI); counted && !slices.Contains(c.Features, uri) {
			c.Features = append(c.Features, uri)
		}
	}
	return c, nil
}

// Check holds the census of a capability profile that runs gherkin
// features to its rules on every provisioned test infrastructure: at least
// one gherkin feature scenario and step ran and every step passed, so a
// skipped or undefined step fails the run; with Listed features, every
// gherkin feature scenario came from one of them and, unless a tag
// expression narrows the run, each of them ran.
func (c Census) Check(inv Invocation) error {
	if c.Scenarios == 0 || c.Steps == 0 || c.Empty > 0 || c.Passed != c.Steps {
		return fmt.Errorf("%w: acceptance must execute nonempty gherkin feature scenarios with every step passed; %d gherkin feature scenarios, %d of %d steps passed",
			ErrCensus, c.Scenarios, c.Passed, c.Steps)
	}
	if inv.Listed {
		for _, f := range c.Features {
			if !slices.Contains(inv.Features, f) {
				return fmt.Errorf("%w: %s ran, and --features does not list it", ErrCensus, f)
			}
		}
		for _, f := range inv.Features {
			if inv.Tags == "" && !slices.Contains(c.Features, f) {
				return fmt.Errorf("%w: --features lists %s, and none of its gherkin feature scenarios ran", ErrCensus, f)
			}
		}
	}
	return nil
}

// Record is the census as result.json records it.
func (c Census) Record() *journal.Census {
	return &journal.Census{GherkinFeatureScenarios: c.Scenarios, Steps: c.Steps}
}
