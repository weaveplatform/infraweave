package ci

import (
	"io/fs"
	"path"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// testdata is the fixtures' directory from the repository's root.
const testdata = "internal/devtools/lab/ci/testdata"

// fixtureGateJobs are the gate jobs of testdata/valid/gate.yml.
var fixtureGateJobs = []plan.GateJob{
	{Job: "plan"},
	{Job: "unit", Output: plan.OutputGoTests},
	{Job: "product-feature-acceptance", Output: plan.OutputParallelJobPartitionsAny},
	{Job: "go-acceptance-packages", Output: plan.OutputGoTests},
	{Job: "local-machine-capability-profile", Output: plan.OutputCapabilityProfilesAny},
	{Job: "deployed-server-journeys", Output: plan.OutputDeployedServerJourneys},
	{Job: "fips-only"},
	{Job: "parity", Output: plan.OutputEverything},
	{Job: "coverage"},
	{Job: "maps"},
}

// fixtureConfig holds testdata/valid to testdata/catalogue.
func fixtureConfig(t *testing.T) *config {
	t.Helper()
	c, err := capabilityprofile.Parse(repofiles.FS(t, testdata+"/catalogue"))
	if err != nil {
		t.Fatal(err)
	}
	return &config{
		catalog: c, gateJobs: fixtureGateJobs,
		planOutputs: []string{
			plan.OutputEverything, plan.OutputMaps, plan.OutputParallelJobPartitions, plan.OutputParallelJobPartitionsAny,
			plan.OutputFIPS, plan.OutputFIPSPartitions, plan.OutputFIPSPartitionsAny, plan.OutputCapabilityProfiles,
			plan.OutputCapabilityProfilesAny, plan.OutputDeployedServerJourneys, plan.OutputGoTests, plan.OutputSkippable,
		},
		ownWorkflows:            map[string]string{"local-machine/own": "own.yml"},
		pullRequestWorkflows:    []string{"gate.yml", "own.yml"},
		scheduleExempt:          []string{"cloud.yml"},
		unsettled:               []string{"unsettled.yml"},
		timingsWorkflows:        []string{"nightly.yml"},
		versionControlProviders: []string{"github", "gitlab"},
		testedWorkflows:         []string{"gate.yml", "own.yml", "cloud.yml"},
		exact: exactValues{
			coverPaths:        map[string]string{"product-feature-acceptance": "cover/accept", "go-acceptance-packages": "cover/go-acceptance-packages"},
			runDirectories:    map[string]string{"product-feature-acceptance": `"$RUNNER_TEMP/lab"`, "go-acceptance-packages": `"$RUNNER_TEMP/lab"`, "fips-tests": `"$RUNNER_TEMP/lab"`},
			packNames:         map[string]string{"unit": "unit", "go-acceptance-packages": "native", "fips-unit": "unit", "fips-tests": "${{ matrix.shard }}"},
			progressDirectory: "test/acceptance/out",
			parityPattern:     "cover-local-machine-product-feature-acceptance-*",
			absentWorkflows:   []string{"auto-merge.yml"},
		},
	}
}

// breakage replaces old, which occurs once in a file of testdata/valid,
// with new; with old empty it adds the file, holding new.
type breakage struct{ file, old, new string }

// fixture loads testdata/valid with each breakage made.
func fixture(t *testing.T, breaks ...breakage) *Workflows {
	t.Helper()
	dir := repofiles.FS(t, path.Join(testdata, "valid"))
	entries, err := fs.ReadDir(dir, ".")
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, e := range entries {
		raw, err := fs.ReadFile(dir, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = &fstest.MapFile{Data: []byte(strings.ReplaceAll(string(raw), "\r\n", "\n"))}
	}
	for _, b := range breaks {
		if b.old == "" {
			if _, ok := files[b.file]; ok {
				t.Fatalf("%s already exists", b.file)
			}
			files[b.file] = &fstest.MapFile{Data: []byte(b.new)}
			continue
		}
		f, ok := files[b.file]
		if !ok || strings.Count(string(f.Data), b.old) != 1 {
			t.Fatalf("%s does not hold %q once", b.file, b.old)
		}
		f.Data = []byte(strings.Replace(string(f.Data), b.old, b.new, 1))
	}
	w, err := Load(files)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// holds checks that rule finds nothing in testdata/valid and, with the
// breakages made, finds what each of want says.
func holds(t *testing.T, rule string, breaks []breakage, want ...string) {
	t.Helper()
	cfg := fixtureConfig(t)
	for _, f := range check(fixture(t), cfg, rule) {
		t.Errorf("the valid fixture: %s", f)
	}
	got := check(fixture(t, breaks...), cfg, rule)
	if len(got) == 0 {
		t.Fatalf("the broken fixture passes %s", rule)
	}
	var all strings.Builder
	for _, f := range got {
		all.WriteString(f.String() + "\n")
	}
	for _, w := range want {
		if !strings.Contains(all.String(), w) {
			t.Errorf("no finding says %q; the findings:\n%s", w, all.String())
		}
	}
}

func TestUnitTheValidFixturePassesEveryRule(t *testing.T) {
	for _, f := range check(fixture(t), fixtureConfig(t), Rules()...) {
		t.Error(f)
	}
}
