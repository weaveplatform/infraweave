package ci

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

// cloudProfiles are the capability profiles cloud-hosting-environments.yml
// runs, each its own job of the same name.
var cloudProfiles = []string{"object-storage-drivers", "key-encryption-keys"}

// Each Monday's run of cloud-hosting-environments.yml decides each cloud
// hosting environment and capability profile apart: one changed step per
// hosting environment and profile, whose decision is one job output and
// one input of the matrix the profile's job runs, so a hosting environment
// whose inputs did not change runs no leg. No job needs another, signs in
// to a cloud through an action or skips a hosting environment for want of
// a secret.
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
	if !strings.Contains(wf.Raw, "options: [all, "+strings.Join(cloudProfiles, ", ")+"]") {
		t.Errorf("the dispatch does not offer each of %v", cloudProfiles)
	}
	jobs := map[string]Job{}
	for _, j := range wf.Jobs {
		jobs[j.ID] = j
	}
	changed := jobs["changed"]
	steps := map[string]Step{}
	for _, s := range changed.Steps {
		steps[s.ID] = s
	}
	for _, profile := range cloudProfiles {
		choose := steps[profile]
		for _, he := range []string{"aws", "azure", "gcp"} {
			id := he + "-" + profile
			s, ok := steps[id]
			want := fmt.Sprintf(`changed --hosting-environment %s --capability-profile %s`, he, profile)
			if !ok || s.If != "github.event_name == 'schedule'" || s.Env["GH_TOKEN"] != "${{ github.token }}" || !strings.Contains(s.Run, want) ||
				!strings.Contains(s.Run, "--workflow cloud-hosting-environments.yml") ||
				!strings.Contains(s.Run, fmt.Sprintf(`--job "%s · %s"`, he, profile)) || !strings.Contains(s.Run, `--output "$GITHUB_OUTPUT"`) {
				t.Errorf("the changed job's step %s is %+v", id, s)
			}
			decision := fmt.Sprintf("${{ github.event_name != 'schedule' || steps.%s.outputs.run == 'true' }}", id)
			if changed.Outputs[id] != decision {
				t.Errorf("the changed job's output %s is %q, want %q", id, changed.Outputs[id], decision)
			}
			if choose.Env["DECISION_"+strings.ToUpper(he)] != decision {
				t.Errorf("%s's matrix reads %s's decision as %q", profile, he, choose.Env["DECISION_"+strings.ToUpper(he)])
			}
		}
		if changed.Outputs[profile] != fmt.Sprintf("${{ steps.%s.outputs.hosting-environments }}", profile) {
			t.Errorf("the changed job's output %s is %q", profile, changed.Outputs[profile])
		}
		job, ok := jobs[profile]
		if !ok || !slices.Equal(job.Needs, []string{"changed"}) || job.If != fmt.Sprintf("needs.changed.outputs.%s != '[]'", profile) ||
			job.Matrix.Kind == 0 || !strings.Contains(wf.Raw, fmt.Sprintf("hosting-environment: ${{ fromJSON(needs.changed.outputs.%s) }}", profile)) {
			t.Errorf("the %s job needs %v, runs if %q", profile, job.Needs, job.If)
		}
		for _, s := range job.Steps {
			for _, login := range []string{"aws-actions/configure-aws-credentials", "azure/login", "google-github-actions/auth"} {
				if strings.HasPrefix(s.Uses, login+"@") {
					t.Errorf("the %s job signs in through %s", profile, s.Uses)
				}
			}
			if strings.Contains(strings.ToLower(s.Name), "skip") || strings.Contains(s.Run, "exit 0") {
				t.Errorf("the %s job's step %q skips a hosting environment", profile, s.Name)
			}
		}
		if job.Environment.Value != profile {
			t.Errorf("the %s job waits on the environment %q", profile, job.Environment.Value)
		}
		if job.Permissions["id-token"] != "write" || job.Permissions["contents"] != "read" || job.Permissions["issues"] != "write" {
			t.Errorf("the %s job's permissions are %v", profile, job.Permissions)
		}
	}
	if want := 4 * len(cloudProfiles); len(changed.Outputs) != want {
		t.Errorf("the changed job has %d outputs, want %d: %v", len(changed.Outputs), want, changed.Outputs)
	}
}
