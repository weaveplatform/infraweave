package acceptance

import (
	"cmp"
	"slices"
	"strings"
	"testing"
)

// Every testing job that builds Go restores the caches main published in
// place of setup-go's, which keys on go.sum and holds whatever the first
// run of a go.sum wrote. The jobs that run go test first stamp each file
// with its last commit's time, from a checkout with the whole history, so
// Go's test cache replays every package whose inputs did not change; unit
// and native then run every package whatever the plan selects.
func TestUnitCIRunsEveryPackageOnMainsGoCache(t *testing.T) {
	for _, file := range []string{
		"quality-gate.yml", "nightly.yml", "vcs-lab.yml", "scim-compliance.yml", "objectstore-cloud.yml",
		"managed-cloud-workers.yml", "vendors-upstream.yml",
	} {
		for name, job := range partitionWorkflowAt(t, file).Jobs {
			setup := slices.IndexFunc(job.Steps, func(step partitionStep) bool {
				return strings.HasPrefix(step.Uses, "actions/setup-go@")
			})
			if setup < 0 {
				continue
			}
			if job.Steps[setup].With["cache"] != "false" {
				t.Errorf("%s %s restores setup-go's cache", file, name)
			}
			// timings builds jobtimings from the standard library alone.
			if name == "timings" {
				continue
			}
			kind := "go"
			if name == "fips-unit" || name == "fips-tests" {
				kind = "fips"
			}
			restore := slices.IndexFunc(job.Steps, func(step partitionStep) bool {
				return step.Uses == "./.github/actions/go-cache"
			})
			if restore != setup+1 || cmp.Or(job.Steps[restore].With["kind"], "go") != kind {
				t.Errorf("%s %s does not restore main's %s cache straight after setting up Go", file, name, kind)
			}
		}
	}
	workflow := partitionWorkflowAt(t, "quality-gate.yml")
	for _, name := range []string{"unit", "native", "fips-unit", "fips-tests"} {
		steps := workflow.Jobs[name].Steps
		checkout := slices.IndexFunc(steps, func(step partitionStep) bool {
			return strings.HasPrefix(step.Uses, "actions/checkout@") && step.With["fetch-depth"] == "0" && step.With["filter"] == "blob:none"
		})
		stamp := slices.IndexFunc(steps, func(step partitionStep) bool {
			return strings.Contains(step.Run, "infraweave-lab mtimes") || strings.Contains(step.Run, `infraweave-lab" mtimes`)
		})
		tests := slices.IndexFunc(steps, func(step partitionStep) bool {
			return step.ID == "suite" || strings.Contains(step.Run, "make test") || strings.Contains(step.Run, " run native ")
		})
		if checkout < 0 || stamp < checkout || tests < stamp {
			t.Errorf("%s runs its tests before stamping a full-history checkout's files: checkout %d, mtimes %d, tests %d",
				name, checkout, stamp, tests)
		}
	}
	for _, name := range []string{"unit", "native"} {
		if job := workflow.Jobs[name]; job.If != "" || len(job.Needs) != 0 {
			t.Errorf("%s waits for the plan or runs under %q, though Go's cache selects its packages", name, job.If)
		}
	}
	if !slices.ContainsFunc(workflow.Jobs["unit"].Steps, func(step partitionStep) bool {
		return strings.HasSuffix(step.Run, "make test\n") && step.Env["PACKAGES"] == ""
	}) {
		t.Error("the unit job narrows its packages")
	}
}
