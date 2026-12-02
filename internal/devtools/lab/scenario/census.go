package scenario

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// ErrCensus is returned for a cucumber report that does not show the run
// its suite requires.
var ErrCensus = errors.New("acceptance census")

// Census is what a cucumber report holds: its scenarios, their steps and
// how many passed, and the feature files they came from.
type Census struct {
	Scenarios, Steps, Passed int
	// Empty counts the scenarios without a step.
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

// ReadCensus counts the scenarios and steps of the cucumber report file,
// as labctl.py's census does.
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
		if counted && !slices.Contains(c.Features, f.URI) {
			c.Features = append(c.Features, f.URI)
		}
	}
	return c, nil
}

// Check holds the census to the invocation's rules: under Strict, at
// least one scenario and step ran and every step passed; with Listed
// features, every scenario came from one of them.
func (c Census) Check(inv Invocation) error {
	if inv.Strict && (c.Scenarios == 0 || c.Steps == 0 || c.Empty > 0 || c.Passed != c.Steps) {
		return fmt.Errorf("%w: acceptance must execute nonempty scenarios with every step passed; %d scenarios, %d of %d steps passed",
			ErrCensus, c.Scenarios, c.Passed, c.Steps)
	}
	if inv.Listed {
		for _, f := range c.Features {
			if !slices.Contains(inv.Features, f) {
				return fmt.Errorf("%w: %s ran, and --features does not list it", ErrCensus, f)
			}
		}
	}
	return nil
}

// Record is the census as result.json records it.
func (c Census) Record() *journal.Census {
	return &journal.Census{Scenarios: c.Scenarios, Steps: c.Steps}
}
