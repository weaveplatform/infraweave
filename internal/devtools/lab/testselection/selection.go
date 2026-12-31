package testselection

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/image/runnerimage"
)

// Schema is the version of the test selection's JSON.
const Schema = 8

// The rules that select everything, as Everything.Rule names them.
const (
	// RuleBase: the base revision does not resolve, or the diff from it
	// fails.
	RuleBase = "base"
	// RuleHead: --head is not the checked-out commit, whose packages go
	// list reads.
	RuleHead = "head"
	// RulePath: a path on the closed run-everything list changed.
	RulePath = "path"
	// RuleGoList: go list failed, or a package it lists has an error.
	RuleGoList = "go-list"
	// RuleFeatures: a feature file does not parse, or a
	// gherkin feature scenario's tags place it in no parallel job partition.
	RuleFeatures = "features"
	// RuleMaps: a map is missing, of another schema, undecodable, or the two
	// were recorded at different commits.
	RuleMaps = "maps"
)

// Selection is what a change selects: the pull-request parallel job partitions
// of the product gherkin feature scenarios, the runner-local capability
// profiles, the images, whether the FIPS shards run, which Go jobs run and
// which checks run. Which packages a Go test job reruns in mode all is not
// in it: Go's test cache restored from main decides that. Every section
// lists entries with the reasons each was selected; an empty section says
// why it is empty.
type Selection struct {
	Schema int    `json:"schema"`
	Base   string `json:"base"`
	// Head is the commit selected, or "worktree" for the working tree.
	Head string `json:"head"`
	// Maps is the commit the read map was recorded at, or null without one.
	Maps *string `json:"maps"`
	// Unrecorded is the merge-base no run recorded, whose diff the test selection
	// starts at Maps instead, or null when the maps describe the base.
	Unrecorded *string `json:"unrecorded"`
	// Class labels the change by its paths, ClassReleaseOnly,
	// ClassDocumentationOnly or empty. It is reported and selects nothing.
	Class string `json:"class"`
	// ReleasePullRequest is true when the pull request's head branch is
	// one release-please opens. It is reported and selects nothing here.
	ReleasePullRequest bool `json:"releasePullRequest"`
	// Everything is set when a rule selects everything: every section then
	// lists all its entries, each with the rule as its reason, and FIPS,
	// every Go job and every check are selected.
	Everything         *Everything     `json:"everything"`
	Features           FeaturesSection `json:"features"`
	CapabilityProfiles Section         `json:"capabilityProfiles"`
	// Images are the bake targets of the images a gate job builds on its
	// own: server, worker and runner-<kind>.
	Images Section `json:"images"`
	// RunnerImages is the runner image build matrix: each candidate of
	// versions.json whose kind's image is selected, in its matrix order.
	RunnerImages []runnerimage.Candidate `json:"runnerImages"`
	FIPS         Verdict                 `json:"fips"`
	Go           Go                      `json:"go"`
	Checks       Checks                  `json:"checks"`
	// Records are what the run records for main, so that a stored test selection
	// says whether a missing artifact was due.
	Records Records `json:"records"`

	causes map[string][]cause
}

// The classes a change's paths give it.
const (
	// ClassReleaseOnly: every changed path is one of releaseFiles.
	ClassReleaseOnly = "release-only"
	// ClassDocumentationOnly: not release-only, and every changed path is
	// one of releaseFiles, under docsDir, or a markdown file at the root.
	ClassDocumentationOnly = "documentation-only"
)

// Records says what a run of the test selection records for main: coverage, which
// the coverage job merges into the baseline, and reads, which the maps job
// merges into the read map. A run that records neither leaves main's
// record of its base standing for its merge commit.
type Records struct {
	Coverage bool `json:"coverage"`
	Reads    bool `json:"reads"`
}

// Checks are the jobs that check the repository's configuration or its
// generated files rather than its Go code, each run when a file it checks,
// or a package its tools link, changed.
type Checks struct {
	// Workflows is actionlint over the workflows, which a change under
	// .github/workflows or .github/actions selects.
	Workflows Verdict `json:"workflows"`
	// Reference is make verify-reference, which a change to the references,
	// the specs they compare, the inventories, the action catalogue or a
	// package specref links selects.
	Reference Verdict `json:"reference"`
	// Generated is make verify-generate, which a change to what make
	// generate reads or writes, or to a package one of its generators
	// links, selects.
	Generated Verdict `json:"generated"`
	// CloudControls is infraweave-lab controls managed-cloud-platform,
	// which a change to a cloud hosting environment's files, to a root the
	// controls apply, or to a source of the managed cloud platform's
	// packages, of infraweave-lab's command package or of a package they
	// link, selects.
	CloudControls Verdict `json:"cloudControls"`
}

// The checks as --explain names them, after checkPrefix, and as the test selection
// output of each is named.
const (
	CheckWorkflows     = "workflows"
	CheckReference     = "reference"
	CheckGenerated     = "generated"
	CheckCloudControls = "cloud-controls"
)

// CheckNames are the checks in the order the test selection prints them.
var CheckNames = []string{CheckWorkflows, CheckReference, CheckGenerated, CheckCloudControls}

// Check returns the verdict of the check named name, one of CheckNames.
func (c *Checks) Check(name string) *Verdict {
	return map[string]*Verdict{
		CheckWorkflows: &c.Workflows, CheckReference: &c.Reference, CheckGenerated: &c.Generated, CheckCloudControls: &c.CloudControls,
	}[name]
}

// Everything names the rule that selected everything.
type Everything struct {
	Rule   string `json:"rule"`
	Detail string `json:"detail"`
}

// Section is one kind of entry the test selection selects.
type Section struct {
	Entries []Entry `json:"entries"`
	// Reason says why the section is empty.
	Reason string `json:"reason,omitempty"`
}

// Entry is one selected parallel job partition, capability profile or
// image.
type Entry struct {
	Name    string   `json:"name"`
	Reasons []string `json:"reasons"`
}

// FeaturesSection lists the selected pull-request parallel job partitions
// in placement order, each with its reasons. A selected
// parallel job partition runs whole; one that is not listed does not start.
type FeaturesSection struct {
	ParallelJobPartitions []Entry `json:"parallelJobPartitions"`
	// Reason says why no parallel job partition is selected.
	Reason string `json:"reason,omitempty"`
}

// Verdict is whether a job runs, and why: the FIPS shards or a Go job.
type Verdict struct {
	Selected bool `json:"selected"`
	// Reasons say why the job is selected; empty when it is not.
	Reasons []string `json:"reasons"`
	// Reason says why the job is not selected.
	Reason string `json:"reason,omitempty"`
}

// Go is which Go jobs run. A job none of whose inputs changed is skipped:
// the coverage baseline, the selection maps and the Go cache main
// published stand in for its results.
type Go struct {
	// Tests are the unit tests and go-acceptance-packages: which packages they
	// run, on which systems.
	Tests Tests `json:"tests"`
	// Build is the cross-compile of every cmd binary and govulncheck.
	Build Verdict `json:"build"`
	// Lint is golangci-lint, its fixtures, the signatures and the
	// provisioned test infrastructure roots' terraform validate.
	Lint Verdict `json:"lint"`
}

// Tests is the Go tests' verdict. In mode TestsAll every package runs on
// Go's test cache on every system and go-acceptance-packages runs, so each
// system's published cache is packed from all its jobs. In mode
// TestsPackages no Go code changed, so every package but those whose
// recorded reads a change matches would replay from the cache: only those
// run, on Linux, and the run packs no cache and uploads no unit coverage,
// whose profile would hold the listed packages alone.
type Tests struct {
	// Mode is TestsAll, TestsPackages or TestsNone.
	Mode string `json:"mode"`
	// Packages are the go list patterns run: ./... in mode all, ./<dir> of
	// each reading package in mode packages, none in mode none.
	Packages []string `json:"packages"`
	// Systems are the GOOS values whose unit jobs run.
	Systems []string `json:"systems"`
	// Acceptance is whether the go-acceptance-packages job runs: always
	// in mode all, and in mode packages when a listed package has TestAcc
	// tests.
	Acceptance bool `json:"acceptance"`
	// Reasons say why the tests run; empty in mode none.
	Reasons []string `json:"reasons"`
	// Reason says why they do not run.
	Reason string `json:"reason,omitempty"`
}

// The modes of Tests.
const (
	TestsAll      = "all"
	TestsPackages = "packages"
	TestsNone     = "none"
)

// allPackages is mode all's pattern, every package of the module.
const allPackages = "./..."

// Verdict returns the tests as a verdict: selected unless their mode is
// none.
func (t *Tests) Verdict() Verdict {
	return Verdict{Selected: t.Mode != TestsNone, Reasons: t.Reasons, Reason: t.Reason}
}

// The Go jobs as --explain names them.
const (
	GoTests = "tests"
	GoBuild = "build"
	GoLint  = "lint"
)

// GoJobs are the Go jobs in the order the test selection prints them.
var GoJobs = []string{GoTests, GoBuild, GoLint}

// Job returns the verdict of the Go job named name, one of GoJobs.
func (g *Go) Job(name string) Verdict {
	if name == GoTests {
		return g.Tests.Verdict()
	}
	return *g.verdict(name)
}

// verdict is the verdict of the Go job named name other than the tests.
func (g *Go) verdict(name string) *Verdict {
	return map[string]*Verdict{GoBuild: &g.Build, GoLint: &g.Lint}[name]
}

// GateJob is a job of the Quality gate: Output names the test selection output that
// is "false" when the test selection lets the job be skipped, and is empty for a job
// that must run on every pull request.
type GateJob struct{ Job, Output string }

// GateJobs are the jobs the Quality gate waits for, in the order of its
// needs. A job registers here to be counted: the gate's expression and the
// skippable output are built from this list alone.
//
// Only test selection and docs run on every pull request, so a change that selects
// nothing runs those two and the gate. The docs job holds the
// repository-wide tests, which read the whole tree.
var GateJobs = []GateJob{
	{"test-selection", ""},
	{"docs", ""},
	{"unit", OutputGoTests},
	{"product-feature-acceptance", OutputParallelJobPartitionsAny},
	{"go-acceptance-packages", OutputGoAcceptance},
	{"local-machine-capability-profile", OutputCapabilityProfilesAny},
	{"deployed-server-journeys", OutputDeployedServerJourneys},
	{"fips-only", OutputFIPS},
	{"parity", OutputEverything},
	{"reference", OutputReference},
	{"generated", OutputGenerated},
	{"cloud-controls", OutputCloudControls},
	{"lint", OutputGoLint},
	{"workflows", OutputWorkflows},
	{"vuln", OutputGoBuild},
	{"build", OutputGoBuild},
	{"coverage", OutputRecordsCoverage},
	{"maps", OutputRecordsReads},
	{runnerImagesJob, OutputRunnerImagesAny},
	{workerArtifactsJob, OutputWorkerImage},
	{serverImageJob, OutputServerImage},
	{"release-check", OutputReleasePullRequest},
}

// GateExpression is the condition under which the Quality gate fails: some
// gate job did not succeed and was not skipped by the test selection's leave. A job
// with no output may never be skipped. The "|| '{}'" keeps the expression
// false rather than an error when select-tests itself failed and wrote no outputs,
// whose own result clause is already false. Job ids hold hyphens, so
// skippable is indexed rather than read as a property.
func GateExpression() string { return GateExpressionFor(GateJobs) }

// GateExpressionFor is GateExpression over jobs in place of GateJobs.
func GateExpressionFor(jobs []GateJob) string {
	clauses := make([]string, 0, len(jobs))
	for _, g := range jobs {
		ok := "needs." + g.Job + ".result == 'success'"
		if g.Output != "" {
			ok = "(" + ok + " || (needs." + g.Job + ".result == 'skipped' && fromJSON(needs.test-selection.outputs.skippable || '{}')['" + g.Job + "']))"
		}
		clauses = append(clauses, ok)
	}
	return "!(" + strings.Join(clauses, " && ") + ")"
}

// fipsKey is the FIPS verdict's key among the causes --explain reads,
// goPrefix the prefix of a Go job's, checkPrefix the prefix of a check's,
// which --explain takes whole, and partitionPrefix the prefix of a
// parallel job partition's.
const (
	fipsKey         = "fips:shards"
	goPrefix        = "go:"
	checkPrefix     = "check:"
	partitionPrefix = "parallel-job-partition:"
)

// ErrRead is returned for a test selection file that does not decode as Schema.
var ErrRead = errors.New("test selection file")

// Read decodes the test selection file that test selection wrote.
func Read(file string) (*Selection, error) {
	raw, err := os.ReadFile(file) //nolint:gosec // the test selection file the caller names
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRead, err)
	}
	var p Selection
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrRead, file, err)
	}
	if p.Schema != Schema {
		return nil, fmt.Errorf("%w: %s is of schema %d, want %d", ErrRead, file, p.Schema, Schema)
	}
	return &p, nil
}

// WriteJSON writes the test selection as indented JSON.
func (p *Selection) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(p); err != nil {
		return fmt.Errorf("print the sel: %w", err)
	}
	return nil
}

// WriteText writes the test selection for a reader: each section, its entries and
// their reasons, and "nothing selected" with the reason for an empty one.
// When no run recorded the base, the first line names it and the older
// commit the test selection diffs from.
func (p *Selection) WriteText(w io.Writer) error {
	var b strings.Builder
	b.WriteString(p.unrecordedLine())
	maps := "none"
	if p.Maps != nil {
		maps = *p.Maps
	}
	fmt.Fprintf(&b, "base: %s\nhead: %s\nmaps: %s\n", p.Base, p.Head, maps)
	if p.Everything != nil {
		fmt.Fprintf(&b, "everything: %s (%s)\n", p.Everything.Rule, p.Everything.Detail)
	} else {
		b.WriteString("everything: no\n")
	}
	fmt.Fprintf(&b, "class: %s\nrelease pull request: %t\n", cmp.Or(p.Class, "none"), p.ReleasePullRequest)
	section := func(name string, s Section) {
		fmt.Fprintf(&b, "\n%s:\n", name)
		writeEntries(&b, "  ", s.Entries, s.Reason)
	}
	section("parallel job partitions", Section{Entries: p.Features.ParallelJobPartitions, Reason: p.Features.Reason})
	section("capability profiles", p.CapabilityProfiles)
	section("images", p.Images)
	verdict := func(indent, name string, v Verdict) {
		if !v.Selected {
			fmt.Fprintf(&b, "%s%s: not selected: %s\n", indent, name, v.Reason)
			return
		}
		fmt.Fprintf(&b, "%s%s: selected\n", indent, name)
		for _, r := range v.Reasons {
			fmt.Fprintf(&b, "%s  - %s\n", indent, r)
		}
	}
	b.WriteString("\n")
	verdict("", "fips", p.FIPS)
	b.WriteString("\ngo:\n")
	for _, name := range GoJobs {
		verdict("  ", name, p.Go.Job(name))
		if name == GoTests && p.Go.Tests.Mode != TestsNone {
			t := p.Go.Tests
			fmt.Fprintf(&b, "    mode %s: %s on %s; go-acceptance-packages %t\n",
				t.Mode, strings.Join(t.Packages, " "), strings.Join(t.Systems, ", "), t.Acceptance)
		}
	}
	b.WriteString("\nchecks:\n")
	for _, name := range CheckNames {
		verdict("  ", name, *p.Checks.Check(name))
	}
	fmt.Fprintf(&b, "\nrecords: coverage %t, reads %t\n", p.Records.Coverage, p.Records.Reads)
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the sel: %w", err)
	}
	return nil
}

func writeEntries(b *strings.Builder, indent string, entries []Entry, reason string) {
	if len(entries) == 0 {
		fmt.Fprintf(b, "%snothing selected: %s\n", indent, reason)
	}
	for _, e := range entries {
		fmt.Fprintf(b, "%s%s\n", indent, e.Name)
		for _, r := range e.Reasons {
			fmt.Fprintf(b, "%s  - %s\n", indent, r)
		}
	}
}

// unrecordedLine names the base no run recorded and the commit the test selection
// diffs from instead, or is empty when the maps describe the base.
func (p *Selection) unrecordedLine() string {
	if p.Unrecorded == nil {
		return ""
	}
	return fmt.Sprintf("no pull request run recorded %s; selecting from %s\n", *p.Unrecorded, p.Base)
}
