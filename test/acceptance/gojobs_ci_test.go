package acceptance

import (
	"slices"
	"strings"
	"testing"
)

// Each Go job a change cannot reach is skipped: it runs after the plan and
// only under the plan's verdict for it, and Quality gate passes it skipped
// only when that verdict is false.
func TestUnitCIRunsEachGoJobUnderItsPlanVerdict(t *testing.T) {
	workflow := workflowAt(t, "quality-gate.yml")
	verdicts := map[string]string{
		"unit": "go-tests", "go-acceptance-packages": "go-tests", "build": "go-build", "vuln": "go-build",
		"lint": "go-lint", "worker-artifacts": "go-workers",
	}
	gate := workflow.Jobs["gate"].Steps[len(workflow.Jobs["gate"].Steps)-1].Run
	for name, output := range verdicts {
		job := workflow.Jobs[name]
		if job.If != "needs.plan.outputs."+output+" == 'true'" || !slices.Equal(job.Needs, []string{"plan"}) {
			t.Errorf("%s runs under %q after %v, not under the plan's %s", name, job.If, job.Needs, output)
		}
		key := name
		if strings.Contains(name, "-") {
			key = `"` + name + `"`
		}
		if !strings.Contains(gate, key+`: $p["`+output+`"]`) {
			t.Errorf("Quality gate does not pass %s skipped only when the plan's %s is false", name, output)
		}
	}
}
