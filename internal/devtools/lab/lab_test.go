package lab

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

func run(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(context.Background(), args, &out, &errOut)
	return out.String(), errOut.String(), code
}

// matrix prints every parallel job partition, and matrix --fips the
// go-acceptance-packages shard before them, byte for byte as the golden files hold them.
func TestUnitMatrixMatchesTheGoldenFiles(t *testing.T) {
	for golden, args := range map[string][]string{
		"matrix-parallel-job-partitions.json": {"matrix", "parallel-job-partitions"},
		"matrix-fips.json":                    {"matrix", "parallel-job-partitions", "--fips"},
	} {
		want, err := repofiles.Read(t, filepath.Join("internal/devtools/lab/testdata", golden))
		if err != nil {
			t.Fatal(err)
		}
		out, errOut, code := run(t, args...)
		if code != 0 || out != string(want) {
			t.Errorf("%v printed %q (%d, %s); want %q", args, out, code, errOut, want)
		}
	}
}

// writeSelection writes p as the test selection file matrix --test-selection reads.
func writeSelection(t *testing.T, p testselection.Selection) string {
	t.Helper()
	p.Schema = testselection.Schema
	file := filepath.Join(t.TempDir(), "test-selection.json")
	var b bytes.Buffer
	if err := p.WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// --test-selection keeps each parallel job partition the test selection names, as a shard
// that runs it whole and lists no features; under --fips it keeps nothing
// unless the test selection selects FIPS, and then go-acceptance-packages beside
// those parallel job partitions. A test selection that selects everything keeps
// every shard.
func TestUnitMatrixListsWholeParallelJobPartitions(t *testing.T) {
	entry := func(name string) testselection.Entry {
		return testselection.Entry{Name: name, Reasons: []string{"changed"}}
	}
	features := testselection.FeaturesSection{ParallelJobPartitions: []testselection.Entry{entry("core"), entry("runs")}}
	narrow := writeSelection(t, testselection.Selection{
		Features: features,
		FIPS:     testselection.Verdict{Selected: true, Reasons: []string{"changed internal/x/x.go, whose package imports crypto/sha256"}},
	})
	out, errOut, code := run(t, "matrix", "parallel-job-partitions", "--test-selection", narrow)
	want := `{"include":[{"shard":"runs","capabilityProfile":"product-feature-acceptance","parallelJobPartition":"runs","timeout":75},` +
		`{"shard":"core","capabilityProfile":"product-feature-acceptance","parallelJobPartition":"core","timeout":75}]}` + "\n"
	if code != 0 || out != want {
		t.Errorf("matrix --test-selection = %q (%d, %s); want %q", out, code, errOut, want)
	}
	if strings.Contains(out, `"features"`) {
		t.Errorf("matrix --test-selection lists features: %q", out)
	}
	out, _, _ = run(t, "matrix", "parallel-job-partitions", "--fips", "--test-selection", narrow)
	if !strings.HasPrefix(out, `{"include":[{"shard":"go-acceptance-packages","capabilityProfile":"go-acceptance-packages","timeout":75},{"shard":"runs"`) {
		t.Errorf("matrix --fips --test-selection = %q", out)
	}
	noFIPS := writeSelection(t, testselection.Selection{Features: features, FIPS: testselection.Verdict{Reasons: []string{}, Reason: "no crypto"}})
	if out, _, code := run(t, "matrix", "parallel-job-partitions", "--fips", "--test-selection", noFIPS); code != 0 || out != `{"include":[]}`+"\n" {
		t.Errorf("matrix --fips with FIPS not selected = %q (%d)", out, code)
	}
	if out, _, _ := run(t, "matrix", "parallel-job-partitions", "--test-selection", noFIPS); out != want {
		t.Errorf("matrix --test-selection without FIPS = %q", out)
	}
	none := writeSelection(t, testselection.Selection{FIPS: testselection.Verdict{Selected: true, Reasons: []string{"changed"}}})
	if out, _, code := run(t, "matrix", "parallel-job-partitions", "--test-selection", none); code != 0 || out != `{"include":[]}`+"\n" {
		t.Errorf("matrix --test-selection of nothing = %q (%d)", out, code)
	}
	if out, _, code := run(
		t,
		"matrix", "parallel-job-partitions",
		"--fips",
		"--test-selection",
		none,
	); code != 0 ||
		out != `{"include":[{"shard":"go-acceptance-packages","capabilityProfile":"go-acceptance-packages","timeout":75}]}`+"\n" {
		t.Errorf("matrix --fips --test-selection of FIPS alone = %q (%d)", out, code)
	}
	all := writeSelection(t, testselection.Selection{Everything: &testselection.Everything{Rule: testselection.RulePath, Detail: "changed go.mod"}})
	golden, err := repofiles.Read(t, filepath.Join("internal/devtools/lab/testdata", "matrix-fips.json"))
	if err != nil {
		t.Fatal(err)
	}
	if out, _, _ := run(t, "matrix", "parallel-job-partitions", "--fips", "--test-selection", all); out != string(golden) {
		t.Errorf("matrix --fips with everything = %q", out)
	}
	t.Setenv("INFRAWEAVE_LAB_MATRIX_TEST_SELECTION", narrow)
	if out, _, _ := run(t, "matrix", "parallel-job-partitions"); out != want {
		t.Errorf("INFRAWEAVE_LAB_MATRIX_TEST_SELECTION is not matrix.test-selection: %q", out)
	}
	if _, errOut, code := run(
		t,
		"matrix",
		"parallel-job-partitions",
		"--test-selection",
		filepath.Join(t.TempDir(), "missing.json"),
	); code != 1 ||
		!strings.Contains(errOut, "test selection file") {
		t.Errorf("a missing test selection: %d %s", code, errOut)
	}
}

// matrix alone names its subcommands and fails; --names prints the
// parallel job partitions a test selection keeps, one per line.
func TestUnitMatrixNeedsASubcommand(t *testing.T) {
	if _, errOut, code := run(t, "matrix"); code != 1 ||
		!strings.Contains(errOut, "parallel-job-partitions, capability-profiles, version-control-providers, chat-services, postgres-next, stress, vendors-upstream") {
		t.Errorf("matrix alone: %d %s", code, errOut)
	}
	narrow := writeSelection(t, testselection.Selection{Features: testselection.FeaturesSection{ParallelJobPartitions: []testselection.Entry{{Name: "core"}, {Name: "runs"}}}})
	if out, errOut, code := run(t, "matrix", "parallel-job-partitions", "--names", "--test-selection", narrow); code != 0 || out != "runs\ncore\n" {
		t.Errorf("--names --test-selection = %q (%d, %s)", out, code, errOut)
	}
	if out, _, _ := run(t, "matrix", "parallel-job-partitions", "--names", "--fips"); strings.Contains(out, "go-acceptance-packages") {
		t.Errorf("--names --fips lists the go-acceptance-packages shard: %q", out)
	}
}

// postgres-next prints the nightly next-PostgreSQL run's matrix from the
// files that declare postgresNext, and its jobs one per line.
func TestUnitPostgresNextMatrixCommand(t *testing.T) {
	out, errOut, code := run(t, "matrix", "postgres-next")
	if want := `{"include":[{"capabilityProfile":"go-acceptance-packages"},` +
		`{"capabilityProfile":"product-feature-acceptance","parallelJobPartition":"core"},` +
		`{"capabilityProfile":"product-feature-acceptance","parallelJobPartition":"identity"}]}` + "\n"; code != 0 || out != want {
		t.Errorf("postgres-next = %q (%d, %s); want %q", out, code, errOut, want)
	}
	out, errOut, code = run(t, "matrix", "postgres-next", "--names")
	if want := "go-acceptance-packages\nproduct-feature-acceptance · parallel-job-partition=core\n" +
		"product-feature-acceptance · parallel-job-partition=identity\n"; code != 0 || out != want {
		t.Errorf("postgres-next --names = %q (%d, %s); want %q", out, code, errOut, want)
	}
}

// stress and vendors-upstream print the matrices of the other scheduled
// runs the files declare.
func TestUnitScheduledRunMatrixCommands(t *testing.T) {
	out, errOut, code := run(t, "matrix", "stress")
	if want := `{"include":[{"capabilityProfile":"product-feature-acceptance","parallelJobPartition":"terraform-plans"},`; code != 0 ||
		!strings.HasPrefix(out, want) || strings.Count(out, "parallelJobPartition") != 5 {
		t.Errorf("stress = %q (%d, %s); want five jobs, the first %s", out, code, errOut, want)
	}
	out, errOut, code = run(t, "matrix", "vendors-upstream")
	if want := `{"include":[{"capabilityProfile":"go-acceptance-packages","package":"./internal/vendors/adapters/index",` +
		`"test":"TestAccVendorsUpstream"}]}` + "\n"; code != 0 || out != want {
		t.Errorf("vendors-upstream = %q (%d, %s); want %q", out, code, errOut, want)
	}
}

// capability-profiles prints the gate's matrix, a test selection's part of it, and
// another cadence's capability profiles by hosting environment.
func TestUnitCapabilityProfileMatrixCommand(t *testing.T) {
	out, errOut, code := run(t, "matrix", "capability-profiles", "--names")
	if code != 0 || out != "kubernetes-worker-execution\npolicy-workflows\nscim-protocol-compliance\n" {
		t.Errorf("capability-profiles --names = %q (%d, %s)", out, code, errOut)
	}
	selected := writeSelection(t, testselection.Selection{CapabilityProfiles: testselection.Section{Entries: []testselection.Entry{{Name: "local-machine/policy-workflows"}}}})
	out, _, code = run(t, "matrix", "capability-profiles", "--test-selection", selected)
	if want := `{"include":[{"capabilityProfile":"policy-workflows","hostingEnvironment":"local-machine",` +
		`"provisionedTestInfrastructure":"local-docker-services","timeout":30}]}` + "\n"; code != 0 || out != want {
		t.Errorf("capability-profiles --test-selection = %q (%d)", out, code)
	}
	if out, _, code := run(
		t,
		"matrix",
		"capability-profiles",
		"--cadence",
		"nightly-if-changed",
		"--names",
	); code != 0 ||
		out != "chat-service-integration\nvcs-provider-integration\n" {
		t.Errorf("--cadence nightly-if-changed = %q (%d)", out, code)
	}
	if out, _, code := run(t, "matrix", "capability-profiles", "--cadence", "weekly-if-changed", "--hosting-environment", "gcp", "--names"); code != 0 ||
		out != "cloud-credential-federation\ncross-cloud-workers\ndeployed-server-journeys\nkey-encryption-keys\nobject-storage-drivers\nvcs-provider-integration\n" {
		t.Errorf("--cadence weekly-if-changed --hosting-environment gcp = %q (%d)", out, code)
	}
	if _, errOut, code := run(
		t,
		"matrix",
		"capability-profiles",
		"--cadence",
		"weekly-if-changed",
		"--test-selection",
		selected,
	); code != 1 ||
		!strings.Contains(errOut, "matrix") {
		t.Errorf("--cadence weekly-if-changed --test-selection: %d %s", code, errOut)
	}
	if _, _, code := run(t, "matrix", "capability-profiles", "--test-selection", filepath.Join(t.TempDir(), "missing.json")); code != 1 {
		t.Errorf("a missing test selection: %d", code)
	}
}

// version-control-providers refuses a capability profile off the hosted
// providers and an unknown selection.
func TestUnitVersionControlProviderMatrixCommandRefusesOtherProfiles(t *testing.T) {
	for _, args := range [][]string{
		{"--hosting-environment", "local-machine", "--capability-profile", "policy-workflows"},
		{"--hosting-environment", "local-machine", "--capability-profile", "nothing"},
	} {
		if _, errOut, code := run(t, append([]string{"matrix", "version-control-providers"}, args...)...); code != 1 {
			t.Errorf("%v: %d %s", args, code, errOut)
		}
	}
}

// chat-services lists a run for each chat service the registry holds, and
// refuses a capability profile that runs on other infrastructure.
func TestUnitChatServiceMatrixIsTheRegistry(t *testing.T) {
	out, errOut, code := run(t, "matrix", "chat-services", "--hosting-environment", "local-machine", "--capability-profile", "chat-service-integration")
	if code != 0 || out != `{"include":[{"chatService":"slack"},{"chatService":"teams"}]}`+"\n" || !slices.Equal(ChatServices(), []string{"slack", "teams"}) {
		t.Errorf("chat-services = %q (%d, %s) of %v", out, code, errOut, ChatServices())
	}
	for _, name := range []string{"policy-workflows", "nothing"} {
		if _, errOut, code := run(t, "matrix", "chat-services", "--hosting-environment", "local-machine", "--capability-profile", name); code != 1 {
			t.Errorf("%s: %d %s", name, code, errOut)
		}
	}
}

func TestUnitCapabilityProfileListCoversEveryDefinition(t *testing.T) {
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	out, _, code := run(t, "capability-profile", "list")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 1+len(c.Definitions()) || !strings.HasPrefix(lines[0], "HOSTING ENVIRONMENT  CAPABILITY PROFILE") {
		t.Fatalf("capability-profile list (%d):\n%s", code, out)
	}
	for i, s := range c.Definitions() {
		if fields := strings.Fields(lines[i+1]); fields[0] != s.HostingEnvironment || fields[1] != s.Name || fields[2] != dash(string(s.Target)) {
			t.Errorf("line %q; want %s, %s, target %s", lines[i+1], s.HostingEnvironment, s.Name, s.Target)
		}
	}
	if !regexp.MustCompile(`(?m)^local-machine +policy-workflows +process +local-docker-services +- +@policy-workflows +-$`).MatchString(out) {
		t.Errorf("an empty column is not a dash:\n%s", out)
	}
	out, _, code = run(t, "capability-profile", "list", "--hosting-environment", "gcp")
	if lines := strings.Split(strings.TrimSpace(out), "\n"); code != 0 || len(lines) != 7 || !strings.HasPrefix(lines[1], "gcp ") || !strings.HasPrefix(lines[6], "gcp ") {
		t.Errorf("capability-profile list --hosting-environment gcp (%d):\n%s", code, out)
	}
	if _, errOut, code := run(t, "capability-profile", "list", "--hosting-environment", "google"); code != 1 ||
		!strings.Contains(errOut, `--hosting-environment "google" is none of the hosting environments local-machine, aws, azure, gcp`) {
		t.Errorf("an unknown hosting environment: %d %s", code, errOut)
	}
}

func TestUnitCapabilityProfileShowPrintsTheDefinition(t *testing.T) {
	out, _, code := run(t, "capability-profile", "show", "--hosting-environment", "aws", "--capability-profile", "cross-cloud-workers")
	for _, want := range []string{
		"hostingEnvironment: aws\ncapabilityProfile: cross-cloud-workers\n", "target: deployed\n",
		"gherkinPlacement: cross-cloud-workers\n", "gherkinPlacementTags:\n  - '@cross-cloud-workers'\n",
		"provisionedTestInfrastructure: managed-cloud-platform\n", "terraformRoots:\n  - test/terraform/local-docker-services\n  - test/terraform/cloud/aws\n",
		"workerPoolClouds:\n  - aws\n  - azure\n  - gcp\n", "  ttlMinutes: 300\n", "digest: ",
	} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("capability-profile show lacks %q (%d):\n%s", want, code, out)
		}
	}
	if strings.Contains(out, "platformCloud") {
		t.Errorf("capability-profile show prints platformCloud:\n%s", out)
	}
	out, _, _ = run(t, "capability-profile", "show", "--hosting-environment", "local-machine", "--capability-profile", "vcs-provider-integration")
	if !strings.Contains(out, "optionalVersionControlProviders:\n  - bitbucket-data-center\n") || strings.Contains(out, "bounds") {
		t.Errorf("capability-profile show vcs-provider-integration:\n%s", out)
	}
	out, _, _ = run(t, "capability-profile", "show", "--hosting-environment", "local-machine", "--capability-profile", "go-acceptance-packages")
	if !strings.Contains(out, "hostingEnvironment: local-machine\ncapabilityProfile: go-acceptance-packages\nruns: go-packages\n"+
		"gherkinPlacement: \"\"\ngherkinTagExpression: \"\"\nprovisionedTestInfrastructure: local-testcontainers\n") {
		t.Errorf("capability-profile show go-acceptance-packages:\n%s", out)
	}
	out, _, _ = run(t, "capability-profile", "show", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance")
	if !strings.Contains(out, "gherkinPlacement: parallel-job-partitions\ngherkinPlacementTags:\n  - '@terraform-plans'\n") ||
		!strings.Contains(out, "  - '@postgres'\n") || strings.Contains(out, "'@vcs-provider-integration'") {
		t.Errorf("capability-profile show product-feature-acceptance names not every pull request parallel job partition's tags:\n%s", out)
	}
	_, errOut, code := run(t, "capability-profile", "show", "--hosting-environment", "local-machine", "--capability-profile", "nothing")
	if code != 1 || !strings.Contains(errOut, `infraweave-lab: show: selection: --capability-profile "nothing" is none of hosting environment local-machine's`) {
		t.Errorf("an unknown capability profile: %d %s", code, errOut)
	}
	if _, errOut, code := run(t, "capability-profile", "show"); code != 1 || !strings.Contains(errOut, `--hosting-environment "" is none of`) {
		t.Errorf("show without a selection: %d %s", code, errOut)
	}
	if _, errOut, code := run(t, "capability-profile", "show", "policy-workflows"); code != 1 || !strings.Contains(errOut, "unknown command") {
		t.Errorf("show with an argument: %d %s", code, errOut)
	}
}

func TestUnitHelpAndVersion(t *testing.T) {
	for _, args := range [][]string{nil, {"capability-profile"}, {"--help"}} {
		if out, _, code := run(t, args...); code != 0 || !strings.Contains(out, "Usage:") {
			t.Errorf("%v: %d\n%s", args, code, out)
		}
	}
	if _, errOut, code := run(t, "nothing"); code != 1 || !strings.HasPrefix(errOut, "infraweave-lab: ") {
		t.Errorf("an unknown command: %d %s", code, errOut)
	}
	saved := os.Args
	t.Cleanup(func() { os.Args = saved })
	os.Args = []string{"infraweave-lab", "matrix", "parallel-job-partitions", "--config", filepath.Join(t.TempDir(), "missing.yaml")}
	if code := Execute(); code != 1 {
		t.Errorf("Execute with a missing config = %d", code)
	}
}

// settings runs load on a matrix command parsed from args.
func settings(t *testing.T, args ...string) (*Config, error) {
	t.Helper()
	root := NewRoot()
	var got *Config
	var loadErr error
	c, _, err := root.Find([]string{"matrix", "parallel-job-partitions"})
	if err != nil {
		t.Fatal(err)
	}
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		got, loadErr = load(cmd)
		return nil
	}
	root.SetArgs(append([]string{"matrix", "parallel-job-partitions"}, args...))
	root.SetOut(&bytes.Buffer{})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	return got, loadErr
}

// Settings take flag > INFRAWEAVE_LAB_* environment > file, and the file
// is decoded strictly.
func TestUnitSettingsPrecedenceAndStrictFile(t *testing.T) {
	dir := t.TempDir()
	file := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	on := file("on.yaml", "fips: true\n")
	if c, err := settings(t); err != nil || c.FIPS {
		t.Errorf("default = %+v, %v", c, err)
	}
	if c, err := settings(t, "--config", on); err != nil || !c.FIPS {
		t.Errorf("file = %+v, %v", c, err)
	}
	t.Setenv("INFRAWEAVE_LAB_FIPS", "false")
	if c, err := settings(t, "--config", on); err != nil || c.FIPS {
		t.Errorf("environment over file = %+v, %v", c, err)
	}
	if c, err := settings(t, "--config", on, "--fips=true"); err != nil || !c.FIPS {
		t.Errorf("flag over environment = %+v, %v", c, err)
	}
	for name, body := range map[string]string{"unknown.yaml": "fips: true\ncatalogue: test/lab/hosting-environments\n", "broken.yaml": "fips: [\n"} {
		if _, err := settings(t, "--config", file(name, body)); err == nil {
			t.Errorf("%s loaded", name)
		}
	}
	if _, errOut, code := run(t, "capability-profile", "list", "--config", file("bad.yaml", "nothing: 1\n")); code != 1 || !strings.Contains(errOut, "config") {
		t.Errorf("capability-profile list with an unknown key: %d %s", code, errOut)
	}
}

// selectionSettings runs load on a test selection command parsed from args.
func selectionSettings(t *testing.T, args ...string) (*Config, error) {
	t.Helper()
	root := NewRoot()
	var got *Config
	var loadErr error
	for _, c := range root.Commands() {
		if c.Name() == "select-tests" {
			c.RunE = func(cmd *cobra.Command, _ []string) error {
				got, loadErr = load(cmd)
				return nil
			}
		}
	}
	root.SetArgs(append([]string{"select-tests"}, args...))
	root.SetOut(&bytes.Buffer{})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	return got, loadErr
}

// test selection's settings are the test selection section, with the same precedence;
// --explain is no setting, so the strict decode never sees it.
func TestUnitSelectionSettings(t *testing.T) {
	dir := t.TempDir()
	file := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	text := file("text.yaml", "select-tests:\n  format: text\n  maps: /maps\n")
	if c, err := selectionSettings(t, "--explain", "internal/x"); err != nil || c.Selection.Format != "json" || c.Selection.Base != "" {
		t.Errorf("default = %+v, %v", c, err)
	}
	if c, err := selectionSettings(t, "--config", text); err != nil || c.Selection.Format != "text" || c.Selection.Maps != "/maps" {
		t.Errorf("file = %+v, %v", c, err)
	}
	t.Setenv("INFRAWEAVE_LAB_SELECT_TESTS_FORMAT", "json")
	t.Setenv("INFRAWEAVE_LAB_SELECT_TESTS_BASE", "origin/release")
	if c, err := selectionSettings(t, "--config", text); err != nil || c.Selection.Format != "json" || c.Selection.Base != "origin/release" {
		t.Errorf("environment over file = %+v, %v", c, err)
	}
	if c, err := selectionSettings(t, "--config", text, "--format", "text", "--head", "abc"); err != nil || c.Selection.Format != "text" || c.Selection.Head != "abc" {
		t.Errorf("flag over environment = %+v, %v", c, err)
	}
	if _, err := selectionSettings(t, "--config", file("unknown.yaml", "select-tests:\n  explain: x\n")); err == nil {
		t.Error("select-tests.explain loaded from a file")
	}
	if _, errOut, code := run(t, "select-tests", "--config", file("bad.yaml", "select-tests:\n  nothing: 1\n")); code != 1 || !strings.Contains(errOut, "config") {
		t.Errorf("select-tests with an unknown key: %d %s", code, errOut)
	}
	if _, errOut, code := run(t, "select-tests", "--format", "yaml", "--explain", "x"); code != 1 || !strings.Contains(errOut, `format "yaml"`) {
		t.Errorf("select-tests --format yaml: %d %s", code, errOut)
	}
}

// A merged baseline keeps the entries of every capability profile by ID and
// of every parallel job partition, by the ID of the capability profile
// placed in them and the parallel job partition's name.
func TestUnitTheBaselineTreeKeepsCapabilityProfilesAndPartitions(t *testing.T) {
	root, err := repositoryRoot(".")
	if err != nil {
		t.Fatal(err)
	}
	tree, err := baselineTree(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"local-machine/policy-workflows", "aws/cross-cloud-workers", "local-machine/go-acceptance-packages"} {
		if !slices.Contains(tree.CapabilityProfiles, want) {
			t.Errorf("the tree's capability profiles %v lack %s", tree.CapabilityProfiles, want)
		}
	}
	for _, want := range []string{"local-machine/product-feature-acceptance/core", "local-machine/product-feature-acceptance/identity"} {
		if !slices.Contains(tree.ParallelJobPartitions, want) {
			t.Errorf("the tree's parallel job partitions %v lack %s", tree.ParallelJobPartitions, want)
		}
	}
	for id, want := range map[string]bool{
		"aws/cross-cloud-workers": true, "local-machine/vcs-provider-integration": true, "local-machine/chat-service-integration": true,
		"local-machine/policy-workflows": false, "local-machine/deployed-server-journeys": false,
	} {
		if slices.Contains(tree.MainOnly, id) != want {
			t.Errorf("the tree's main-only capability profiles are %v; want %s among them: %t", tree.MainOnly, id, want)
		}
	}
	if slices.ContainsFunc(tree.ParallelJobPartitions, func(id string) bool { return strings.HasSuffix(id, "/vcs-provider-integration") }) {
		t.Errorf("the tree %+v keeps a capability profile tag group", tree)
	}
}
