package scenario

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
)

// ErrPlan is returned for a plan file a run cannot read.
var ErrPlan = errors.New("plan")

// PlanPackages are the import paths of the acc section of the plan file
// that infraweave-lab plan wrote, and the plan's reason when it selects
// none. Every path is a package of Module.
func PlanPackages(file string) ([]string, string, error) {
	raw, err := os.ReadFile(file) //nolint:gosec // the plan the developer names
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrPlan, err)
	}
	var p plan.Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, "", fmt.Errorf("%w: %s: %w", ErrPlan, file, err)
	}
	if p.Schema != plan.Schema {
		return nil, "", fmt.Errorf("%w: %s is of schema %d, want %d", ErrPlan, file, p.Schema, plan.Schema)
	}
	packages := make([]string, 0, len(p.Acc.Entries))
	for _, e := range p.Acc.Entries {
		if e.Name != Module && !strings.HasPrefix(e.Name, Module+"/") {
			return nil, "", fmt.Errorf("%w: %s lists %q, which is no package of %s", ErrPlan, file, e.Name, Module)
		}
		packages = append(packages, e.Name)
	}
	return packages, p.Acc.Reason, nil
}
