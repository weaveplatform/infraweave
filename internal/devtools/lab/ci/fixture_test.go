package ci

import (
	"io/fs"
	"path"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// testdata is the fixtures' directory from the repository's root.
const testdata = "internal/devtools/lab/ci/testdata"

// fixtureGateJobs are the gate jobs of testdata/valid/gate.yml.
var fixtureGateJobs = []testselection.GateJob{
	{Job: "test-selection"},
	{Job: "docs"},
	{Job: "unit", Output: testselection.OutputGoTests},
	{Job: "product-feature-acceptance", Output: testselection.OutputParallelJobPartitionsAny},
	{Job: "go-acceptance-packages", Output: testselection.OutputGoAcceptance},
	{Job: "local-machine-capability-profile", Output: testselection.OutputCapabilityProfilesAny},
	{Job: "deployed-server-journeys", Output: testselection.OutputDeployedServerJourneys},
	{Job: "fips-only", Output: testselection.OutputFIPS},
	{Job: "parity", Output: testselection.OutputEverything},
	{Job: "coverage", Output: testselection.OutputRecordsCoverage},
	{Job: "maps", Output: testselection.OutputRecordsReads},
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
		selectionOutputs: []string{
			testselection.OutputEverything, testselection.OutputMaps, testselection.OutputParallelJobPartitions, testselection.OutputParallelJobPartitionsAny,
			testselection.OutputFIPS, testselection.OutputFIPSPartitions, testselection.OutputFIPSPartitionsAny, testselection.OutputCapabilityProfiles,
			testselection.OutputCapabilityProfilesAny, testselection.OutputDeployedServerJourneys, testselection.OutputGoTests, testselection.OutputGoTestsMode,
			testselection.OutputGoTestsPackages, testselection.OutputUnitSystems, testselection.OutputGoAcceptance, testselection.OutputRecordsCoverage,
			testselection.OutputRecordsReads, testselection.OutputSkippable,
		},
		pullRequestWorkflows:    []string{"gate.yml"},
		scheduleExempt:          []string{"cloud.yml"},
		unsettled:               []unsettledJob{{file: "unsettled.yml", job: "stress"}},
		timingsWorkflows:        []string{"nightly.yml"},
		versionControlProviders: []string{"github", "gitlab"},
		testedWorkflows:         []string{"gate.yml", "cloud.yml"},
		publishWorkflow:         "publish.yml",
		exact:                   gateExact,
	}
}

// breakage replaces old, which occurs once in a file of testdata/valid,
// or of testdata/actions when the file starts with actions/, with new;
// with old empty it adds the file, holding new.
type breakage struct{ file, old, new string }

// fixture loads testdata/valid and the actions of testdata/actions with
// each breakage made.
func fixture(t *testing.T, breaks ...breakage) *Workflows {
	t.Helper()
	workflows, actions := fstest.MapFS{}, fstest.MapFS{}
	for dir, into := range map[string]fstest.MapFS{"valid": workflows, "actions": actions} {
		src := repofiles.FS(t, path.Join(testdata, dir))
		if err := fs.WalkDir(src, ".", func(name string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			raw, err := fs.ReadFile(src, name)
			if err != nil {
				return err //nolint:wrapcheck // the test fails naming it
			}
			into[name] = &fstest.MapFile{Data: []byte(strings.ReplaceAll(string(raw), "\r\n", "\n"))}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range breaks {
		files := workflows
		if name, ok := strings.CutPrefix(b.file, "actions/"); ok {
			files, b.file = actions, name
		}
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
	w, err := Load(workflows)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.LoadActions(actions); err != nil {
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
