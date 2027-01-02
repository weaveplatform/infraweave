package changed_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/changed"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/graph"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// mod is the fixture module's import path.
const mod = "example.com/m/"

// fixtureCatalogue holds a gherkin capability profile placed in its own
// tag group on the Docker services, a go-packages one, and a deployed one
// that runs the parallel job partitions' @x gherkin feature scenarios.
var fixtureCatalogue = fstest.MapFS{
	capabilityprofile.PlacementFile: {Data: []byte("capabilityProfileTags:\n  - name: gherkin\n    tags: [\"@gherkin\"]\n" +
		"parallelJobPartitions:\n  - name: core\n    tags: [\"@x\"]\nfallbackParallelJobPartition: core\nnonPlacingTags: {prefixes: [], tags: []}\n")},
	"local-machine/gherkin.yaml": {Data: []byte("runTriggerCadence: nightly-if-changed\ntarget: process\n" +
		"provisionedTestInfrastructure: local-docker-services\nterraformRoots: [test/terraform/fixture]\n" +
		"gherkinPlacement: gherkin\ngherkinFeaturePath: features\n")},
	"local-machine/packages.yaml": {Data: []byte("runTriggerCadence: nightly-if-changed\nruns: go-packages\nprovisionedTestInfrastructure: local-testcontainers\n")},
	"local-machine/deployed.yaml": {Data: []byte("runTriggerCadence: nightly-if-changed\ntarget: deployed\n" +
		"provisionedTestInfrastructure: local-docker-services\nterraformRoots: [test/terraform/fixture]\n" +
		"gherkinTagExpression: \"@x\"\ngherkinFeaturePath: features\n")},
}

// fixtureTree is the fixture checkout's files: two feature files, a
// Terraform root naming a local module, and the go-packages test.
var fixtureTree = map[string]string{
	"test/acceptance/features/a/run.feature":   "Feature: run\n  @gherkin\n  Scenario: placed\n    Given x\n",
	"test/acceptance/features/a/other.feature": "Feature: other\n  @x\n  Scenario: core\n    Given x\n",
	"test/terraform/fixture/main.tf":           "module \"a\" {\n  source = \"../modules/a\"\n}\n",
	"test/terraform/modules/a/main.tf":         "resource \"terraform_data\" \"a\" {}\n",
	"internal/accpkg/acc_test.go":              "package accpkg\n\nimport \"testing\"\n\nfunc TestAccThing(t *testing.T) {}\n",
}

// fixturePackages are the module's packages: each import path below mod,
// its imports and its test imports and test files.
var fixturePackages = []struct {
	dir, name   string
	imports     []string
	testImports []string
	testGoFiles []string
	goFiles     []string
}{
	{dir: "test/acceptance", name: "acceptance", testImports: []string{"test/acceptance/steps"}},
	{dir: "test/acceptance/steps", name: "steps", imports: []string{"internal/thing"}},
	{dir: "internal/thing", name: "thing", goFiles: []string{"thing.go"}},
	{dir: "internal/devtools/lab/localdockerservices", name: "localdockerservices", imports: []string{"internal/infra"}},
	{dir: "internal/devtools/lab/localdockerservices/sub", name: "sub", imports: []string{"internal/subdep"}},
	{dir: "internal/devtools/lab/localtestcontainers", name: "localtestcontainers"},
	{dir: "internal/infra", name: "infra"},
	{dir: "internal/subdep", name: "subdep"},
	{dir: "cmd/infraweave", name: "main", imports: []string{"internal/server"}},
	{dir: "cmd/infraweavectl", name: "main", imports: []string{"internal/ctl"}},
	{dir: "internal/server", name: "server", goFiles: []string{"server.go"}},
	{dir: "internal/ctl", name: "ctl"},
	{dir: "internal/accpkg", name: "accpkg", testImports: []string{"internal/accdep"}, testGoFiles: []string{"acc_test.go"}},
	{dir: "internal/accdep", name: "accdep"},
	{dir: "internal/lonely", name: "lonely"},
}

// derivedFixture writes the fixture tree to a directory and returns it,
// with its catalogue, import graph and tree.
func derivedFixture(t *testing.T) (string, *capabilityprofile.Catalog, *graph.Graph, fstest.MapFS) {
	t.Helper()
	root := t.TempDir()
	tree := fstest.MapFS{}
	for name, body := range fixtureTree {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		tree[name] = &fstest.MapFile{Data: []byte(body)}
	}
	c, err := capabilityprofile.Parse(fixtureCatalogue)
	if err != nil {
		t.Fatal(err)
	}
	var list strings.Builder
	for _, p := range fixturePackages {
		if p.goFiles == nil {
			p.goFiles = []string{p.name + ".go"}
		}
		prefix := func(in []string) []string {
			out := make([]string, 0, len(in))
			for _, ip := range in {
				out = append(out, mod+ip)
			}
			return out
		}
		raw, err := json.Marshal(map[string]any{
			"ImportPath": mod + p.dir, "Name": p.name, "Dir": filepath.Join(root, filepath.FromSlash(p.dir)),
			"Module":  map[string]any{"Path": strings.TrimSuffix(mod, "/"), "Main": true},
			"GoFiles": p.goFiles, "Imports": prefix(p.imports), "TestImports": prefix(p.testImports), "TestGoFiles": p.testGoFiles,
		})
		if err != nil {
			t.Fatal(err)
		}
		list.Write(raw)
		list.WriteString("\n")
	}
	g, err := graph.Load(t.Context(), func(context.Context, string, []string, ...string) ([]byte, error) {
		return []byte(list.String()), nil
	}, root)
	if err != nil {
		t.Fatal(err)
	}
	return root, c, g, tree
}

// fixtureReads are main's recorded reads of the features' test binary and
// of the go-packages test.
var fixtureReads = &selection.Maps{Commit: passCommit, Reads: map[string]selection.Read{
	"test/acceptance": {Files: []string{"docs/read.md"}, Dirs: []string{"test/data"}},
	"internal/accpkg": {Files: []string{"testdata/shared.json"}},
}}

func inputs(t *testing.T, name string) changed.Derived {
	t.Helper()
	root, c, g, tree := derivedFixture(t)
	features, err := testselection.ReadFeatures(root, c.Placement())
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.Definition(capabilityprofile.HostingEnvironmentLocalMachine, name)
	if err != nil {
		t.Fatal(err)
	}
	in, err := changed.Inputs(c, g, features, tree, d, fixtureReads)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// has reports whether input came from rule.
func has(in changed.Derived, input, rule string) bool { return slices.Contains(in.Rules(input), rule) }

// Each rule contributes its inputs to a gherkin capability profile: its
// files and the placement, its root and the module that root names, the
// feature file it runs, what its test binary, its infrastructure's
// packages and the shipped binaries link, and what its test binary read.
func TestUnitInputsOfAGherkinCapabilityProfile(t *testing.T) {
	in := inputs(t, "gherkin")
	for input, rule := range map[string]string{
		"test/lab/hosting-environments/local-machine/gherkin.yaml": changed.RuleFiles,
		"test/lab/hosting-environments/gherkin-placement.yaml":     changed.RuleFiles,
		"test/terraform/fixture/":                                  changed.RuleRoots,
		"test/terraform/modules/a/":                                changed.RuleRoots,
		"test/acceptance/features/a/run.feature":                   changed.RuleFeatures,
		"go.mod":                                                   changed.RuleModules,
		mod + "test/acceptance":                                    changed.RuleTestBinary,
		mod + "test/acceptance/steps":                              changed.RuleTestBinary,
		mod + "internal/thing":                                     changed.RuleTestBinary,
		mod + "internal/devtools/lab/localdockerservices":          changed.RuleInfrastructure,
		mod + "internal/infra":                                     changed.RuleInfrastructure,
		mod + "internal/devtools/lab/localdockerservices/sub":      changed.RuleInfrastructure,
		mod + "internal/subdep":                                    changed.RuleInfrastructure,
		mod + "cmd/infraweavectl":                                  changed.RuleShipped,
		mod + "internal/ctl":                                       changed.RuleShipped,
		mod + "internal/server":                                    changed.RuleShipped,
		"docs/read.md":                                             changed.RuleReads,
		"test/data":                                                changed.RuleReads,
	} {
		if !has(in, input, rule) {
			t.Errorf("%s comes from %v; want %s", input, in.Rules(input), rule)
		}
	}
	if slices.Contains(in.Paths, "test/acceptance/features/a/other.feature") || slices.Contains(in.Packages, mod+"internal/lonely") {
		t.Errorf("an input nothing derives: %+v", in)
	}
	if has(in, mod+"internal/server", changed.RuleImages) || slices.Contains(in.Paths, "test/lab/hosting-environments/local-machine/environment.yaml") {
		t.Error("a process capability profile on the local machine reads the images' binary or an environment.yaml")
	}
	if !slices.Equal(in.TestBinaries, []string{mod + "test/acceptance"}) || !slices.Equal(in.Reads.Files, []string{"docs/read.md"}) {
		t.Errorf("test binaries %v, reads %+v; want the features' test binary and what it read", in.TestBinaries, in.Reads)
	}
}

// A go-packages capability profile's test binaries are the packages with a
// TestAcc test: what they link with their tests and read count, and no
// feature file, placement or shipped binary does.
func TestUnitInputsOfAGoPackagesCapabilityProfile(t *testing.T) {
	in := inputs(t, "packages")
	if !slices.Equal(in.TestBinaries, []string{mod + "internal/accpkg"}) || !has(in, mod+"internal/accdep", changed.RuleTestBinary) ||
		!has(in, mod+"internal/devtools/lab/localtestcontainers", changed.RuleInfrastructure) {
		t.Errorf("inputs %+v; want the TestAcc package, what it links and its infrastructure", in)
	}
	if !slices.Equal(in.Reads.Files, []string{"testdata/shared.json"}) {
		t.Errorf("reads %+v; want the TestAcc package's", in.Reads)
	}
	for _, p := range in.Paths {
		if strings.HasSuffix(p, ".feature") || strings.HasSuffix(p, capabilityprofile.PlacementFile) {
			t.Errorf("a go-packages capability profile reads %s", p)
		}
	}
	if len(in.Rules(mod+"internal/ctl")) > 0 || slices.Contains(in.Packages, mod+"test/acceptance") {
		t.Errorf("a go-packages capability profile reads the shipped binaries or the features: %v", in.Packages)
	}
}

// A capability profile that runs against a deployment reads the binary
// the server and worker images copy and what only it links, and not the
// other shipped binaries, which the harness does not run for it.
func TestUnitInputsOfADeployedCapabilityProfileHoldTheShippedBinaries(t *testing.T) {
	in := inputs(t, "deployed")
	for _, ip := range []string{mod + "cmd/infraweave", mod + "internal/server"} {
		if !has(in, ip, changed.RuleImages) || has(in, ip, changed.RuleShipped) {
			t.Errorf("%s comes from %v; want rule 4d alone", ip, in.Rules(ip))
		}
	}
	if slices.Contains(in.Packages, mod+"cmd/infraweavectl") || slices.Contains(in.Packages, mod+"internal/ctl") {
		t.Errorf("a deployed capability profile reads a binary the images do not copy: %v", in.Packages)
	}
	if !slices.Contains(in.Paths, "test/acceptance/features/a/other.feature") || slices.Contains(in.Paths, "test/acceptance/features/a/run.feature") {
		t.Errorf("paths %v; want the @x feature alone", in.Paths)
	}
}

// A root's local modules are inputs, followed transitively; a registry
// source is not, and a source that is not a literal or leaves the
// repository fails, naming its file.
func TestUnitInputsFollowLocalTerraformModules(t *testing.T) {
	c, err := capabilityprofile.Parse(fixtureCatalogue)
	if err != nil {
		t.Fatal(err)
	}
	root, _, g, _ := derivedFixture(t)
	features, err := testselection.ReadFeatures(root, c.Placement())
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.Definition(capabilityprofile.HostingEnvironmentLocalMachine, "gherkin")
	if err != nil {
		t.Fatal(err)
	}
	tree := func(fixture string) fstest.MapFS {
		return fstest.MapFS{
			"test/terraform/fixture/main.tf":   {Data: []byte(fixture)},
			"test/terraform/fixture/notes.md":  {Data: []byte("module \"x\" { source = \"./nowhere\" }\n")},
			"test/terraform/modules/a/main.tf": {Data: []byte("module \"b\" {\n  source = \"../b\"\n}\nmodule \"r\" {\n  source = \"hashicorp/r/aws\"\n}\n")},
			"test/terraform/modules/b/main.tf": {Data: []byte("module \"a\" {\n  source = \"../a\"\n}\n")},
		}
	}
	in, err := changed.Inputs(c, g, features, tree("module \"a\" {\n  source = \"../modules/a\"\n}\n"), d, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"test/terraform/fixture/", "test/terraform/modules/a/", "test/terraform/modules/b/"} {
		if !has(in, dir, changed.RuleRoots) {
			t.Errorf("%s is no input: %v", dir, in.Paths)
		}
	}
	if slices.ContainsFunc(in.Paths, func(p string) bool { return strings.Contains(p, "hashicorp") || strings.Contains(p, "nowhere") }) {
		t.Errorf("a registry source or a non-Terraform file is followed: %v", in.Paths)
	}
	for name, fixture := range map[string]string{
		"not a literal":         "module \"a\" {\n  source = \"${var.base}/a\"\n}\n",
		"leaves the repository": "module \"a\" {\n  source = \"../../../../../outside\"\n}\n",
		"does not parse":        "module \"a\" {\n",
	} {
		_, err := changed.Inputs(c, g, features, tree(fixture), d, nil)
		if !errors.Is(err, changed.ErrDerive) || !strings.Contains(err.Error(), "test/terraform/fixture/main.tf") {
			t.Errorf("%s: %v; want an error naming the file", name, err)
		}
	}
	if _, err := changed.Inputs(c, g, features, fstest.MapFS{}, d, nil); !errors.Is(err, changed.ErrDerive) {
		t.Errorf("a missing root: %v", err)
	}
}

// derivedWorld is a world whose tools derive from the fixture.
func derivedWorld(t *testing.T) *world {
	t.Helper()
	root, c, g, _ := derivedFixture(t)
	w := passing()
	w.root, w.catalog, w.graph, w.reads = root, c, g, fixtureReads
	return w
}

func derivedSettings(name string) changed.Settings {
	return changed.Settings{Workflow: "nightly.yml", Job: "postgres-next", HostingEnvironment: "local-machine", CapabilityProfile: name}
}

var mainPass = changed.Pass{Commit: passCommit, Run: 20, URL: "https://example.test/runs/20"}

// A capability profile with no last pass on main runs, as does one whose
// inputs cannot be derived because main recorded no reads.
func TestUnitDecideRunsWhenTheLastPassRecordedNothing(t *testing.T) {
	w := derivedWorld(t)
	w.runs = `{"workflow_runs": []}`
	d, err := changed.Run(t.Context(), derivedSettings("gherkin"), w.tools())
	if err != nil || !d.Run || d.Pass != nil || !strings.Contains(d.Reasons[0], "none of the newest") {
		t.Errorf("no pass: %+v, %v; want a run", d, err)
	}
	w = derivedWorld(t)
	w.readsErr = errFake
	d, err = changed.Decide(t.Context(), derivedSettings("gherkin"), mainPass, w.tools())
	if err != nil || !d.Run || len(d.Reasons) != 1 || !strings.Contains(d.Reasons[0], "main's recorded reads") {
		t.Errorf("no reads: %+v, %v; want a run naming main's recorded reads", d, err)
	}
}

// Changes outside every derived input leave nothing to run.
func TestUnitDecideSkipsWhenNoDerivedInputChanged(t *testing.T) {
	w := derivedWorld(t)
	w.changed = []string{
		"docs/testing/README.md", "internal/lonely/lonely.go",
		"test/lab/hosting-environments/local-machine/deployed.yaml", "test/terraform/modules/c/main.tf",
	}
	d, err := changed.Decide(t.Context(), derivedSettings("gherkin"), mainPass, w.tools())
	if err != nil || d.Run || len(d.Reasons) != 0 {
		t.Errorf("Decide = %+v, %v; want nothing to run", d, err)
	}
	// A feature the run does not place still lies in the directory of its
	// test binary's package, every file of which counts.
	w.changed = []string{"test/acceptance/features/a/other.feature"}
	d, err = changed.Decide(t.Context(), derivedSettings("gherkin"), mainPass, w.tools())
	if err != nil || !d.Run || len(d.Reasons) != 1 || !strings.Contains(d.Reasons[0], changed.RuleTestBinary) {
		t.Errorf("Decide of an unplaced feature = %+v, %v; want rule 4a", d, err)
	}
}

// Each derived input that changed runs the job, and the reason names the
// changed path and the rule that matched it.
func TestUnitDecideNamesTheRuleThatMatched(t *testing.T) {
	for path, rule := range map[string]string{
		"test/lab/hosting-environments/local-machine/gherkin.yaml": changed.RuleFiles,
		"test/terraform/modules/a/main.tf":                         changed.RuleRoots,
		"test/acceptance/features/a/run.feature":                   changed.RuleFeatures,
		"test/acceptance/acceptance_test.go":                       changed.RuleTestBinary,
		"internal/thing/thing.go":                                  changed.RuleTestBinary,
		"go.sum":                                                   changed.RuleModules,
		"internal/subdep/subdep.go":                                changed.RuleInfrastructure,
		"internal/ctl/ctl.go":                                      changed.RuleShipped,
		"test/data/rows.json":                                      changed.RuleReads,
	} {
		w := derivedWorld(t)
		w.changed = []string{path}
		d, err := changed.Decide(t.Context(), derivedSettings("gherkin"), mainPass, w.tools())
		if err != nil || !d.Run || !slices.ContainsFunc(d.Reasons, func(r string) bool {
			return strings.HasPrefix(r, "changed "+path+" ") && strings.HasSuffix(r, "("+rule+")")
		}) {
			t.Errorf("%s: %+v, %v; want a reason naming it and %s", path, d, err, rule)
		}
	}
	w := derivedWorld(t)
	w.changed = []string{"internal/thing/thing_test.go"}
	if d, _ := changed.Decide(t.Context(), derivedSettings("gherkin"), mainPass, w.tools()); d.Run {
		t.Errorf("a linked package's own test changed: %+v; only its sources are inputs", d)
	}
}

// A pass that is a commit without a run decides a deployed capability
// profile from the rules that read no run: its files, its features, what
// its test binary, its infrastructure and the images' binary link, and
// what main recorded.
func TestUnitDecideAcceptsAPassWithoutARun(t *testing.T) {
	commit := changed.Pass{Commit: passCommit}
	for path, rule := range map[string]string{
		"test/lab/hosting-environments/local-machine/deployed.yaml": changed.RuleFiles,
		"test/acceptance/features/a/other.feature":                  changed.RuleFeatures,
		"test/acceptance/steps/steps.go":                            changed.RuleTestBinary,
		"internal/infra/infra.go":                                   changed.RuleInfrastructure,
		"internal/server/server.go":                                 changed.RuleImages,
		"docs/read.md":                                              changed.RuleReads,
	} {
		w := derivedWorld(t)
		w.changed = []string{path}
		d, err := changed.Decide(t.Context(), derivedSettings("deployed"), commit, w.tools())
		if err != nil || !d.Run || d.Pass == nil || d.Pass.Run != 0 || !strings.Contains(strings.Join(d.Reasons, "; "), rule) {
			t.Errorf("%s: %+v, %v; want a run by %s", path, d, err, rule)
		}
		if slices.ContainsFunc(w.ghCalls, func(c string) bool { return strings.Contains(c, "/runs/") }) {
			t.Errorf("%s: a pass without a run read a run: %v", path, w.ghCalls)
		}
	}
	w := derivedWorld(t)
	w.changed = []string{"internal/ctl/ctl.go"}
	if d, err := changed.Decide(t.Context(), derivedSettings("deployed"), commit, w.tools()); err != nil || d.Run {
		t.Errorf("a binary the images do not copy changed: %+v, %v; want nothing to run", d, err)
	}
}

// Every input the derivation cannot establish runs the job, naming it.
func TestUnitDecideRunsWhatItCannotDerive(t *testing.T) {
	badFeature := func(t *testing.T, w *world, _ *changed.Settings) {
		t.Helper()
		p := filepath.Join(w.root, "test", "acceptance", "features", "a", "bad.feature")
		if err := os.WriteFile(p, []byte("Feature: bad\n  @unlisted\n  Scenario: s\n    Given x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		edit func(*testing.T, *world, *changed.Settings)
		want string
	}{
		"catalogue":         {func(_ *testing.T, w *world, _ *changed.Settings) { w.catalogErr = errFake }, "the catalogue"},
		"unknown profile":   {func(_ *testing.T, _ *world, s *changed.Settings) { s.CapabilityProfile = "nothing" }, "unknown capability profile"},
		"graph":             {func(_ *testing.T, w *world, _ *changed.Settings) { w.graphErr = errFake }, "the import graph"},
		"checkout":          {func(_ *testing.T, w *world, _ *changed.Settings) { w.rootErr = errFake }, "the checkout"},
		"tree":              {func(_ *testing.T, w *world, _ *changed.Settings) { w.root = filepath.Join(w.root, "missing") }, "the derivation"},
		"features unparsed": {badFeature, "the feature files"},
	} {
		w := derivedWorld(t)
		w.changed = []string{"docs/x.md"}
		s := derivedSettings("gherkin")
		c.edit(t, w, &s)
		d, err := changed.Decide(t.Context(), s, mainPass, w.tools())
		if err != nil || !d.Run || !strings.Contains(strings.Join(d.Reasons, "; "), c.want) {
			t.Errorf("%s: %+v, %v; want a run naming %q", name, d, err, c.want)
		}
	}
}

// A capability profile derives its inputs: hand-listed packages, paths or
// parallel job partitions beside it, or one selector without the other,
// are refused.
func TestUnitChangedRefusesHandListedInputsWithACapabilityProfile(t *testing.T) {
	for name, edit := range map[string]func(*changed.Settings){
		"packages":                func(s *changed.Settings) { s.Packages = []string{"./internal/..."} },
		"paths":                   func(s *changed.Settings) { s.Paths = []string{"docs/"} },
		"parallel job partitions": func(s *changed.Settings) { s.ParallelJobPartitions = []string{"core"} },
		"no hosting":              func(s *changed.Settings) { s.HostingEnvironment = "" },
		"no profile":              func(s *changed.Settings) { s.CapabilityProfile = "" },
	} {
		s := derivedSettings("gherkin")
		edit(&s)
		if _, err := changed.Run(t.Context(), s, derivedWorld(t).tools()); !errors.Is(err, changed.ErrSettings) {
			t.Errorf("%s: %v; want ErrSettings", name, err)
		}
		if _, err := changed.Decide(t.Context(), s, mainPass, derivedWorld(t).tools()); !errors.Is(err, changed.ErrSettings) {
			t.Errorf("%s: Decide %v; want ErrSettings", name, err)
		}
	}
}

// The runs are asked for on main, and a newer successful run of another
// head branch, such as a cloud-run/ branch's, is never the pass.
func TestUnitLastPassReadsRunsOfMainOnly(t *testing.T) {
	w := passing()
	w.runs = `{"workflow_runs": [
		{"id": 40, "head_branch": "cloud-run/fix", "head_sha": "4444444444444444444444444444444444444444"},
		{"id": 20, "head_branch": "main", "head_sha": "` + passCommit + `", "html_url": "https://example.test/runs/20"}]}`
	w.jobs[40] = `{"jobs": [{"name": "postgres-next", "conclusion": "success"}]}`
	pass, err := changed.LastPass(t.Context(), w.tools().GH, "nightly.yml", "postgres-next", "")
	if err != nil || pass == nil || pass.Run != 20 || pass.Commit != passCommit {
		t.Fatalf("LastPass = %+v, %v; want main's run 20", pass, err)
	}
	if !strings.Contains(w.ghCalls[0], "-f branch=main") || slices.ContainsFunc(w.ghCalls, func(c string) bool { return strings.Contains(c, "runs/40/") }) {
		t.Errorf("gh calls %v; want main's runs alone", w.ghCalls)
	}
}

// The output names the decision under the key, run by default.
func TestUnitChangedAppendsTheDecisionUnderItsKey(t *testing.T) {
	output := filepath.Join(t.TempDir(), "github-output")
	s := derivedSettings("gherkin")
	s.Output, s.Key = output, "gherkin"
	w := derivedWorld(t)
	w.changed = []string{"internal/thing/thing.go"}
	if _, err := run(t, s, w); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, output)
	if err != nil || string(raw) != "gherkin=true\nlast-pass="+passCommit+"\n" {
		t.Errorf("output %q, %v", raw, err)
	}
}

// realInputs derives the inputs of a capability profile of the embedded
// catalogue from the repository's tree and import graph, with no recorded
// read.
func realInputs(t *testing.T, hostingEnvironment, name string) (changed.Derived, *graph.Graph) {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	root := repofiles.Root(t)
	g, err := graph.Load(t.Context(), graph.Go, root)
	if err != nil {
		t.Fatal(err)
	}
	features, err := testselection.ReadFeatures(root, c.Placement())
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.Definition(hostingEnvironment, name)
	if err != nil {
		t.Fatal(err)
	}
	in, err := changed.Inputs(c, g, features, repofiles.FS(t, "."), d, nil)
	if err != nil {
		t.Fatal(err)
	}
	return in, g
}

// A cloud capability profile reads its environment's roots, from its
// environment.yaml, and the shipped worker module those roots source.
func TestUnitInputsOfACloudCapabilityProfileReadItsEnvironmentsRoots(t *testing.T) {
	in, _ := realInputs(t, "aws", "cross-cloud-workers")
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	env, err := c.Environment("aws")
	if err != nil {
		t.Fatal(err)
	}
	if env.ManagedCloudPlatform == nil || len(env.ManagedCloudPlatform.Roots) == 0 {
		t.Fatal("aws/environment.yaml names no managed cloud platform root")
	}
	want := make([]string, 0, 2+len(env.ManagedCloudPlatform.Roots))
	want = append(want, "deploy/terraform/modules/workers/aws/", "test/lab/hosting-environments/aws/environment.yaml")
	for _, r := range env.ManagedCloudPlatform.Roots {
		want = append(want, r.Path+"/")
	}
	for _, p := range want {
		if !slices.Contains(in.Paths, p) {
			t.Errorf("the inputs of aws/cross-cloud-workers lack %s: %v", p, in.Paths)
		}
	}
	if !slices.ContainsFunc(in.Packages, func(ip string) bool { return has(in, ip, changed.RuleImages) }) {
		t.Error("no package the images' binary links is an input")
	}
}

// The inputs the vcs workflow listed by hand, kept here as it listed them,
// are each derived from vcs-provider-integration's capability profile file
// with no recorded read: what cmd/infraweave links of ./internal/vcs/...
// by rule 4c, the infrastructure's packages by rule 4b, the steps and
// vcslive by rule 4a, the features, the file and the roots.
func TestUnitDerivedInputsCoverTheFormerVCSList(t *testing.T) {
	in, g := realInputs(t, capabilityprofile.HostingEnvironmentLocalMachine, "vcs-provider-integration")
	packages := map[string]string{
		"./internal/vcs/...":                             changed.RuleShipped,
		"./internal/devtools/lab/hostedvcsproviders/...": changed.RuleInfrastructure,
		"./test/acceptance/internal/steps/vcs/...":       changed.RuleTestBinary,
		"./test/lab/vcslive/...":                         changed.RuleTestBinary,
	}
	links := func(dir string, tests bool) map[string]string {
		p := g.InDir(dir)
		if p == nil {
			t.Fatalf("the import graph has no %s", dir)
		}
		return g.Links(p.ImportPath, tests, nil)
	}
	// Rule 4c and 4a reach the packages of a pattern that cmd/infraweave and
	// the features' test binary link; rule 4b reaches every package below
	// the infrastructure's directory.
	linked := map[string]map[string]string{
		changed.RuleShipped:    links("cmd/infraweave", false),
		changed.RuleTestBinary: links(testselection.AcceptanceDir, true),
	}
	for pattern, rule := range packages {
		dir := strings.TrimSuffix(strings.TrimPrefix(pattern, "./"), "/...")
		matched := 0
		for _, p := range g.Packages() {
			if p.Dir != dir && !strings.HasPrefix(p.Dir, dir+"/") {
				continue
			}
			if l, ok := linked[rule]; ok {
				if _, in := l[p.ImportPath]; !in {
					continue
				}
			}
			matched++
			if !has(in, p.ImportPath, rule) {
				t.Errorf("%s (of %s) comes from %v; want %s", p.ImportPath, pattern, in.Rules(p.ImportPath), rule)
			}
		}
		if matched == 0 {
			t.Errorf("%s matches no package the rule derives", pattern)
		}
	}
	for _, prefix := range []string{
		"test/acceptance/features/vcs/",
		"test/lab/hosting-environments/local-machine/vcs-provider-integration.yaml",
		"test/terraform/hosted-vcs-providers/",
	} {
		if !slices.ContainsFunc(in.Paths, func(p string) bool { return strings.HasPrefix(p, prefix) }) {
			t.Errorf("no derived path is under %s: %v", prefix, in.Paths)
		}
	}
}

// A bootstrapped-cloud-resources capability profile's test binaries are
// its own packages alone, never every package with TestAcc tests, and its
// inputs hold its file, its hosting environment's file, its root and its
// infrastructure's package; a package the import graph lacks fails.
func TestUnitInputsOfABootstrappedCapabilityProfileAreItsOwnPackages(t *testing.T) {
	in, g := realInputs(t, "aws", "object-storage-drivers")
	s3 := g.InDir("internal/platform/objectstore/s3")
	if s3 == nil {
		t.Fatal("the import graph has no internal/platform/objectstore/s3")
	}
	if !slices.Equal(in.TestBinaries, []string{s3.ImportPath}) {
		t.Errorf("the test binaries are %v; want %s alone", in.TestBinaries, s3.ImportPath)
	}
	for _, p := range []string{
		"test/lab/hosting-environments/aws/object-storage-drivers.yaml", "test/lab/hosting-environments/aws/environment.yaml",
		"test/terraform/cloud/objectstore/aws/", "go.mod",
	} {
		if !slices.Contains(in.Paths, p) {
			t.Errorf("the inputs lack %s: %v", p, in.Paths)
		}
	}
	if !has(in, s3.ImportPath, changed.RuleTestBinary) ||
		!slices.ContainsFunc(in.Packages, func(ip string) bool {
			return strings.HasSuffix(ip, "/cloudresources") && has(in, ip, changed.RuleInfrastructure)
		}) {
		t.Errorf("the packages lack the driver or the infrastructure: %v", in.Packages)
	}
	if acc := g.InDir(testselection.AcceptanceDir); acc == nil || slices.Contains(in.Packages, acc.ImportPath) {
		t.Errorf("the drivers' inputs hold the acceptance features' test binary: %v", in.Packages)
	}

	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.Definition("aws", "object-storage-drivers")
	if err != nil {
		t.Fatal(err)
	}
	d.Packages = []capabilityprofile.Package{{Path: "./internal/nowhere", Run: "^TestE2EX$"}}
	if _, err := changed.Inputs(c, g, nil, repofiles.FS(t, "."), d, nil); !errors.Is(err, changed.ErrDerive) || !strings.Contains(err.Error(), "./internal/nowhere") {
		t.Errorf("a package the graph lacks: %v", err)
	}
}
