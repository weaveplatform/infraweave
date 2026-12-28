package ci

import (
	"slices"
	"strings"
	"testing"

	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
)

// A capability profile no pull request runs leaves its run's coverage as a
// baseline of its own. The job neither reads nor writes main's: a push
// that lands during the run, or another run that ends with it, would lose
// one of them. Under a published baseline's name, the partial one would be
// the newest baseline of its commit.
func TestUnitMainsOwnRunsUploadTheirCoverageApart(t *testing.T) {
	w := repositoryWorkflows(t)
	for _, name := range selection.Contributors {
		wf := w.File(name)
		if wf == nil {
			t.Errorf("%s does not exist", name)
			continue
		}
		c := wf.Job("coverage")
		if c == nil {
			t.Errorf("%s has no coverage job", name)
			continue
		}
		merge := slices.IndexFunc(c.Steps, func(s Step) bool {
			return strings.Contains(s.Run, ` baseline merge `) && strings.Contains(s.Run, `--commit "$GITHUB_SHA"`) && !strings.Contains(s.Run, "--base")
		})
		check := slices.IndexFunc(c.Steps, func(s Step) bool { return strings.Contains(s.Run, ` baseline check --commit "$GITHUB_SHA" `) })
		upload := slices.IndexFunc(c.Steps, func(s Step) bool {
			return s.With["name"] == selection.BaselinePrefix+"${{ github.sha }}-"+strings.TrimSuffix(name, ".yml") && s.With["retention-days"] == "90"
		})
		if merge < 0 || check < merge || upload < check {
			t.Errorf("%s's coverage job merges the run's coverage at step %d, checks it at %d and uploads it at %d", name, merge, check, upload)
		}
		if len(c.Uploads()) != 1 {
			t.Errorf("%s's coverage job uploads %d artifacts", name, len(c.Uploads()))
		}
		for _, s := range c.Steps {
			if strings.Contains(s.Run, " baseline fetch ") {
				t.Errorf("%s's step %q reads main's baseline", name, s.Name)
			}
		}
		if len(c.Permissions) != 1 || c.Permissions["contents"] != "read" {
			t.Errorf("%s's coverage job asks for %v", name, c.Permissions)
		}
	}
	for _, wf := range w.Files {
		for _, j := range wf.Jobs {
			uploads := slices.ContainsFunc(j.Uploads(), func(s Step) bool {
				return strings.HasPrefix(s.With["name"], selection.BaselinePrefix+"${{ github.sha }}-")
			})
			if uploads && !slices.Contains(selection.Contributors, wf.File) {
				t.Errorf("%s's %s uploads a baseline no reader joins", wf.File, j.ID)
			}
		}
	}
}

// The jobs that write main's record join those uploads: the gate on every
// run, with maps or without, and the publish, whose step needs a token to
// read them.
func TestUnitTheGateAndThePublishJoinMainsOwnCoverage(t *testing.T) {
	w := repositoryWorkflows(t)
	step := func(file, job, run string) Step {
		t.Helper()
		j := w.File(file).Job(job)
		i := slices.IndexFunc(j.Steps, func(s Step) bool { return strings.Contains(s.Run, run) })
		if i < 0 {
			t.Fatalf("%s's %s has no step that runs %s", file, job, run)
		}
		return j.Steps[i]
	}
	merge := step(selection.GateWorkflow, "coverage", " baseline merge ")
	if merge.Env["MERGE_BASE"] != "${{ needs.test-selection.outputs.merge-base }}" ||
		!strings.Contains(merge.Run, `baseline fetch -o "$RUNNER_TEMP/main-baseline" "$MAPS"`) ||
		!strings.Contains(merge.Run, `baseline fetch --main-only -o "$RUNNER_TEMP/main-baseline" "$MERGE_BASE"`) ||
		!strings.Contains(merge.Run, `--base "$RUNNER_TEMP/main-baseline"`) {
		t.Errorf("the gate merges without main's own coverage: %+v", merge)
	}
	publish := step("selection-maps.yml", "maps", " baseline publish ")
	if publish.Env["GH_TOKEN"] != "${{ github.token }}" {
		t.Errorf("the publish cannot read main's own coverage: %+v", publish)
	}
}
