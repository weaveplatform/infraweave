package scenario_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
)

func planFile(t *testing.T, content string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestUnitPlanPackagesAreTheAccSection(t *testing.T) {
	packages, reason, err := scenario.PlanPackages(planFile(t, `{"schema": 1, "acc": {"entries": [
		{"name": "github.com/weaveplatform/infraweave/internal/platform/sql", "reasons": ["changed"]},
		{"name": "github.com/weaveplatform/infraweave", "reasons": ["changed"]}]}}`))
	if err != nil || reason != "" || !slices.Equal(packages, []string{scenario.Module + "/internal/platform/sql", scenario.Module}) {
		t.Errorf("PlanPackages = %v, %q, %v", packages, reason, err)
	}
	packages, reason, err = scenario.PlanPackages(planFile(t, `{"schema": 1, "acc": {"entries": [], "reason": "nothing changed"}}`))
	if err != nil || reason != "nothing changed" || len(packages) != 0 {
		t.Errorf("an empty acc section: %v, %q, %v", packages, reason, err)
	}
}

func TestUnitAPlanTheRunCannotReadIsRefused(t *testing.T) {
	for name, file := range map[string]string{
		"missing":       filepath.Join(t.TempDir(), "plan.json"),
		"not JSON":      planFile(t, `{`),
		"schema":        planFile(t, `{"schema": 2}`),
		"other package": planFile(t, `{"schema": 1, "acc": {"entries": [{"name": "github.com/weaveplatform/infraweave-other/x"}]}}`),
	} {
		if _, _, err := scenario.PlanPackages(file); !errors.Is(err, scenario.ErrPlan) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
