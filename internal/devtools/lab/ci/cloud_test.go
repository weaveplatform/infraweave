package ci

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

// Each Monday's run of cloud-hosting-environments.yml decides each cloud
// hosting environment apart: one changed step per hosting environment,
// whose decision is one job output and one input of the matrix the
// object-storage-drivers job runs, so a hosting environment whose inputs
// did not change runs no leg. The job signs in to no cloud through an
// action and skips no hosting environment for want of a secret.
func TestUnitCloudProfilesRunWeeklyOnlyWhenChanged(t *testing.T) {
	w, err := Load(repofiles.FS(t, ".github/workflows"))
	if err != nil {
		t.Fatal(err)
	}
	wf := w.File("cloud-hosting-environments.yml")
	if wf == nil {
		t.Fatal("cloud-hosting-environments.yml does not exist")
	}
	if !wf.Triggers["schedule"] || !wf.Triggers["workflow_dispatch"] || !strings.Contains(wf.Raw, "- cron: '17 4 * * 1'") {
		t.Errorf("the workflow runs on %v, not each Monday and on dispatch", wf.Triggers)
	}
	jobs := map[string]Job{}
	for _, j := range wf.Jobs {
		jobs[j.ID] = j
	}
	changed, drivers := jobs["changed"], jobs["object-storage-drivers"]
	steps := map[string]Step{}
	for _, s := range changed.Steps {
		steps[s.ID] = s
	}
	choose := steps["object-storage-drivers"]
	for _, he := range []string{"aws", "azure", "gcp"} {
		id := he + "-object-storage-drivers"
		s, ok := steps[id]
		want := fmt.Sprintf(`changed --hosting-environment %s --capability-profile object-storage-drivers`, he)
		if !ok || s.If != "github.event_name == 'schedule'" || s.Env["GH_TOKEN"] != "${{ github.token }}" || !strings.Contains(s.Run, want) ||
			!strings.Contains(s.Run, "--workflow cloud-hosting-environments.yml") ||
			!strings.Contains(s.Run, fmt.Sprintf(`--job "%s · object-storage-drivers"`, he)) || !strings.Contains(s.Run, `--output "$GITHUB_OUTPUT"`) {
			t.Errorf("the changed job's step %s is %+v", id, s)
		}
		decision := fmt.Sprintf("${{ github.event_name != 'schedule' || steps.%s.outputs.run == 'true' }}", id)
		if changed.Outputs[id] != decision {
			t.Errorf("the changed job's output %s is %q, want %q", id, changed.Outputs[id], decision)
		}
		if choose.Env["DECISION_"+strings.ToUpper(he)] != decision {
			t.Errorf("the matrix reads %s's decision as %q", he, choose.Env["DECISION_"+strings.ToUpper(he)])
		}
	}
	if len(changed.Outputs) != 4 || changed.Outputs["object-storage-drivers"] != "${{ steps.object-storage-drivers.outputs.hosting-environments }}" {
		t.Errorf("the changed job's outputs are %v", changed.Outputs)
	}
	if !slices.Equal(drivers.Needs, []string{"changed"}) || drivers.If != "needs.changed.outputs.object-storage-drivers != '[]'" ||
		drivers.Matrix.Kind == 0 || !strings.Contains(wf.Raw, "hosting-environment: ${{ fromJSON(needs.changed.outputs.object-storage-drivers) }}") {
		t.Errorf("the object-storage-drivers job needs %v, runs if %q", drivers.Needs, drivers.If)
	}
	for _, s := range drivers.Steps {
		for _, login := range []string{"aws-actions/configure-aws-credentials", "azure/login", "google-github-actions/auth"} {
			if strings.HasPrefix(s.Uses, login+"@") {
				t.Errorf("the object-storage-drivers job signs in through %s", s.Uses)
			}
		}
		if strings.Contains(strings.ToLower(s.Name), "skip") || strings.Contains(s.Run, "exit 0") {
			t.Errorf("the step %q skips a hosting environment", s.Name)
		}
	}
	if drivers.Permissions["id-token"] != "write" || drivers.Permissions["contents"] != "read" || drivers.Permissions["issues"] != "write" {
		t.Errorf("the object-storage-drivers job's permissions are %v", drivers.Permissions)
	}
}
