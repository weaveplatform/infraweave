package acceptance

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// deployedTag marks the scenarios that run against a deployed target, and
// processOnlyTag the hosted-provider ones that need the process target.
const (
	deployedTag    = "@target:deployed"
	processOnlyTag = "@target:process-only"
)

// hostedProviderTag places a scenario in the hosted-provider run.
const hostedProviderTag = "@vcs-provider-integration"

func TestUnitDeployedFeaturesUseNoProcessOnlyStep(t *testing.T) {
	uses, err := harness.ProcessOnlyUses([]string{"features"}, deployedTag, areas)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range uses {
		t.Error(u)
	}
	selected, err := godog.TestSuite{Options: &godog.Options{Paths: []string{"features"}, Tags: deployedTag}}.RetrieveFeatures()
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, f := range selected {
		if len(f.Pickles) > 0 {
			files = append(files, filepath.ToSlash(f.Uri))
		}
	}
	for _, want := range []string{
		"features/authz/spaces.feature", "features/stacks/stacks.feature", "features/runs/tracked_repository.feature",
		"features/workers/private_pool.feature", "features/workers/cross_cloud_workers.feature", "features/vcs/sources.feature",
	} {
		if !slices.Contains(files, want) {
			t.Errorf("%s holds no %s scenario; the tagged features are %v", want, deployedTag, files)
		}
	}
}

func TestUnitProcessOnlyStepsIncludeTheOperatorKeyAndTheDatabase(t *testing.T) {
	steps := harness.ProcessOnlySteps(areas)
	for _, want := range []string{
		`^two infraweave servers, A and B, on one database, with an operator key$`,
		`^the noRole key is ([a-z0-9-]+) on the space "([^"]+)"(, with no message)?$`,
		`^the scenario's PostgreSQL database$`,
		`^the answer's pool token names the pool "(\w+)" and chains to the pool CA, its serial kept as "(\w+)"$`,
	} {
		if !slices.Contains(steps, want) {
			t.Errorf("%s is not process-only", want)
		}
	}
	for _, generic := range []string{
		`^two infraweave servers, A and B, on one database$`,
		`^the (accountAdmin|noRole|otherAccount|otherOrg|businessAdmin) key is exchanged through ([AB]) for token "(\w+)"$`,
	} {
		if slices.Contains(steps, generic) {
			t.Errorf("%s is process-only", generic)
		}
	}
}

func TestUnitAProcessOnlyStepIsNamedForItsScenario(t *testing.T) {
	uses, err := harness.ProcessOnlyUses([]string{filepath.Join("testdata", "deployed")}, "", areas)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"two infraweave servers, A and B, on one database, with an operator key",
		`the operator key is exchanged through A for token "op"`,
	}
	steps := make([]string, 0, len(uses))
	for _, u := range uses {
		steps = append(steps, u.Step)
		if u.Scenario != "An operator creates an organization" || !strings.Contains(u.String(), "uses the process-only step "+strconv.Quote(u.Step)) {
			t.Errorf("%v: not the operator's scenario, or not named", u)
		}
	}
	if !slices.Equal(steps, want) {
		t.Errorf("the process-only steps are %q; want the operator key's %q", steps, want)
	}
}

// probe names the probe a unit test runs the test binary for.
const probe = "INFRAWEAVE_ACCEPT_DEPLOYED_PROBE"

// rerun runs this test binary's test named run with env, and returns its
// output and whether it passed.
func rerun(t *testing.T, run string, env ...string) (string, bool) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), binary, "-test.run=^"+run+"$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err == nil
}

func TestUnitADeployedRunRefusesAProcessOnlyStepBeforeAnyScenarioStarts(t *testing.T) {
	out, passed := rerun(t, "TestUnitDeployedRunProbe", probe+"=1", harness.EnvNoDocker+"=1",
		harness.EnvFeatures+"="+filepath.Join("testdata", "deployed"), harness.EnvOut+"="+t.TempDir())
	want := `uses the process-only step "two infraweave servers, A and B, on one database, with an operator key"`
	if runtime.GOOS == "windows" {
		// Windows reports no owner-only mode, so the probe's key file is
		// refused before its run.
		want = "not a private (0600) regular file"
	}
	if passed || !strings.Contains(out, want) || strings.Contains(out, "scenario order seed") {
		t.Errorf("a deployed run of a process-only step:\n%s\nwant it refused before any scenario, naming %q", out, want)
	}
}

func TestUnitDeployedRunProbe(t *testing.T) {
	if os.Getenv(probe) == "" {
		t.Skip("the deployed run a unit test probes")
	}
	key := filepath.Join(t.TempDir(), "admin.json")
	if err := os.WriteFile(key, []byte(`{"id":"key","secret":"secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	target, err := harness.NewDeployed(t, "https://infraweave.test", nil, map[string]string{"accountAdmin": key})
	if err != nil {
		t.Fatal(err)
	}
	harness.RunFeatures(t, areas, harness.Run{Target: target, Report: "-"})
}

func TestUnitE2EFeaturesFailNamingTheMissingManifest(t *testing.T) {
	out, passed := rerun(t, "TestE2EFeatures", deployment.EnvManifest+"=", harness.EnvNoDocker+"=1")
	if passed || !strings.Contains(out, deployment.EnvManifest+" is not set") || strings.Contains(out, "--- SKIP") {
		t.Errorf("TestE2EFeatures without a manifest:\n%s\nwant a failure naming %s, never a skip", out, deployment.EnvManifest)
	}
	out, passed = rerun(t, "TestE2EFeatures", deployment.EnvManifest+"="+filepath.Join(t.TempDir(), "absent.json"),
		harness.EnvNoDocker+"=1")
	if passed || !strings.Contains(out, "read deployment manifest") || strings.Contains(out, "--- SKIP") {
		t.Errorf("TestE2EFeatures with an absent manifest:\n%s\nwant a failure naming the manifest", out)
	}
}

func TestUnitEveryHostedProviderScenarioIsDeployedOrNamedProcessOnly(t *testing.T) {
	selected, err := godog.TestSuite{Options: &godog.Options{Paths: []string{"features"}, Tags: hostedProviderTag}}.RetrieveFeatures()
	if err != nil {
		t.Fatal(err)
	}
	targets := map[string]int{}
	for _, f := range selected {
		for _, p := range f.Pickles {
			var tags []string
			for _, tag := range p.Tags {
				if tag.Name == deployedTag || tag.Name == processOnlyTag {
					tags = append(tags, tag.Name)
				}
			}
			if len(tags) != 1 {
				t.Errorf("%s: %q carries %q; a hosted-provider scenario carries exactly one of %s and %s",
					filepath.ToSlash(f.Uri), p.Name, tags, deployedTag, processOnlyTag)
				continue
			}
			targets[tags[0]]++
		}
	}
	if targets[deployedTag] == 0 || targets[processOnlyTag] == 0 {
		t.Errorf("the hosted-provider scenarios by target are %v; want some of each", targets)
	}
}

// crossCloudFeature is the feature file of the cross-cloud-workers
// capability profile.
const crossCloudFeature = "features/workers/cross_cloud_workers.feature"

// workerPoolCloudTag begins the tag naming the worker pool cloud a
// cross-cloud scenario attaches pools on.
const workerPoolCloudTag = "@worker-pool-cloud:"

func TestUnitCrossCloudWorkersFeatureUsesNoProcessOnlyStep(t *testing.T) {
	uses, err := harness.ProcessOnlyUses([]string{crossCloudFeature}, "", areas)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range uses {
		t.Error(u)
	}
	undefined, err := harness.UndefinedSteps([]string{crossCloudFeature}, areas)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range undefined {
		t.Errorf("%s: scenario %q uses the step %q, which no step definition matches", u.Feature, u.Scenario, u.Step)
	}
	probe := filepath.Join(t.TempDir(), "probe.feature")
	if err := os.WriteFile(probe, []byte("Feature: probe\n  Scenario: one\n    Given it answers 200\n    And no step reads this\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if undefined, err := harness.UndefinedSteps([]string{probe}, areas); err != nil || len(undefined) != 1 || undefined[0].Step != "no step reads this" {
		t.Errorf("the census of a feature with one undefined step = %v, %v", undefined, err)
	}
}

func TestUnitEveryCrossCloudScenarioNamesItsWorkerPoolCloud(t *testing.T) {
	features, err := godog.TestSuite{Options: &godog.Options{Paths: []string{crossCloudFeature}}}.RetrieveFeatures()
	if err != nil || len(features) != 1 {
		t.Fatalf("%s: %d features, %v", crossCloudFeature, len(features), err)
	}
	poolAPI := []string{
		"The worker API creates and removes a pool under the control plane",
		"The worker API denies pool creation to a space reader under the control plane",
		"The worker API refuses a malformed pool certificate request under the control plane",
	}
	clouds := map[string]int{}
	for _, p := range features[0].Pickles {
		var named []string
		for _, tag := range p.Tags {
			if cloud, ok := strings.CutPrefix(tag.Name, workerPoolCloudTag); ok {
				named = append(named, cloud)
			}
		}
		switch {
		case slices.Contains(poolAPI, p.Name) && len(named) != 0:
			t.Errorf("%q, a pool API scenario, names the worker pool clouds %v", p.Name, named)
		case slices.Contains(poolAPI, p.Name):
		case len(named) != 1 || !slices.Contains([]string{"aws", "azure", "gcp", "all"}, named[0]):
			t.Errorf("%q names the worker pool clouds %v; want exactly one of aws, azure, gcp and all", p.Name, named)
		default:
			clouds[named[0]]++
		}
	}
	for _, cloud := range []string{"aws", "azure", "gcp", "all"} {
		if clouds[cloud] == 0 {
			t.Errorf("no scenario names the worker pool cloud %s; by cloud %v", cloud, clouds)
		}
	}
}
