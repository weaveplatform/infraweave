package terraform

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Summary is a saved plan's summary, which names what the plan changes and
// no value: the counts Terraform prints, each resource it changes with its
// actions, and the outputs it changes, every address redacted.
type Summary struct {
	Add       int      `json:"add"`
	Change    int      `json:"change"`
	Destroy   int      `json:"destroy"`
	Resources []string `json:"resources"`
	Outputs   []string `json:"outputs"`
}

// String is the summary as lines: the counts as Terraform prints them, then
// one line per resource and output.
func (s Summary) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Plan: %d to add, %d to change, %d to destroy.\n", s.Add, s.Change, s.Destroy)
	for _, r := range s.Resources {
		b.WriteString(r + "\n")
	}
	for _, o := range s.Outputs {
		b.WriteString("output " + o + "\n")
	}
	return b.String()
}

// PlanSummary returns the summary of the saved plan Plan wrote.
func (s *Stage) PlanSummary(ctx context.Context) (Summary, error) {
	out, err := s.run(ctx, s.timeout(), true, "show", "-no-color", "-json", s.path(PlanFile))
	if err != nil {
		return Summary{}, err
	}
	var plan struct {
		ResourceChanges []struct {
			Address string `json:"address"`
			Change  struct {
				Actions []string `json:"actions"`
			} `json:"change"`
		} `json:"resource_changes"` //nolint:tagliatelle // Terraform's key
		OutputChanges map[string]struct {
			Actions []string `json:"actions"`
		} `json:"output_changes"` //nolint:tagliatelle // Terraform's key
	}
	if err := json.Unmarshal(out, &plan); err != nil {
		return Summary{}, fmt.Errorf("terraform plan of %s %s: %w", s.where(), s.name(), err)
	}
	summary := Summary{Resources: []string{}, Outputs: []string{}}
	for _, rc := range plan.ResourceChanges {
		actions := rc.Change.Actions
		if !changes(actions) {
			continue
		}
		if slices.Contains(actions, "create") {
			summary.Add++
		}
		if slices.Contains(actions, "update") {
			summary.Change++
		}
		if slices.Contains(actions, "delete") {
			summary.Destroy++
		}
		summary.Resources = append(summary.Resources, s.Redactor.Scrub(rc.Address)+": "+strings.Join(actions, ", "))
	}
	names := make([]string, 0, len(plan.OutputChanges))
	for name, oc := range plan.OutputChanges {
		if changes(oc.Actions) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		summary.Outputs = append(summary.Outputs, s.Redactor.Scrub(name)+": "+
			strings.Join(plan.OutputChanges[name].Actions, ", "))
	}
	return summary, nil
}

// changes reports whether actions change anything: no-op and read do not.
func changes(actions []string) bool {
	for _, a := range actions {
		if a != "no-op" && a != "read" {
			return true
		}
	}
	return false
}
