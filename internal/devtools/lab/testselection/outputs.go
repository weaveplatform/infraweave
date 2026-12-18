package testselection

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/image/runnerimage"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/graph"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// The outputs the gate workflow's jobs read, in the order they are written.
const (
	OutputEverything               = "everything"
	OutputMaps                     = "maps"
	OutputParallelJobPartitions    = "parallel-job-partitions"
	OutputParallelJobPartitionsAny = "parallel-job-partitions-any"
	OutputFIPS                     = "fips"
	OutputFIPSPartitions           = "fips-parallel-job-partitions"
	OutputFIPSPartitionsAny        = "fips-parallel-job-partitions-any"
	OutputCapabilityProfiles       = "capability-profiles"
	OutputCapabilityProfilesAny    = "capability-profiles-any"
	OutputDeployedServerJourneys   = "deployed-server-journeys"
	OutputRunnerImages             = "runner-images"
	OutputRunnerImagesAny          = "runner-images-any"
	OutputServerImage              = "server-image"
	OutputWorkerImage              = "worker-image"
	OutputGoTests                  = "go-tests"
	OutputGoTestsMode              = "go-tests-mode"
	OutputGoTestsPackages          = "go-tests-packages"
	OutputUnitSystems              = "unit-systems"
	OutputGoAcceptance             = "go-acceptance"
	OutputGoBuild                  = "go-build"
	OutputGoLint                   = "go-lint"
	OutputWorkflows                = CheckWorkflows
	OutputReference                = CheckReference
	OutputGenerated                = CheckGenerated
	OutputCloudControls            = CheckCloudControls
	OutputRecordsCoverage          = "records-coverage"
	OutputRecordsReads             = "records-reads"
	OutputClass                    = "class"
	OutputReleasePullRequest       = "release-pull-request"
	OutputSkippable                = "skippable"
)

// runnerLabels are the GitHub-hosted runner labels of the unit jobs, by
// the GOOS each runs.
var runnerLabels = map[string]string{"linux": "ubuntu-latest", "darwin": "macos-latest", "windows": "windows-latest"}

// UnitSystems are the runner labels of every system the unit tests run on
// when every package runs, in graph.GOOS order: the systems the unit job
// packs a Go cache for.
func UnitSystems() []string {
	out := make([]string, 0, len(graph.GOOS))
	for _, goos := range graph.GOOS {
		out = append(out, runnerLabels[goos])
	}
	return out
}

// deployedServerJourneysProfileKey is the entry name of the capability
// profile that runs the server image.
const deployedServerJourneysProfileKey = capabilityprofile.HostingEnvironmentLocalMachine + "/deployed-server-journeys"

// OutputNames are the outputs Outputs returns, in order.
var OutputNames = []string{
	OutputEverything, OutputMaps,
	OutputParallelJobPartitions, OutputParallelJobPartitionsAny,
	OutputFIPS, OutputFIPSPartitions, OutputFIPSPartitionsAny,
	OutputCapabilityProfiles, OutputCapabilityProfilesAny,
	OutputDeployedServerJourneys, OutputRunnerImages, OutputRunnerImagesAny, OutputServerImage, OutputWorkerImage,
	OutputGoTests, OutputGoBuild, OutputGoLint,
	OutputGoTestsMode, OutputGoTestsPackages, OutputUnitSystems, OutputGoAcceptance,
	OutputWorkflows, OutputReference, OutputGenerated, OutputCloudControls,
	OutputRecordsCoverage, OutputRecordsReads, OutputClass, OutputReleasePullRequest, OutputSkippable,
}

// ErrOutput is returned for an output a GitHub output file cannot hold.
var ErrOutput = errors.New("output")

// Output is one name=value line of a GitHub output file.
type Output struct{ Name, Value string }

// Outputs returns the outputs of the gate workflow's jobs, one per name in
// OutputNames. A test selection that selects everything fills every section, so its
// booleans are true and its matrices complete without a branch here.
func (p *Selection) Outputs(c *capabilityprofile.Catalog) ([]Output, error) {
	parts := c.Placement()
	maps := ""
	if p.Maps != nil {
		maps = *p.Maps
	}
	accept, err := compact(ParallelJobPartitionMatrix(parts, false, p))
	if err != nil {
		return nil, err
	}
	fips, err := compact(ParallelJobPartitionMatrix(parts, true, p))
	if err != nil {
		return nil, err
	}
	profiles, err := CapabilityProfileMatrix(c, CapabilityProfileFilter{}, p)
	if err != nil {
		return nil, err
	}
	labs, err := compact(profiles)
	if err != nil {
		return nil, err
	}
	candidates := p.RunnerImages
	if candidates == nil {
		candidates = []runnerimage.Candidate{}
	}
	runners, err := compact(map[string][]runnerimage.Candidate{"include": candidates})
	if err != nil {
		return nil, err
	}
	outs := []Output{
		{OutputEverything, boolean(p.Everything != nil)},
		{OutputMaps, maps},
		{OutputParallelJobPartitions, accept},
		{OutputParallelJobPartitionsAny, boolean(!emptyMatrix(accept))},
		{OutputFIPS, boolean(p.FIPS.Selected)},
		{OutputFIPSPartitions, fips},
		{OutputFIPSPartitionsAny, boolean(!emptyMatrix(fips))},
		{OutputCapabilityProfiles, labs},
		{OutputCapabilityProfilesAny, boolean(!emptyMatrix(labs))},
		{OutputDeployedServerJourneys, boolean(has(p.CapabilityProfiles.Entries, deployedServerJourneysProfileKey))},
		{OutputRunnerImages, runners},
		{OutputRunnerImagesAny, boolean(!emptyMatrix(runners))},
		{OutputServerImage, boolean(has(p.Images.Entries, image.TargetServer))},
		{OutputWorkerImage, boolean(has(p.Images.Entries, image.TargetWorker))},
	}
	for _, job := range GoJobs {
		outs = append(outs, Output{"go-" + job, boolean(p.Go.Job(job).Selected)})
	}
	systems := make([]string, 0, len(p.Go.Tests.Systems))
	for _, goos := range p.Go.Tests.Systems {
		label, ok := runnerLabels[goos]
		if !ok {
			return nil, fmt.Errorf("%w: the tests run on %q, which no runner label runs", ErrOutput, goos)
		}
		systems = append(systems, label)
	}
	unitSystems, err := compact(systems)
	if err != nil {
		return nil, err
	}
	outs = append(outs,
		Output{OutputGoTestsMode, p.Go.Tests.Mode},
		Output{OutputGoTestsPackages, strings.Join(p.Go.Tests.Packages, " ")},
		Output{OutputUnitSystems, unitSystems},
		Output{OutputGoAcceptance, boolean(p.Go.Tests.Acceptance)},
	)
	for _, name := range CheckNames {
		outs = append(outs, Output{name, boolean(p.Checks.Check(name).Selected)})
	}
	outs = append(outs,
		Output{OutputRecordsCoverage, boolean(p.Records.Coverage)},
		Output{OutputRecordsReads, boolean(p.Records.Reads)},
		Output{OutputClass, p.Class},
		Output{OutputReleasePullRequest, boolean(p.ReleasePullRequest)},
	)
	skippable := map[string]bool{}
	for _, g := range GateJobs {
		if g.Output == "" {
			continue
		}
		i := slices.IndexFunc(outs, func(o Output) bool { return o.Name == g.Output })
		if i < 0 {
			return nil, fmt.Errorf("%w: gate job %s reads %s, which the test selection does not write", ErrOutput, g.Job, g.Output)
		}
		skippable[g.Job] = outs[i].Value == "false"
	}
	s, err := compact(skippable)
	if err != nil {
		return nil, err
	}
	return append(outs, Output{OutputSkippable, s}), nil
}

func has(entries []Entry, name string) bool {
	return slices.ContainsFunc(entries, func(e Entry) bool { return e.Name == name })
}

func boolean(b bool) string { return strconv.FormatBool(b) }

func compact(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("%w: encode: %w", ErrOutput, err)
	}
	return string(b), nil
}

// emptyMatrix reports whether a matrix value lists no job. Every matrix
// Outputs writes is an object with an include list, so the empty list is
// the only spelling of "no job".
func emptyMatrix(matrix string) bool { return strings.HasSuffix(matrix, `"include":[]}`) }

// WriteGitHubOutput writes outs as the name=value lines of a GitHub output
// file. A value with a newline would end its line early and let the rest
// set another output, so it is refused.
func WriteGitHubOutput(w io.Writer, outs []Output) error {
	var b strings.Builder
	for _, o := range outs {
		if strings.ContainsAny(o.Name+o.Value, "\r\n") || o.Name == "" || strings.Contains(o.Name, "=") {
			return fmt.Errorf("%w %q holds a newline or is not a name", ErrOutput, o.Name)
		}
		fmt.Fprintf(&b, "%s=%s\n", o.Name, o.Value)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the outputs: %w", err)
	}
	return nil
}

// WriteGitHubSummary writes the test selection's job summary: the rule that selected
// everything or the commit the maps were recorded at, then one row per
// section, Go job and check. outs supply the matrix sizes and the deployed
// capability profile as the jobs read them.
func WriteGitHubSummary(w io.Writer, p *Selection, outs []Output) error {
	value := func(name string) string {
		i := slices.IndexFunc(outs, func(o Output) bool { return o.Name == name })
		if i < 0 {
			return ""
		}
		return outs[i].Value
	}
	size := func(name string) int {
		var m struct {
			Include []json.RawMessage `json:"include"`
		}
		_ = json.Unmarshal([]byte(value(name)), &m) // Outputs wrote it as JSON; a malformed one counts as no job
		return len(m.Include)
	}
	list := func(entries []Entry) string {
		if len(entries) == 0 {
			return "none"
		}
		joined := make([]string, len(entries))
		for i, e := range entries {
			joined[i] = e.Name
		}
		return strings.Join(joined, ", ")
	}
	verdict := func(v Verdict) string {
		if v.Selected {
			return "selected"
		}
		return "not selected: " + v.Reason
	}
	var b strings.Builder
	b.WriteString("### Selection\n\n")
	if p.Everything != nil {
		fmt.Fprintf(&b, "Everything runs: %s: %s.\n", p.Everything.Rule, p.Everything.Detail)
	} else {
		if p.Unrecorded != nil {
			fmt.Fprintf(&b, "No pull request run recorded %s; selecting from %s.\n", *p.Unrecorded, p.Base)
		}
		maps := "none"
		if p.Maps != nil {
			maps = *p.Maps
		}
		fmt.Fprintf(&b, "Maps recorded at %s.\n", maps)
	}
	b.WriteString("\n| Section | Selected |\n|---|---|\n")
	fmt.Fprintf(&b, "| parallel job partitions | %s |\n", list(p.Features.ParallelJobPartitions))
	fmt.Fprintf(&b, "| capability profiles | %s |\n", list(p.CapabilityProfiles.Entries))
	fmt.Fprintf(&b, "| images | %s |\n", list(p.Images.Entries))
	fmt.Fprintf(&b, "| FIPS | %s |\n", verdict(p.FIPS))
	fmt.Fprintf(&b, "| parallel job partition jobs | %d |\n", size(OutputParallelJobPartitions))
	fmt.Fprintf(&b, "| FIPS shards | %d |\n", size(OutputFIPSPartitions))
	fmt.Fprintf(&b, "| local-machine capability profile jobs | %d |\n", size(OutputCapabilityProfiles))
	fmt.Fprintf(&b, "| deployed-server-journeys | %s |\n", value(OutputDeployedServerJourneys))
	for _, job := range GoJobs {
		fmt.Fprintf(&b, "| go %s | %s |\n", job, verdict(p.Go.Job(job)))
	}
	if t := p.Go.Tests; t.Mode != TestsNone {
		fmt.Fprintf(&b, "| go tests mode | %s: %s on %s |\n", t.Mode, strings.Join(t.Packages, " "), value(OutputUnitSystems))
		fmt.Fprintf(&b, "| go-acceptance-packages | %t |\n", t.Acceptance)
	}
	for _, name := range CheckNames {
		fmt.Fprintf(&b, "| check %s | %s |\n", name, verdict(*p.Checks.Check(name)))
	}
	fmt.Fprintf(&b, "| records | coverage %t, reads %t |\n", p.Records.Coverage, p.Records.Reads)
	fmt.Fprintf(&b, "| class | %s |\n", cmp.Or(p.Class, "none"))
	fmt.Fprintf(&b, "| release pull request | %t |\n", p.ReleasePullRequest)
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the summary: %w", err)
	}
	return nil
}
