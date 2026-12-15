package plan

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Schema is the version of the plan's JSON.
const Schema = 6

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
	// RuleFeatures: a feature file does not parse, or a scenario's tags
	// place it in no parallel job partition.
	RuleFeatures = "features"
	// RuleMaps: a map is missing, of another schema, undecodable, or the two
	// were recorded at different commits.
	RuleMaps = "maps"
)

// Plan is what a change selects: the pull-request parallel job partitions
// of the product gherkin feature scenarios, the runner-local capability
// profiles, the images, whether the FIPS shards run, which Go jobs run and
// which checks run. Which packages a Go test job reruns is not in it: Go's test
// cache restored from main decides that. Every section lists entries with
// the reasons each was selected; an empty section says why it is empty.
type Plan struct {
	Schema int    `json:"schema"`
	Base   string `json:"base"`
	// Head is the commit planned, or "worktree" for the working tree.
	Head string `json:"head"`
	// Maps is the commit the read map was recorded at, or null without one.
	Maps *string `json:"maps"`
	// Unrecorded is the merge-base no run recorded, whose diff the plan
	// starts at Maps instead, or null when the maps describe the base.
	Unrecorded *string `json:"unrecorded"`
	// Everything is set when a rule selects everything: every section then
	// lists all its entries, each with the rule as its reason, and FIPS,
	// every Go job and every check are selected.
	Everything         *Everything     `json:"everything"`
	Features           FeaturesSection `json:"features"`
	CapabilityProfiles Section         `json:"capabilityProfiles"`
	Images             Section         `json:"images"`
	FIPS               Verdict         `json:"fips"`
	Go                 Go              `json:"go"`
	Checks             Checks          `json:"checks"`

	causes map[string][]cause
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
}

// The checks as --explain names them, after checkPrefix, and as the plan
// output of each is named.
const (
	CheckWorkflows = "workflows"
	CheckReference = "reference"
	CheckGenerated = "generated"
)

// CheckNames are the checks in the order the plan prints them.
var CheckNames = []string{CheckWorkflows, CheckReference, CheckGenerated}

// Check returns the verdict of the check named name, one of CheckNames.
func (c *Checks) Check(name string) *Verdict {
	return map[string]*Verdict{CheckWorkflows: &c.Workflows, CheckReference: &c.Reference, CheckGenerated: &c.Generated}[name]
}

// Everything names the rule that selected everything.
type Everything struct {
	Rule   string `json:"rule"`
	Detail string `json:"detail"`
}

// Section is one kind of entry the plan selects.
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
// in placement order, each with its reasons. A selected parallel job
// partition runs whole; one that is not listed does not start.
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
	// Tests are the unit tests on every system and the native suite, which
	// run every package on Go's test cache or are skipped together, so a
	// system's published cache is never packed from a part of its jobs.
	Tests Verdict `json:"tests"`
	// Build is the cross-compile of every cmd binary and govulncheck.
	Build Verdict `json:"build"`
	// Lint is golangci-lint, its fixtures, the signatures and the lab
	// roots' terraform validate.
	Lint Verdict `json:"lint"`
	// Workers is the worker image and chart build.
	Workers Verdict `json:"workers"`
}

// The Go jobs as --explain names them.
const (
	GoTests   = "tests"
	GoBuild   = "build"
	GoLint    = "lint"
	GoWorkers = "workers"
)

// GoJobs are the Go jobs in the order the plan prints them.
var GoJobs = []string{GoTests, GoBuild, GoLint, GoWorkers}

// Job returns the verdict of the Go job named name, one of GoJobs.
func (g *Go) Job(name string) *Verdict {
	return map[string]*Verdict{GoTests: &g.Tests, GoBuild: &g.Build, GoLint: &g.Lint, GoWorkers: &g.Workers}[name]
}

// GateJob is a job of the Quality gate: Output names the plan output that
// is "false" when the plan lets the job be skipped, and is empty for a job
// that must run on every pull request.
type GateJob struct{ Job, Output string }

// GateJobs are the jobs the Quality gate waits for, in the order of its
// needs. A job registers here to be counted: the gate's expression and the
// skippable output are built from this list alone.
var GateJobs = []GateJob{
	{"plan", ""},
	{"unit", OutputGoTests},
	{"product-feature-acceptance", OutputParallelJobPartitionsAny},
	{"go-acceptance-packages", OutputGoTests},
	{"local-machine-capability-profile", OutputCapabilityProfilesAny},
	{"deployed-server-journeys", OutputDeployedServerJourneys},
	{"fips-only", ""},
	{"parity", OutputEverything},
	{"reference", OutputReference},
	{"generated", OutputGenerated},
	{"lint", OutputGoLint},
	{"workflows", OutputWorkflows},
	{"vuln", OutputGoBuild},
	{"build", OutputGoBuild},
	{"coverage", ""},
	{"maps", ""},
	{"images", OutputRunnerImages},
	{"worker-artifacts", OutputGoWorkers},
	{"server-image", OutputServerImage},
}

// GateExpression is the condition under which the Quality gate fails: some
// gate job did not succeed and was not skipped by the plan's leave. A job
// with no output may never be skipped. The "|| '{}'" keeps the expression
// false rather than an error when plan itself failed and wrote no outputs,
// whose own result clause is already false. Job ids hold hyphens, so
// skippable is indexed rather than read as a property.
func GateExpression() string { return GateExpressionFor(GateJobs) }

// GateExpressionFor is GateExpression over jobs in place of GateJobs.
func GateExpressionFor(jobs []GateJob) string {
	clauses := make([]string, 0, len(jobs))
	for _, g := range jobs {
		ok := "needs." + g.Job + ".result == 'success'"
		if g.Output != "" {
			ok = "(" + ok + " || (needs." + g.Job + ".result == 'skipped' && fromJSON(needs.plan.outputs.skippable || '{}')['" + g.Job + "']))"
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

// ErrRead is returned for a plan file that does not decode as Schema.
var ErrRead = errors.New("plan file")

// Read decodes the plan file that plan wrote.
func Read(file string) (*Plan, error) {
	raw, err := os.ReadFile(file) //nolint:gosec // the plan file the caller names
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRead, err)
	}
	var p Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrRead, file, err)
	}
	if p.Schema != Schema {
		return nil, fmt.Errorf("%w: %s is of schema %d, want %d", ErrRead, file, p.Schema, Schema)
	}
	return &p, nil
}

// WriteJSON writes the plan as indented JSON.
func (p *Plan) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(p); err != nil {
		return fmt.Errorf("print the plan: %w", err)
	}
	return nil
}

// WriteText writes the plan for a reader: each section, its entries and
// their reasons, and "nothing selected" with the reason for an empty one.
// When no run recorded the base, the first line names it and the older
// commit the plan diffs from.
func (p *Plan) WriteText(w io.Writer) error {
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
		verdict("  ", name, *p.Go.Job(name))
	}
	b.WriteString("\nchecks:\n")
	for _, name := range CheckNames {
		verdict("  ", name, *p.Checks.Check(name))
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the plan: %w", err)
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

// unrecordedLine names the base no run recorded and the commit the plan
// diffs from instead, or is empty when the maps describe the base.
func (p *Plan) unrecordedLine() string {
	if p.Unrecorded == nil {
		return ""
	}
	return fmt.Sprintf("no pull request run recorded %s; planning from %s\n", *p.Unrecorded, p.Base)
}
