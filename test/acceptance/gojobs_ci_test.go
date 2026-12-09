package acceptance

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/repofiles"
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
	gate := workflow.Jobs["gate"].Steps[len(workflow.Jobs["gate"].Steps)-1].If
	for name, output := range verdicts {
		job := workflow.Jobs[name]
		if job.If != "needs.plan.outputs."+output+" == 'true'" || !slices.Equal(job.Needs, []string{"plan"}) {
			t.Errorf("%s runs under %q after %v, not under the plan's %s", name, job.If, job.Needs, output)
		}
		if !strings.Contains(gate, "needs."+name+".result == 'skipped' && fromJSON(needs.plan.outputs.skippable || '{}')['"+name+"']") {
			t.Errorf("Quality gate does not pass %s skipped only when the plan's %s is false", name, output)
		}
	}
}

// The Quality gate fails when its expression, which infraweave-lab plan's
// package builds from the gate jobs it registers, finds a job that neither
// succeeded nor was skipped with the plan's leave. testdata/gate-expression.txt
// is a copy of that expression, because test/ may not import internal/devtools;
// a test of the plan package keeps the copy equal.
func TestUnitCIGateDecidesFromThePlansExpression(t *testing.T) {
	raw, err := repofiles.Read(t, "test/acceptance/testdata/gate-expression.txt")
	if err != nil {
		t.Fatal(err)
	}
	expression := strings.TrimSuffix(string(raw), "\n")
	gate := workflowAt(t, "quality-gate.yml").Jobs["gate"]
	matches := regexp.MustCompile(`needs\.([a-z-]+)\.result == 'success'`).FindAllStringSubmatch(expression, -1)
	jobs := make([]string, 0, len(matches))
	for _, m := range matches {
		jobs = append(jobs, m[1])
	}
	if !slices.Equal([]string(gate.Needs), jobs) {
		t.Errorf("the gate needs %v, its expression names %v", gate.Needs, jobs)
	}
	if len(gate.Steps) != 2 || gate.Steps[1].If != "${{ "+expression+" }}" {
		t.Errorf("the gate's failing step runs under %+v, not the plan's expression", gate.Steps)
	}
	if gate.Name != "Quality gate" || gate.If != "always()" {
		t.Errorf("the gate is %q if %q", gate.Name, gate.If)
	}
}
