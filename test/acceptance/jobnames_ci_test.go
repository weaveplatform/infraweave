package acceptance

import (
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

// unsettledWorkflows keep their job names until the catalogue of
// capability profiles gives their runs a row: nightly.yml's next-PostgreSQL
// and stress runs and vendors-upstream.yml's release index run.
var unsettledWorkflows = []string{"nightly.yml", "vendors-upstream.yml"}

// taxonomyJobName is a test job's display name: its platform hosting
// environment, its platform capability profile, then each dimension it
// varies as name=value, separated by " · " (U+00B7). A matrix value is an
// expression, and a dimension only some legs have is a trailing format
// expression that prints nothing for the others.
var taxonomyJobName = func() *regexp.Regexp {
	expression := `\$\{\{ matrix\.\w+ \}\}`
	hosting := `(?:local-machine|aws|azure|gcp|\$\{\{ matrix\.cloud \}\})`
	profile := `(?:[a-z][a-z-]*|` + expression + `)`
	dimension := ` · [a-z][a-z-]*=(?:[a-z0-9][a-z0-9-]*|` + expression + `)`
	optional := `\$\{\{ matrix\.\w+ && format\(' · [a-z][a-z-]*=\{0\}', matrix\.\w+\) \|\| '' \}\}`
	return regexp.MustCompile(`^` + hosting + ` · ` + profile + `(?:` + dimension + `)*(?:` + optional + `)?$`)
}()

var (
	// labRun is a step that runs infraweave-lab run, directly or through
	// an args array. The miss report's reruns go through the base's own
	// build, "$lab", and are not a test run of the job's.
	labRun     = regexp.MustCompile(`infraweave-lab"? run |(?s)args=\(run .*infraweave-lab" "\$\{args\[@\]\}"`)
	makeAccept = regexp.MustCompile(`\bmake accept`)
	liveGoTest = regexp.MustCompile(`\bgo test\b[^\n]* -run '\^TestE2E`)
)

// runsTests reports whether a job runs acceptance or live-service tests.
func runsTests(job partitionJob) bool {
	return slices.ContainsFunc(job.Steps, func(step partitionStep) bool {
		return labRun.MatchString(step.Run) || makeAccept.MatchString(step.Run) || liveGoTest.MatchString(step.Run)
	})
}

// Every job of a settled workflow that runs acceptance or live-service
// tests is named for what it runs, in the test taxonomy's grammar, and
// quality-gate.yml keeps the job named Quality gate that every merge waits
// for.
func TestUnitCITestJobNamesFollowTheTaxonomy(t *testing.T) {
	entries, err := fs.ReadDir(repofiles.FS(t, ".github/workflows"), ".")
	if err != nil {
		t.Fatal(err)
	}
	tested := map[string]int{}
	for _, entry := range entries {
		file := entry.Name()
		if entry.IsDir() || path.Ext(file) != ".yml" || slices.Contains(unsettledWorkflows, file) {
			continue
		}
		for id, job := range workflowAt(t, file).Jobs {
			if !runsTests(job) {
				continue
			}
			tested[file]++
			if !taxonomyJobName.MatchString(job.Name) {
				t.Errorf("%s's job %s is named %q, not <hosting environment> · <capability profile>[ · <dimension>=<value>]",
					file, id, job.Name)
			}
		}
	}
	for _, file := range []string{"quality-gate.yml", "vcs-provider-integration.yml", "scim-protocol-compliance.yml", "objectstore-cloud.yml"} {
		if tested[file] == 0 {
			t.Errorf("%s has no job that runs tests", file)
		}
	}
	if !slices.ContainsFunc(slices.Collect(maps.Values(workflowAt(t, "quality-gate.yml").Jobs)), func(job partitionJob) bool {
		return job.Name == "Quality gate"
	}) {
		t.Error("quality-gate.yml has no job named Quality gate")
	}
}

// The grammar admits the names the workflows use and refuses the names
// they replace.
func TestUnitCITaxonomyJobNameGrammar(t *testing.T) {
	for name, want := range map[string]bool{
		"local-machine · go-acceptance-packages":                                                                 true,
		"local-machine · ${{ matrix.capabilityProfile }}":                                                        true,
		"${{ matrix.cloud }} · object-storage-drivers":                                                           true,
		"local-machine · product-feature-acceptance · parallel-job-partition=${{ matrix.parallelJobPartition }}": true,
		"local-machine · ${{ matrix.capabilityProfile }} · fips=true${{ matrix.parallelJobPartition && " +
			"format(' · parallel-job-partition={0}', matrix.parallelJobPartition) || '' }}": true,
		"accept-native":                          false,
		"Deployed suite":                         false,
		"SCIM compliance (scim2-tester)":         false,
		"local-machine - go-acceptance-packages": false,
		"objectstore ${{ matrix.cloud }}":        false,
		"cloud · object-storage-drivers":         false,
	} {
		if got := taxonomyJobName.MatchString(name); got != want {
			t.Errorf("the grammar admits %q: %t, want %t", name, got, want)
		}
	}
}
