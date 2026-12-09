package plan

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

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
	OutputServerImage              = "server-image"
	OutputGoTests                  = "go-tests"
	OutputGoBuild                  = "go-build"
	OutputGoLint                   = "go-lint"
	OutputGoWorkers                = "go-workers"
	OutputSkippable                = "skippable"
)

// deployedServerJourneysProfileKey is the entry name of the capability
// profile that runs the server image.
const deployedServerJourneysProfileKey = capabilityprofile.HostingEnvironmentLocalMachine + "/deployed-server-journeys"

// OutputNames are the outputs Outputs returns, in order.
var OutputNames = []string{
	OutputEverything, OutputMaps,
	OutputParallelJobPartitions, OutputParallelJobPartitionsAny,
	OutputFIPS, OutputFIPSPartitions, OutputFIPSPartitionsAny,
	OutputCapabilityProfiles, OutputCapabilityProfilesAny,
	OutputDeployedServerJourneys, OutputRunnerImages, OutputServerImage,
	OutputGoTests, OutputGoBuild, OutputGoLint, OutputGoWorkers,
	OutputSkippable,
}

// ErrOutput is returned for an output a GitHub output file cannot hold.
var ErrOutput = errors.New("output")

// Output is one name=value line of a GitHub output file.
type Output struct{ Name, Value string }

// capabilityProfileJob is one job of the capability-profiles matrix.
type capabilityProfileJob struct {
	Suite             string `json:"suite"`
	CapabilityProfile string `json:"capabilityProfile"`
}

// matrixProfiles are the capability profiles whose jobs the
// capability-profiles matrix lists when the plan selects them, in the
// order the matrix lists them. The workflow's job reads the two fields as
// matrix.suite and matrix.capabilityProfile.
var matrixProfiles = []capabilityProfileJob{
	{Suite: capabilityprofile.HostingEnvironmentLocalMachine + "/policy-workflows", CapabilityProfile: "policy-workflows"},
	{Suite: capabilityprofile.HostingEnvironmentLocalMachine + "/kubernetes-worker-execution", CapabilityProfile: "kubernetes-worker-execution"},
}

// Outputs returns the outputs of the gate workflow's jobs, one per name in
// OutputNames. A plan that selects everything fills every section, so its
// booleans are true and its matrices complete without a branch here.
func (p *Plan) Outputs(parts *capabilityprofile.Placement) ([]Output, error) {
	maps := ""
	if p.Maps != nil {
		maps = *p.Maps
	}
	accept, err := compact(Matrix(parts, false, p))
	if err != nil {
		return nil, err
	}
	fips, err := compact(Matrix(parts, true, p))
	if err != nil {
		return nil, err
	}
	profiles := struct {
		Include []capabilityProfileJob `json:"include"`
	}{Include: []capabilityProfileJob{}}
	for _, job := range matrixProfiles {
		if has(p.CapabilityProfiles.Entries, job.Suite) {
			profiles.Include = append(profiles.Include, job)
		}
	}
	labs, err := compact(profiles)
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
		{OutputRunnerImages, boolean(has(p.Images.Entries, RunnerImages))},
		{OutputServerImage, boolean(has(p.Images.Entries, ServerImage))},
	}
	for _, job := range GoJobs {
		outs = append(outs, Output{"go-" + job, boolean(p.Go.Job(job).Selected)})
	}
	skippable := map[string]bool{}
	for _, g := range GateJobs {
		if g.Output == "" {
			continue
		}
		i := slices.IndexFunc(outs, func(o Output) bool { return o.Name == g.Output })
		if i < 0 {
			return nil, fmt.Errorf("%w: gate job %s reads %s, which the plan does not write", ErrOutput, g.Job, g.Output)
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

// WriteGitHubSummary writes the plan's job summary: the rule that selected
// everything or the commit the maps were recorded at, then one row per
// section and Go job. outs supply the matrix sizes and the deployed
// capability profile as the jobs read them.
func WriteGitHubSummary(w io.Writer, p *Plan, outs []Output) error {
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
	b.WriteString("### Plan\n\n")
	if p.Everything != nil {
		fmt.Fprintf(&b, "Everything runs: %s: %s.\n", p.Everything.Rule, p.Everything.Detail)
	} else {
		if p.Unrecorded != nil {
			fmt.Fprintf(&b, "No pull request run recorded %s; planning from %s.\n", *p.Unrecorded, p.Base)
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
		fmt.Fprintf(&b, "| go %s | %s |\n", job, verdict(*p.Go.Job(job)))
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the summary: %w", err)
	}
	return nil
}
