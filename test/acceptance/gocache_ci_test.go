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
// with its content's time, so Go's test cache replays every package whose
// inputs did not change, on a pull request and on main alike. unit and
// go-acceptance-packages run under the plan's one Go tests verdict,
// together or not at all, so a system's published cache is never packed from a part of its
// jobs, and each runs every package when it runs.
func TestUnitCIRunsEveryPackageOnMainsGoCache(t *testing.T) {
	for _, file := range []string{
		"quality-gate.yml", "nightly.yml", "vcs-provider-integration.yml", "scim-protocol-compliance.yml", "objectstore-cloud.yml",
		"vendors-upstream.yml",
	} {
		for name, job := range workflowAt(t, file).Jobs {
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
	workflow := workflowAt(t, "quality-gate.yml")
	for _, name := range []string{"unit", "go-acceptance-packages", "fips-unit", "fips-tests"} {
		steps := workflow.Jobs[name].Steps
		checkout := slices.IndexFunc(steps, func(step partitionStep) bool {
			return strings.HasPrefix(step.Uses, "actions/checkout@")
		})
		stamp := slices.IndexFunc(steps, func(step partitionStep) bool {
			return strings.Contains(step.Run, "infraweave-lab mtimes") || strings.Contains(step.Run, `infraweave-lab" mtimes`)
		})
		tests := slices.IndexFunc(steps, func(step partitionStep) bool {
			return step.ID == "suite" || strings.Contains(step.Run, "make test") ||
				strings.Contains(step.Run, " --capability-profile go-acceptance-packages ")
		})
		if checkout < 0 || stamp < checkout || tests < stamp {
			t.Errorf("%s runs its tests before stamping the checkout's files: checkout %d, mtimes %d, tests %d",
				name, checkout, stamp, tests)
		}
	}
	// main cannot restore a pull request's cache, so the jobs that build and
	// test on main's carry what they used to it: aged straight after the
	// restore and the module downloads, packed as the job's last step.
	for name, artifact := range map[string]string{"unit": "unit", "go-acceptance-packages": "native", "fips-unit": "unit", "fips-tests": "${{ matrix.shard }}"} {
		steps := workflow.Jobs[name].Steps
		download := slices.IndexFunc(steps, func(step partitionStep) bool { return step.Uses == "./.github/actions/go-mod-download" })
		age := slices.IndexFunc(steps, func(step partitionStep) bool { return step.Uses == "./.github/actions/go-cache-age" })
		last := steps[len(steps)-1]
		kind := "go"
		if strings.HasPrefix(name, "fips-") {
			kind = "fips"
		}
		if age != download+1 || last.Uses != "./.github/actions/go-cache-pack" || last.With["name"] != artifact ||
			cmp.Or(last.With["kind"], "go") != kind {
			t.Errorf("%s does not age main's %s cache before its builds and pack what it used as its last step", name, kind)
		}
	}
	for _, name := range []string{"unit", "go-acceptance-packages"} {
		if job := workflow.Jobs[name]; job.If != "needs.plan.outputs.go-tests == 'true'" || !slices.Equal(job.Needs, []string{"plan"}) {
			t.Errorf("%s runs under %q after %v, not under the plan's Go tests verdict", name, job.If, job.Needs)
		}
	}
	if !slices.ContainsFunc(workflow.Jobs["unit"].Steps, func(step partitionStep) bool {
		return strings.HasSuffix(step.Run, "make test\n") && step.Env["PACKAGES"] == ""
	}) {
		t.Error("the unit job narrows its packages")
	}
}
