package ci

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/internal/devtools/lab"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/gocache"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/readmap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// Finding is one way the workflows break a rule.
type Finding struct {
	File, Job, Rule, Message string
}

func (f Finding) String() string {
	return fmt.Sprintf("%s %s [%s]: %s", f.File, f.Job, f.Rule, f.Message)
}

// The rules, by the name a finding carries.
const (
	RuleCapabilityProfilesRun    = "capability-profiles-run"
	RuleNoLiteralCatalogue       = "no-literal-catalogue"
	RuleOutputsDeclared          = "outputs-declared"
	RuleGateNeeds                = "gate-needs"
	RuleSelectionGated           = "test-selection-gated"
	RuleOneGatingRun             = "one-gating-run"
	RulePublishLanded            = "publish-landed"
	RuleGoCache                  = "go-cache"
	RuleTimings                  = "timings"
	RuleFIPSFailClosed           = "fips-fail-closed"
	RuleRecordsCollected         = "records-collected"
	RuleReadsCollected           = "reads-collected"
	RuleCoverNames               = "cover-names"
	RuleEvidence                 = "evidence"
	RuleProvisionedCleanup       = "provisioned-cleanup"
	RuleMissReport               = "miss-report"
	RuleScheduledGated           = "scheduled-gated"
	RuleScheduledDerived         = "scheduled-derived"
	RuleJobNames                 = "job-names"
	RuleNoPullRequestPathFilters = "no-pull-request-path-filters"
	RuleDocsAlways               = "docs-always"
	RuleCloudIdentifiers         = "cloud-identifiers"
)

// config is what the rules hold the workflows to besides the workflows
// themselves; Check takes the repository's.
type config struct {
	catalog *capabilityprofile.Catalog
	// gateJobs are the jobs the gate needs, in order.
	gateJobs []testselection.GateJob
	// selectionOutputs are the test selection job's outputs.
	selectionOutputs []string
	// pullRequestWorkflows are exactly the workflows a pull request
	// triggers.
	pullRequestWorkflows []string
	// scheduleExempt are scheduled workflows that run tests without a
	// changed job: none has a capability profile file yet.
	scheduleExempt []string
	// handListed are the scheduled workflows whose changed steps may list
	// their inputs by hand: their runs have no catalogue row yet.
	handListed []string
	// unsettled are workflows, or single jobs of them, whose job names and
	// hand-written lists stay until the capability profile files give their
	// runs a row.
	unsettled []unsettledJob
	// timingsWorkflows are the workflows besides the gate that report
	// their jobs' queue and run times.
	timingsWorkflows []string
	// versionControlProviders are the registry's provider IDs.
	versionControlProviders []string
	// chatServices are the registry's service names.
	chatServices []string
	// testedWorkflows are the settled workflows that run tests, each named
	// so that a test job the regular expressions stop recognising fails
	// rather than leaving its name unchecked.
	testedWorkflows []string
	// publishWorkflow is the workflow whose push runs save main's Go
	// caches, which gocache wait reads.
	publishWorkflow string
	// exact are the paths and names other files and tools read from the
	// gate's jobs, held exactly.
	exact exactValues
}

// exactValues are what the gate's jobs must name exactly because a file or
// tool outside the workflow reads it: .testcoverage.yml and make cover read
// the coverage directories, make verify-parity reads the merged
// parallel job partitions, go-cache-pack's name keys the published cache, and the
// progress reporter tails the acceptance output directory.
type exactValues struct {
	// coverPaths are the path each job's cover- upload takes, by job ID.
	coverPaths map[string]string
	// runDirectories are the --directory each job's infraweave-lab run
	// takes, by job ID.
	runDirectories map[string]string
	// packNames are the name each job packs its Go cache entries under, by
	// job ID.
	packNames map[string]string
	// progressDirectory is the directory the FIPS shards' progress
	// reporter reads.
	progressDirectory string
	// parityPattern is the cover- pattern the parity job downloads.
	parityPattern string
	// absentWorkflows are workflow files that must not exist.
	absentWorkflows []string
}

// gateExact are the repository's exact values. auto-merge.yml would merge a
// pull request no maintainer merged.
var gateExact = exactValues{
	coverPaths:        map[string]string{"product-feature-acceptance": "cover/accept", "go-acceptance-packages": "cover/go-acceptance-packages"},
	runDirectories:    map[string]string{"product-feature-acceptance": `"$RUNNER_TEMP/lab"`, "go-acceptance-packages": `"$RUNNER_TEMP/lab"`, "fips-tests": `"$RUNNER_TEMP/lab"`},
	packNames:         map[string]string{"unit": "unit", "go-acceptance-packages": "native", "fips-unit": "unit", "fips-tests": "${{ matrix.shard }}"},
	progressDirectory: "test/acceptance/out",
	parityPattern:     "cover-local-machine-product-feature-acceptance-*",
	absentWorkflows:   []string{"auto-merge.yml"},
}

// testedWorkflows are the settled workflows with jobs that run tests.
var testedWorkflows = []string{"quality-gate.yml", "vcs-provider-integration.yml", "chat-service-integration.yml", "cloud-hosting-environments.yml"}

// pullRequestWorkflows are the workflows a pull request triggers: the
// gate and the title and dependency checks. A workflow that goes takes its
// entry with it.
var pullRequestWorkflows = []string{"dependency-review.yml", "pr-title-validation.yml", "quality-gate.yml"}

// scheduleExempt are the scheduled workflows that run tests with no
// changed job: none, since every scheduled run of a capability profile
// derives its inputs from the file. A workflow that goes takes its entry
// with it.
var scheduleExempt []string

// handListed are the scheduled workflows whose changed steps list their
// inputs by hand, because their runs have no catalogue row that holds
// them: nightly.yml's stress run, and its next-PostgreSQL run, whose
// postgresNext rows name what it runs but not the packages and paths whose
// change reruns it, and vendors-upstream.yml's release index run. A
// workflow whose runs gain a row that holds those inputs leaves the list.
var handListed = []string{"nightly.yml", "vendors-upstream.yml"}

// unsettledWorkflows keep their job names and their hand-written matrices
// until the catalogue of capability profiles gives their runs a row:
// nightly.yml's stress job, whose list of parallel job partitions runs one
// capability profile and so is no matrix of capability profiles, and
// vendors-upstream.yml's release index run.
var unsettledWorkflows = []unsettledJob{{file: "nightly.yml", job: "stress"}, {file: "vendors-upstream.yml"}}

// unsettledJob is a workflow, or with job set one job of it, whose job names
// and hand-written matrices stay.
type unsettledJob struct{ file, job string }

// isUnsettled reports whether job of the workflow file keeps its name and
// hand-written matrix.
func (cfg *config) isUnsettled(file, job string) bool {
	return slices.ContainsFunc(cfg.unsettled, func(u unsettledJob) bool { return u.file == file && (u.job == "" || u.job == job) })
}

// scheduledLocalWorkflow is the scheduled workflow of the local machine's
// runs that pull requests never start.
const scheduledLocalWorkflow = "nightly.yml"

// defaultConfig is the repository's configuration over c.
func defaultConfig(c *capabilityprofile.Catalog) config {
	return config{
		catalog:                 c,
		gateJobs:                testselection.GateJobs,
		selectionOutputs:        testselection.OutputNames,
		pullRequestWorkflows:    pullRequestWorkflows,
		scheduleExempt:          scheduleExempt,
		handListed:              handListed,
		unsettled:               unsettledWorkflows,
		timingsWorkflows:        []string{scheduledLocalWorkflow},
		versionControlProviders: lab.VersionControlProviders(),
		chatServices:            lab.ChatServices(),
		testedWorkflows:         testedWorkflows,
		exact:                   gateExact,
		publishWorkflow:         gocache.PublishWorkflow,
	}
}

type rule struct {
	name  string
	check func(*Workflows, *config) []Finding
}

var rules = []rule{
	{RuleCapabilityProfilesRun, capabilityProfilesRun},
	{RuleNoLiteralCatalogue, noLiteralCatalogue},
	{RuleOutputsDeclared, outputsDeclared},
	{RuleGateNeeds, gateNeeds},
	{RuleSelectionGated, selectionGated},
	{RuleOneGatingRun, oneGatingRun},
	{RulePublishLanded, publishLanded},
	{RuleGoCache, goCache},
	{RuleTimings, timings},
	{RuleFIPSFailClosed, fipsFailClosed},
	{RuleRecordsCollected, recordsCollected},
	{RuleReadsCollected, readsCollected},
	{RuleCoverNames, coverNames},
	{RuleEvidence, evidence},
	{RuleProvisionedCleanup, provisionedCleanup},
	{RuleMissReport, missReport},
	{RuleScheduledGated, scheduledGated},
	{RuleScheduledDerived, scheduledDerived},
	{RuleJobNames, jobNames},
	{RuleNoPullRequestPathFilters, noPullRequestPathFilters},
	{RuleDocsAlways, docsAlways},
	{RuleCloudIdentifiers, cloudIdentifiers},
}

// Rules are the rule names, in the order Check applies them.
func Rules() []string {
	names := make([]string, 0, len(rules))
	for _, r := range rules {
		names = append(names, r.name)
	}
	return names
}

// Check holds the workflows to the catalogue c and returns every finding,
// sorted.
func Check(w *Workflows, c *capabilityprofile.Catalog) []Finding {
	cfg := defaultConfig(c)
	return check(w, &cfg, Rules()...)
}

// check applies the rules named, with cfg.
func check(w *Workflows, cfg *config, names ...string) []Finding {
	var out []Finding
	for _, r := range rules {
		if !slices.Contains(names, r.name) {
			continue
		}
		for _, f := range r.check(w, cfg) {
			f.Rule = r.name
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Job, b.Job), cmp.Compare(a.Rule, b.Rule), cmp.Compare(a.Message, b.Message))
	})
	return out
}

// findings collects one rule's findings.
type findings []Finding

func (fs *findings) add(file, job, format string, args ...any) {
	*fs = append(*fs, Finding{File: file, Job: job, Message: fmt.Sprintf(format, args...)})
}

// gateJobName is the display name of the job every merge waits for, by
// which the test selection finds the gate workflow too.
const gateJobName = testselection.GateJobName

// gate returns the gate workflow, the one with a job named Quality gate,
// and its gate job, or adds a finding.
func gate(w *Workflows, fs *findings) (*Workflow, *Job) {
	for _, wf := range w.Files {
		for i := range wf.Jobs {
			if wf.Jobs[i].Name == gateJobName {
				return wf, &wf.Jobs[i]
			}
		}
	}
	fs.add("", "", "no workflow has a job named %s", gateJobName)
	return nil, nil
}

// fromSelection is the matrix expression of a test selection output.
func fromSelection(output string) string {
	return "${{ fromJSON(needs.test-selection.outputs." + output + ") }}"
}

// selectionVerdict is the if of a job the test selection output decides.
func selectionVerdict(output string) string {
	return "needs.test-selection.outputs." + output + " == 'true'"
}

// collecting is the if of a job that merges what the jobs it needs
// recorded, when the test selection output says the run records it: after every job
// it needs passed or was skipped.
func collecting(output string) string {
	return "${{ " + selectionVerdict(output) + " && !cancelled() && !contains(needs.*.result, 'failure') }}"
}

// afterAny is the if of a job the test selection output decides that runs whatever
// the result of the jobs it needs.
func afterAny(output string) string { return "${{ always() && " + selectionVerdict(output) + " }}" }

// modeAll is the if of a step that runs only when the Go tests run every
// package: vetting, packing the Go cache and uploading unit coverage.
var modeAll = "needs.test-selection.outputs." + testselection.OutputGoTestsMode + " == '" + testselection.TestsAll + "'"

// gateTimings is the if of the gate workflow's timings job: a run of the
// sel, the docs check and the gate alone records nothing and has no time
// worth reporting.
var gateTimings = "${{ !cancelled() && " + selectionVerdict(testselection.OutputRecordsReads) + " }}"

const (
	matrixCapabilityProfile    = "${{ matrix.capabilityProfile }}"
	matrixParallelJobPartition = "${{ matrix.parallelJobPartition }}"
	// matrixHostingEnvironment is a cloud workflow's hosting environment
	// matrix value.
	matrixHostingEnvironment = "${{ matrix.hosting-environment }}"
	matrixShard              = "${{ matrix.shard }}"
	passedCondition          = "${{ !cancelled() && !contains(needs.*.result, 'failure') }}" //nolint:gosec // a GitHub Actions expression, not a credential
	failedCondition          = "${{ !cancelled() && contains(needs.*.result, 'failure') }}"  //nolint:gosec // a GitHub Actions expression, not a credential
	// missesCondition is the miss report's: a pull request's run, a
	// failed job it needs, and the test selection, which it needs for the
	// merge base, having passed. A pushed commit's run has no pull request
	// to report on.
	missesCondition = "${{ github.event_name == 'pull_request' && !cancelled() && needs.test-selection.result == 'success' && contains(needs.*.result, 'failure') }}" //nolint:gosec // as above
)

var (
	// labRun is a step that runs infraweave-lab run, directly or through
	// an args array. The miss report's reruns go through the base's own
	// build of infraweave-lab and are not a test run of the job's.
	labRun     = regexp.MustCompile(`infraweave-lab"? run |(?s)args=\(run .*infraweave-lab" "\$\{args\[@\]\}"`)
	makeAccept = regexp.MustCompile(`\bmake accept`)
	liveGoTest = regexp.MustCompile(`\bgo test\b[^\n]* -run '\^TestE2E`)
	anyGoTest  = regexp.MustCompile(`\bgo test\b`)
	labChanged = regexp.MustCompile(`infraweave-lab"? changed `)
	// goCommand is a step that builds or tests Go, directly or through
	// make or infraweave-lab.
	goCommand = regexp.MustCompile(`(^|[\s"(;&|])(go|make) |infraweave-lab`)
	labMtimes = regexp.MustCompile(`infraweave-lab"? mtimes`)
	labDown   = regexp.MustCompile(`infraweave-lab"? down --directory`)
	// revisionRecord is a step that writes revision.json through the
	// tool's one writer, from the built binary or with go run where a job
	// builds none. A step that writes it any other way, as with jq, can
	// drift from the tool's fields.
	revisionRecord = regexp.MustCompile(`infraweave-lab"? (revision|fips-gate) record\b`)
	// literalProfile and variableProfile are a run's --capability-profile.
	literalProfile  = regexp.MustCompile(`--capability-profile ([a-z0-9][a-z0-9-]*)`)
	variableProfile = regexp.MustCompile(`--capability-profile "\$(\w+)"`)
	literalHosting  = regexp.MustCompile(`--hosting-environment ([a-z0-9][a-z0-9-]*)`)
	partitionFlag   = regexp.MustCompile(`--parallel-job-partition "\$(\w+)"`)
	directoryFlag   = regexp.MustCompile(`--directory ("[^"]*"|\S+)`)
)

// runsProfile reports whether s runs the capability profile name by its
// literal name.
func runsProfile(s Step, name string) bool {
	return regexp.MustCompile(`--capability-profile ` + regexp.QuoteMeta(name) + `(\s|$)`).MatchString(s.Run)
}

// fromMatrix reports whether the flag re captures takes a variable s's env
// sets to value.
func fromMatrix(s Step, re *regexp.Regexp, value string) bool {
	m := re.FindStringSubmatch(s.Run)
	return m != nil && s.Env[m[1]] == value
}

// gateMatrix are the definitions the gate's capability-profiles matrix
// lists.
func (cfg *config) gateMatrix() []capabilityprofile.Definition {
	var out []capabilityprofile.Definition
	for _, d := range cfg.catalog.Definitions() {
		if testselection.InGateMatrix(d) {
			out = append(out, d)
		}
	}
	return out
}

// profilesRun are the definitions the job's steps run: by literal name,
// in the hosting environment the step names or on the local machine, or
// by the capability-profiles matrix.
func (cfg *config) profilesRun(j *Job) []capabilityprofile.Definition {
	var out []capabilityprofile.Definition
	for _, s := range j.Steps {
		if !labRun.MatchString(s.Run) && !makeAccept.MatchString(s.Run) {
			continue
		}
		hosting := capabilityprofile.HostingEnvironmentLocalMachine
		if m := literalHosting.FindStringSubmatch(s.Run); m != nil {
			hosting = m[1]
		}
		for _, m := range literalProfile.FindAllStringSubmatch(s.Run, -1) {
			if d, err := cfg.catalog.Definition(hosting, m[1]); err == nil && !slices.ContainsFunc(out, func(o capabilityprofile.Definition) bool { return o.ID() == d.ID() }) {
				out = append(out, d)
			}
		}
		if j.MatrixExpression() == fromSelection(testselection.OutputCapabilityProfiles) && fromMatrix(s, variableProfile, matrixCapabilityProfile) {
			out = append(out, cfg.gateMatrix()...)
		}
	}
	return out
}

// gherkinJobs are the gate workflow's jobs that run the pull-request
// gherkin feature scenarios outside FIPS: those of the
// parallel job partitions, of the capability-profiles matrix and of the deployed
// target.
func gherkinJobs(g *Workflow) []string {
	var ids []string
	for _, j := range g.Jobs {
		switch {
		case j.MatrixExpression() == fromSelection(testselection.OutputParallelJobPartitions),
			j.MatrixExpression() == fromSelection(testselection.OutputCapabilityProfiles),
			strings.Contains(j.If, "needs.test-selection.outputs."+testselection.OutputDeployedServerJourneys+" "):
			ids = append(ids, j.ID)
		}
	}
	return ids
}

// narrowsByFeature reports a step that narrows a run to features or
// records a feature map: a run is a whole capability profile or
// parallel job partition.
func narrowsByFeature(s Step) bool {
	return strings.Contains(s.Run, "-features") || s.Env["FEATURES"] != "" || strings.HasPrefix(s.With["name"], "features-")
}

// capabilityProfilesRun holds each pull-request capability profile to the
// gate's job for its kind.
func capabilityProfilesRun(w *Workflows, cfg *config) []Finding {
	var fs findings
	g, _ := gate(w, &fs)
	if g == nil {
		return fs
	}
	for _, d := range cfg.catalog.Definitions() {
		if d.RunTriggerCadence != capabilityprofile.CadencePullRequest {
			continue
		}
		var (
			kind  string
			found = func(j *Job) bool { return false }
		)
		switch {
		case testselection.PlacedInParallelJobPartitions(d):
			kind = "the parallel job partitions' matrix"
			found = func(j *Job) bool {
				return j.MatrixExpression() == fromSelection(testselection.OutputParallelJobPartitions) &&
					slices.ContainsFunc(j.Steps, func(s Step) bool {
						return runsProfile(s, d.Name) && fromMatrix(s, partitionFlag, matrixParallelJobPartition)
					})
			}
		case d.Runs == capabilityprofile.RunsGoPackages:
			kind = "a job under the test selection's " + testselection.OutputGoAcceptance + " verdict"
			found = func(j *Job) bool {
				return strings.Contains(j.If, "needs.test-selection.outputs."+testselection.OutputGoAcceptance+" ") && slices.ContainsFunc(j.Steps, func(s Step) bool {
					return runsProfile(s, d.Name) && !strings.Contains(s.Run, "--test-selection") && strings.Contains(s.Run, "INFRAWEAVE_TEST_READS")
				})
			}
		case d.Target == capabilityprofile.TargetDeployed:
			kind = "a job under the test selection's " + testselection.OutputDeployedServerJourneys + " verdict, under --fips"
			found = func(j *Job) bool {
				return strings.Contains(j.If, "needs.test-selection.outputs."+testselection.OutputDeployedServerJourneys+" ") && slices.ContainsFunc(j.Steps, func(s Step) bool {
					return runsProfile(s, d.Name) && strings.Contains(s.Run, "--fips")
				})
			}
		default:
			kind = "the capability-profiles matrix, under --fips"
			if !testselection.InGateMatrix(d) {
				fs.add(g.File, "", "no job runs %s: it is no capability profile of the gate's matrix", d.ID())
				continue
			}
			found = func(j *Job) bool {
				return j.MatrixExpression() == fromSelection(testselection.OutputCapabilityProfiles) && slices.ContainsFunc(j.Steps, func(s Step) bool {
					return fromMatrix(s, variableProfile, matrixCapabilityProfile) && strings.Contains(s.Run, "--fips")
				})
			}
		}
		i := slices.IndexFunc(g.Jobs, func(j Job) bool { return found(&j) })
		if i < 0 {
			fs.add(g.File, "", "no job runs %s as %s", d.ID(), kind)
			continue
		}
		runsWhole(&fs, g.File, &g.Jobs[i], d)
	}
	for id, dir := range cfg.exact.runDirectories {
		j := g.Job(id)
		if j == nil || !slices.ContainsFunc(j.Steps, func(s Step) bool { return labRun.MatchString(s.Run) && strings.Contains(s.Run, "--directory "+dir) }) {
			fs.add(g.File, id, "%s does not run infraweave-lab with --directory %s", id, dir)
		}
	}
	if m := slices.IndexFunc(g.Jobs, func(j Job) bool { return j.MatrixExpression() == fromSelection(testselection.OutputCapabilityProfiles) }); m >= 0 {
		j := g.Jobs[m]
		if j.TimeoutMinutes != "${{ matrix.timeout }}" || !strings.Contains(j.Name, matrixCapabilityProfile) {
			fs.add(g.File, j.ID, "the capability-profiles matrix's job takes timeout %q and name %q, not the matrix's", j.TimeoutMinutes, j.Name)
		}
		for _, s := range j.Steps {
			if strings.Contains(s.If, "matrix.capabilityProfile") || strings.Contains(s.If, "matrix.hostingEnvironment") {
				fs.add(g.File, j.ID, "step %q runs on a capability profile's name, %q, not on its provisioned test infrastructure", s.Name, s.If)
			}
		}
	}
	return fs
}

// runsWhole holds the job running d to a whole run: no feature narrowing,
// and Docker required on local-testcontainers, where a
// gherkin feature scenario skipped for want of a daemon would pass unseen.
func runsWhole(fs *findings, file string, j *Job, d capabilityprofile.Definition) {
	for _, s := range j.Steps {
		if narrowsByFeature(s) {
			fs.add(file, j.ID, "step %q narrows %s to features or records a feature map", s.Name, d.ID())
		}
	}
	if d.ProvisionedTestInfrastructure == capabilityprofile.InfrastructureLocalTestcontainers &&
		!slices.ContainsFunc(j.Steps, func(s Step) bool {
			return labRun.MatchString(s.Run) && s.Env["INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"] == "1"
		}) {
		fs.add(file, j.ID, "the run of %s does not require Docker (INFRAWEAVE_ACCEPT_REQUIRE_DOCKER: '1')", d.ID())
	}
}

// noLiteralCatalogue refuses a matrix that lists a capability profile, a
// parallel job partition, a version control provider or a chat service by
// hand: each comes from infraweave-lab matrix. The hosting environments are the
// taxonomy's fixed values and may be literal.
func noLiteralCatalogue(w *Workflows, cfg *config) []Finding {
	var fs findings
	names := map[string]string{}
	for _, d := range cfg.catalog.Definitions() {
		names[d.Name] = "capability profile"
	}
	for _, q := range cfg.catalog.Placement().ParallelJobPartitions {
		names[q.Name] = "parallel job partition"
	}
	for _, p := range cfg.versionControlProviders {
		names[p] = "version control provider"
	}
	for _, s := range cfg.chatServices {
		names[s] = "chat service"
	}
	for _, wf := range w.Files {
		for _, j := range wf.Jobs {
			if cfg.isUnsettled(wf.File, j.ID) || j.Matrix.Kind != yaml.MappingNode {
				continue
			}
			literals(&j.Matrix, false, func(v string) {
				if what, ok := names[v]; ok {
					fs.add(wf.File, j.ID, "the matrix lists %s %s by hand, not from infraweave-lab matrix", what, v)
				}
			})
		}
	}
	return fs
}

// literals calls fn with every scalar value under n, keys left out.
func literals(n *yaml.Node, key bool, fn func(string)) {
	switch n.Kind {
	case yaml.ScalarNode:
		if !key {
			fn(n.Value)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			literals(n.Content[i+1], false, fn)
		}
	case yaml.SequenceNode, yaml.DocumentNode:
		for _, c := range n.Content {
			literals(c, false, fn)
		}
	case yaml.AliasNode:
	}
}

var selectionOutputRef = regexp.MustCompile(`needs\.test-selection\.outputs\.([a-z0-9-]+)`)

// outputsDeclared holds the test selection job's outputs to the test selection's: each one
// the test selection writes is declared from its step, beside the merge base the
// job's merge-base step names, and each is read by some job.
func outputsDeclared(w *Workflows, cfg *config) []Finding {
	var fs findings
	g, _ := gate(w, &fs)
	if g == nil {
		return fs
	}
	p := g.Job("test-selection")
	if p == nil {
		fs.add(g.File, "test-selection", "the gate workflow has no test selection job")
		return fs
	}
	declared := slices.Sorted(mapKeys(p.Outputs))
	want := slices.Sorted(slices.Values(append(slices.Clone(cfg.selectionOutputs), mergeBaseOutput)))
	if !slices.Equal(declared, want) {
		fs.add(g.File, p.ID, "the test selection job declares outputs %v, not the test selection's and %s, %v", declared, mergeBaseOutput, want)
	}
	for name, v := range p.Outputs {
		if name == mergeBaseOutput {
			if v != stepMergeBase {
				fs.add(g.File, p.ID, "output %s is %q, not the merge-base step's %s", name, v, stepMergeBase)
			}
			continue
		}
		if v != "${{ steps.test-selection.outputs."+name+" }}" {
			fs.add(g.File, p.ID, "output %s is %q, not the test selection step's", name, v)
		}
	}
	read := map[string]bool{}
	for _, m := range selectionOutputRef.FindAllStringSubmatch(g.Raw, -1) {
		read[m[1]] = true
	}
	if got := slices.Sorted(mapKeys(read)); !slices.Equal(got, declared) {
		fs.add(g.File, "", "the jobs read test selection outputs %v; the test selection job declares %v", got, declared)
	}
	if !slices.ContainsFunc(p.Steps, func(s Step) bool {
		return s.ID == "test-selection" && strings.Contains(s.Run, `select-tests --head "$GITHUB_SHA"`) &&
			regexp.MustCompile(`select-tests --read "\$selection" --format github-output \| tee -a "\$GITHUB_OUTPUT"`).MatchString(s.Run)
	}) {
		fs.add(g.File, p.ID, "no step test selection selects the merge commit and writes the test selection's github-output to GITHUB_OUTPUT")
	}
	return fs
}

func mapKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// reports are the gate workflow's report jobs, which never decide a
// merge.
var reports = []string{"timings", "misses"}

// gateNeeds holds the gate job to testselection.GateJobs and the test selection's
// expression, and every other job to something the gate waits for.
func gateNeeds(w *Workflows, cfg *config) []Finding {
	var fs findings
	g, gj := gate(w, &fs)
	if g == nil {
		return fs
	}
	want := make([]string, 0, len(cfg.gateJobs))
	for _, j := range cfg.gateJobs {
		want = append(want, j.Job)
	}
	if !slices.Equal(gj.Needs, want) {
		fs.add(g.File, gj.ID, "the gate needs %v, not the test selection's gate jobs %v", gj.Needs, want)
	}
	reached := map[string]bool{}
	var walk func(ids []string)
	walk = func(ids []string) {
		for _, id := range ids {
			if j := g.Job(id); j != nil && !reached[id] {
				reached[id] = true
				walk(j.Needs)
			}
		}
	}
	walk(gj.Needs)
	for _, j := range g.Jobs {
		if j.ID != gj.ID && !slices.Contains(reports, j.ID) && !reached[j.ID] {
			fs.add(g.File, j.ID, "the gate passes without %s", j.ID)
		}
	}
	if gj.If != "always()" {
		fs.add(g.File, gj.ID, "the gate runs under %q, not always()", gj.If)
	}
	expr := "${{ " + testselection.GateExpressionFor(cfg.gateJobs) + " }}"
	if !slices.ContainsFunc(gj.Steps, func(s Step) bool { return s.If == expr && strings.Contains(s.Run, "exit 1") }) {
		fs.add(g.File, gj.ID, "no step of the gate fails under the test selection's gate expression")
	}
	for _, gjob := range cfg.gateJobs {
		j := g.Job(gjob.Job)
		if j == nil {
			fs.add(g.File, gjob.Job, "gate job %s does not exist", gjob.Job)
			continue
		}
		if gjob.Output == "" && j.If != "" && j.If != "always()" && j.If != passedCondition {
			fs.add(g.File, j.ID, "%s runs on every pull request, yet under %q", j.ID, j.If)
		}
	}
	return fs
}

// collectors are the gate jobs that merge what other jobs recorded, which
// run after every job they need passed or was skipped, and afterFailures
// the one that checks every FIPS job's receipt whatever its result.
var (
	collectors    = []string{"coverage", "maps"}
	afterFailures = "fips-only"
)

// selectionGated holds each gate job the test selection may leave out to the test selection's
// verdict for it: it needs sel, runs under that output alone, after the
// jobs it collects for a collector, or after any result for fips-only, and
// needs nothing else but the jobs whose artifacts it downloads.
func selectionGated(w *Workflows, cfg *config) []Finding {
	var fs findings
	g, _ := gate(w, &fs)
	if g == nil {
		return fs
	}
	gated := map[string]bool{}
	for _, gjob := range cfg.gateJobs {
		j := g.Job(gjob.Job)
		if gjob.Output == "" || j == nil {
			continue
		}
		gated[j.ID] = true
		want := selectionVerdict(gjob.Output)
		switch {
		case slices.Contains(collectors, j.ID):
			want = collecting(gjob.Output)
		case j.ID == afterFailures:
			want = afterAny(gjob.Output)
		}
		if !slices.Contains(j.Needs, "test-selection") || j.If != want {
			fs.add(g.File, j.ID, "%s runs under %q after %v, not under %q, the test selection's %s", j.ID, j.If, j.Needs, want, gjob.Output)
		}
		for _, n := range j.Needs {
			if n == "test-selection" {
				continue
			}
			if dep := g.Job(n); dep == nil || !downloadsFrom(j, dep) {
				fs.add(g.File, j.ID, "%s waits for %s, whose artifacts it does not download", j.ID, n)
			}
		}
	}
	// A job outside the gate's list decides its own run only by the test selection
	// or by the results of the jobs it collects.
	fixed := map[string]string{"misses": missesCondition, "timings": gateTimings}
	for _, j := range g.Jobs {
		want, ok := fixed[j.ID]
		switch {
		case j.If == "" || j.Name == gateJobName || gated[j.ID]:
		case ok && j.If != want:
			fs.add(g.File, j.ID, "%s runs under %q, not %q", j.ID, j.If, want)
		case !ok && !strings.HasPrefix(j.If, "needs.test-selection.outputs."):
			fs.add(g.File, j.ID, "%s runs under %q, which the test selection does not decide", j.ID, j.If)
		}
	}
	return fs
}

// downloadsFrom reports whether j downloads an artifact dep uploads.
func downloadsFrom(j, dep *Job) bool {
	var patterns []string
	for _, d := range j.Downloads() {
		patterns = append(patterns, cmp.Or(d.With["pattern"], d.With["name"]))
	}
	for _, s := range j.Steps {
		if strings.Contains(s.Run, "gh run download") {
			for _, m := range runDownloadPrefix.FindAllStringSubmatch(s.Run, -1) {
				patterns = append(patterns, m[1]+"*")
			}
		}
	}
	for _, pattern := range patterns {
		if slices.ContainsFunc(dep.Uploads(), func(u Step) bool { return matches(pattern, u.With["name"]) }) {
			return true
		}
	}
	return false
}

// runDownloadPrefix is the artifact name prefix a step that fetches a run's
// artifacts one by one with gh run download selects them by.
var runDownloadPrefix = regexp.MustCompile(`startswith\("([^"]+)"\)`)

var (
	// testCommand is a step that runs tests.
	testCommand = regexp.MustCompile(`\bgo test\b|\bmake (test|accept)\b|infraweave-lab"? (run|unit) `)
	prMerge     = regexp.MustCompile(`\bgh pr merge\b`)
)

// oneGatingRun holds the pull request's run to being the only gating run:
// the gate runs on pull requests and on the publish workflow's call
// alone, only the listed workflows run on pull requests, nothing runs on a
// merge queue or a pull request target, nothing merges a pull request,
// and a push runs tests only through the gate the publish workflow calls,
// on a pushed commit no landed run tested, which publishLanded holds.
func oneGatingRun(w *Workflows, cfg *config) []Finding {
	var fs findings
	g, _ := gate(w, &fs)
	if g != nil && (len(g.Triggers) != 2 || !g.Triggers["pull_request"] || !g.Triggers["workflow_call"]) {
		fs.add(g.File, "", "the gate workflow runs on %v, not pull requests and the publish workflow's call alone", slices.Sorted(mapKeys(g.Triggers)))
	}
	if g != nil {
		for _, wf := range w.Files {
			for _, j := range wf.Jobs {
				if j.Uses == workflowsPath+g.File && wf.File != cfg.publishWorkflow {
					fs.add(wf.File, j.ID, "%s calls the gate; only %s records a pushed commit with it", j.ID, cfg.publishWorkflow)
				}
			}
		}
	}
	for _, file := range cfg.pullRequestWorkflows {
		if w.File(file) == nil {
			fs.add(file, "", "pullRequestWorkflows names %s, which does not exist", file)
		}
	}
	for _, file := range cfg.exact.absentWorkflows {
		if w.File(file) != nil {
			fs.add(file, "", "%s exists", file)
		}
	}
	for _, wf := range w.Files {
		if wf.Triggers["pull_request"] != slices.Contains(cfg.pullRequestWorkflows, wf.File) {
			fs.add(wf.File, "", "%s runs on pull requests: %t; pullRequestWorkflows lists it: %t",
				wf.File, wf.Triggers["pull_request"], slices.Contains(cfg.pullRequestWorkflows, wf.File))
		}
		for _, event := range []string{"pull_request_target", "merge_group"} {
			if wf.Triggers[event] {
				fs.add(wf.File, "", "%s runs on %s", wf.File, event)
			}
		}
		for _, j := range wf.Jobs {
			for _, s := range j.Steps {
				if prMerge.MatchString(s.Run) {
					fs.add(wf.File, j.ID, "step %q merges a pull request", s.Name)
				}
				if wf.Triggers["push"] && testCommand.MatchString(s.Run) {
					fs.add(wf.File, j.ID, "a push runs tests in step %q: the pull request's run tested the tree", s.Name)
				}
			}
		}
	}
	return fs
}

// noPullRequestPathFilters refuses a workflow whose pull_request trigger
// filters by the paths a pull request changes: what runs on a pull request
// is the test selection's decision alone, and a path list written by hand misses an
// input the import graph and the read map would select.
func noPullRequestPathFilters(w *Workflows, _ *config) []Finding {
	var fs findings
	for _, wf := range w.Files {
		for _, key := range wf.PullRequestPathFilters {
			fs.add(wf.File, "", "on.pull_request sets %s: the test selection decides what runs on a pull request", key)
		}
	}
	return fs
}

var mapsLanded = regexp.MustCompile(`infraweave-lab"? maps landed `)

// publishLanded holds the push to main to publishing what the landed pull
// request's run recorded, under the names the gate uploads and the sel,
// baseline fetch and go-cache read.
func publishLanded(w *Workflows, cfg *config) []Finding {
	var fs findings
	g, _ := gate(w, &fs)
	var p *Workflow
	var find *Job
	for _, wf := range w.Files {
		for i := range wf.Jobs {
			if wf.Triggers["push"] && wf.Jobs[i].Runs(mapsLanded) {
				p, find = wf, &wf.Jobs[i]
			}
		}
	}
	if g == nil || p == nil {
		fs.add("", "", "no workflow on push runs infraweave-lab maps landed")
		return fs
	}
	if !slices.ContainsFunc(find.Steps, func(s Step) bool {
		return s.ID == "find" && strings.Contains(s.Run, `maps landed --commit "$GITHUB_SHA" --output "$GITHUB_OUTPUT"`)
	}) {
		fs.add(p.File, find.ID, "no step find takes the landed run of the pushed commit into GITHUB_OUTPUT")
	}
	if find.Runs(regexp.MustCompile(`\bgh api\b`)) {
		fs.add(p.File, find.ID, "the run is looked up in shell beside maps landed")
	}
	publishNeeds(&fs, p, find, recordsOnPush(&fs, g, p, find))
	type upload struct{ name, pathSuffix string }
	published := []upload{{"selection-maps-${{ github.sha }}", "/reads.json"}, {"coverage-baseline-${{ github.sha }}", ""}}
	for _, u := range published {
		for _, wf := range []*Workflow{g, p} {
			if !slices.ContainsFunc(wf.Jobs, func(j Job) bool {
				return slices.ContainsFunc(j.Uploads(), func(s Step) bool {
					return s.With["name"] == u.name && s.With["retention-days"] == "90" && (wf == g || strings.HasSuffix(s.With["path"], u.pathSuffix))
				})
			}) {
				fs.add(wf.File, "", "no job uploads %s for 90 days", u.name)
			}
		}
	}
	for _, want := range []struct {
		what string
		ok   func(Step) bool
	}{
		{"rekeys the read map to the pushed commit and joins no misses", func(s Step) bool {
			return strings.Contains(s.Run, " maps publish ") && strings.Contains(s.Run, `--commit "$GITHUB_SHA"`) && !strings.Contains(s.Run, "--misses")
		}},
		{"rekeys the coverage baseline to the pushed commit", func(s Step) bool {
			return strings.Contains(s.Run, " baseline publish ") && strings.Contains(s.Run, `--commit "$GITHUB_SHA"`)
		}},
		{"checks the newest maps whatever it published", func(s Step) bool { return strings.Contains(s.Run, `infraweave-lab" maps check`) && s.If == "" }},
	} {
		if !slices.ContainsFunc(p.Jobs, func(j Job) bool { return slices.ContainsFunc(j.Steps, want.ok) }) {
			fs.add(p.File, "", "the publish workflow no longer %s", want.what)
		}
	}
	if regexp.MustCompile(`selector-misses-`).MatchString(p.Raw) {
		fs.add(p.File, "", "the publish workflow joins confirmed misses")
	}
	if p.File != cfg.publishWorkflow {
		fs.add(p.File, "", "the publish workflow is %s; gocache wait reads the runs of %s", p.File, cfg.publishWorkflow)
	}
	publishesCaches(&fs, g, p)
	return fs
}

// publishNeeds holds each job of the publish workflow p to publishing
// after the found run alone, or, when it publishes what the pushed
// commit's record uploads, after record too, whether record ran or was
// skipped. The maps check and the caches wait for record: its run
// uploads what they check and save.
func publishNeeds(fs *findings, p *Workflow, find, record *Job) {
	for _, j := range p.Jobs {
		switch {
		case j.ID == find.ID || record != nil && j.ID == record.ID:
		case slices.Equal(j.Needs, []string{find.ID}):
			if record != nil && (checksMaps(j) || savesCache(j) && !savesToolCache(j)) {
				fs.add(p.File, j.ID, "%s does not wait for %s, whose run uploads what it publishes", j.ID, record.ID)
			}
		case record != nil && slices.Equal(j.Needs, []string{find.ID, record.ID}):
			if want := "${{ !cancelled() && needs." + find.ID + ".result == 'success'"; !strings.HasPrefix(j.If, want) {
				fs.add(p.File, j.ID, "%s runs under %q, not after %s ran or was skipped", j.ID, j.If, record.ID)
			}
		default:
			fs.add(p.File, j.ID, "%s publishes after %v, not after the found run and the pushed commit's record alone", j.ID, j.Needs)
		}
	}
}

// workflowsPath is how a job names a reusable workflow of the repository.
const workflowsPath = "./.github/workflows/"

// The values the gate's call on a pushed commit is held to.
const (
	// gateConcurrency keys a pull request's runs by its ref, so a newer
	// push cancels the older run, and a pushed commit's by the commit, so
	// one push to main never cancels another's recording.
	gateConcurrency = "quality-gate-${{ github.event_name == 'pull_request' && github.ref || github.sha }}"
	// selectsFromBase is the test selection's command: a pushed commit is
	// on origin/main, whose merge-base with it is itself, so the call's
	// base names the commit to diff from; a pull request passes none.
	selectsFromBase = `select-tests --head "$GITHUB_SHA" ${BASE:+--base "$BASE"}`
	inputsBase      = "${{ inputs.base }}"
	// headFallback and baseFallback are the pull request's head and base,
	// or on a pushed commit the call's inputs.
	headFallback = "${{ github.event.pull_request.head.sha || inputs.head }}"
	baseFallback = "${{ github.event.pull_request.base.sha || inputs.base }}"
	// packsRun is the run whose cache packs the publish workflow saves:
	// the landed run's, or this one's when it ran the gate.
	packsRun = "${{ needs.find.outputs.run || github.run_id }}"
)

// callOutputs are the test selection outputs the gate's call returns: what
// the pushed commit's run recorded, the record its test selection read for
// the rest, and whether its jobs packed the Go cache.
var callOutputs = []string{
	testselection.OutputGoTestsMode, testselection.OutputMaps, testselection.OutputRecordsCoverage, testselection.OutputRecordsReads,
}

// recordsOnPush holds the publish workflow to running the gate on a
// pushed commit no landed run tested, and the gate to being callable for
// it, and returns the job that calls it, or nil. The call's run uploads
// the commit's selection maps and coverage baseline in the publish run,
// so the record is a run on main's like any published one.
func recordsOnPush(fs *findings, g, p *Workflow, find *Job) *Job {
	callable(fs, g)
	i := slices.IndexFunc(p.Jobs, func(j Job) bool { return j.Uses == workflowsPath+g.File })
	if i < 0 {
		fs.add(p.File, "", "no job of the publish workflow runs the gate on a pushed commit no landed run tested")
		return nil
	}
	r := &p.Jobs[i]
	if want := "needs." + find.ID + ".outputs.run == ''"; r.If != want || !slices.Equal(r.Needs, []string{find.ID}) {
		fs.add(p.File, r.ID, "%s runs under %q after %v, not %q after %s", r.ID, r.If, r.Needs, want, find.ID)
	}
	for _, in := range []struct{ name, want string }{{"head", "${{ github.sha }}"}, {"base", "${{ github.event.before }}"}} {
		if r.With[in.name] != in.want {
			fs.add(p.File, r.ID, "%s passes %s %q, not %q", r.ID, in.name, r.With[in.name], in.want)
		}
	}
	asked := gatePermissions(g)
	for _, scope := range slices.Sorted(mapKeys(asked)) {
		if permissionRank(r.Permissions[scope]) < permissionRank(asked[scope]) {
			fs.add(p.File, r.ID, "%s grants %s %q, and the gate's jobs ask for %q", r.ID, scope, r.Permissions[scope], asked[scope])
		}
	}
	mapsJob := ""
	if j := slices.IndexFunc(p.Jobs, checksMaps); j >= 0 {
		mapsJob = p.Jobs[j].ID
	}
	if !slices.ContainsFunc(p.Jobs, func(j Job) bool {
		return slices.ContainsFunc(j.Steps, func(s Step) bool {
			return s.Env["MAPS"] == "${{ needs."+r.ID+".outputs.maps }}" && strings.Contains(s.If, "needs."+r.ID+".result == 'success'") &&
				strings.Contains(s.Run, `maps fetch -o`) && strings.Contains(s.Run, `baseline fetch -o`)
		})
	}) {
		fs.add(p.File, mapsJob, "no step fetches, from the record the pushed commit's test selection read, what its run did not record")
	}
	if c := slices.IndexFunc(p.Jobs, func(j Job) bool { return savesCache(j) && !savesToolCache(j) }); c >= 0 {
		cj := &p.Jobs[c]
		if u := slices.IndexFunc(cj.Steps, func(s Step) bool { return s.ID == "unpack" }); u >= 0 && cj.Steps[u].Env["RUN"] != packsRun {
			fs.add(p.File, cj.ID, "the cache packs come from %q, not the landed run or this one", cj.Steps[u].Env["RUN"])
		}
		if !strings.Contains(cj.If, "needs."+r.ID+".result == 'success' && needs."+r.ID+".outputs."+testselection.OutputGoTestsMode+" == 'all'") {
			fs.add(p.File, cj.ID, "the caches are not saved from the pushed commit's run in mode all")
		}
	}
	return r
}

// callable holds the gate to the call the publish workflow makes: the
// head and base inputs, the outputs that say what the run recorded, a
// concurrency group no other push's run shares, a test selection that
// diffs from the base, and every reference to the pull request's head or
// base falling back to the inputs, but the miss report's, which a pushed
// commit's run skips.
func callable(fs *findings, g *Workflow) {
	if want := []string{"base", "head"}; !slices.Equal(g.CallInputs, want) {
		fs.add(g.File, "", "the gate's workflow_call takes the inputs %v, not %v", g.CallInputs, want)
	}
	for _, name := range callOutputs {
		if want := "${{ jobs.test-selection.outputs." + name + " }}"; g.CallOutputs[name] != want {
			fs.add(g.File, "", "the gate's workflow_call output %s is %q, not %q", name, g.CallOutputs[name], want)
		}
	}
	if g.Concurrency.Group != gateConcurrency {
		fs.add(g.File, "", "the gate's concurrency group is %q; a pushed commit's run would cancel another's", g.Concurrency.Group)
	}
	if p := g.Job("test-selection"); p != nil && !slices.ContainsFunc(p.Steps, func(s Step) bool {
		return s.ID == "test-selection" && s.Env["BASE"] == inputsBase && strings.Contains(s.Run, selectsFromBase)
	}) {
		fs.add(g.File, p.ID, "the test selection does not diff from the base input when the publish workflow calls the gate")
	}
	for _, j := range g.Jobs {
		if j.ID == "misses" {
			continue
		}
		for _, s := range j.Steps {
			for _, k := range slices.Sorted(mapKeys(s.Env)) {
				if v := s.Env[k]; strings.Contains(v, "github.event.pull_request.") && v != headFallback && v != baseFallback {
					fs.add(g.File, j.ID, "%s is %q, which a pushed commit's run leaves empty", k, v)
				}
			}
		}
	}
}

// gatePermissions are the highest permission each scope is given by a job
// of the gate: a workflow that calls it grants at least these, or the call
// does not start.
func gatePermissions(g *Workflow) map[string]string {
	out := map[string]string{}
	for _, j := range g.Jobs {
		for scope, level := range j.Permissions {
			if permissionRank(level) > permissionRank(out[scope]) {
				out[scope] = level
			}
		}
	}
	return out
}

// permissionRank orders none, read and write.
func permissionRank(level string) int {
	switch level {
	case "write":
		return 2
	case "read":
		return 1
	}
	return 0
}

// checksMaps reports whether the job runs maps check.
func checksMaps(j Job) bool {
	return slices.ContainsFunc(j.Steps, func(s Step) bool { return strings.Contains(s.Run, `infraweave-lab" maps check`) })
}

// publishesCaches holds the publish workflow to saving, from the landed
// run's packs, every Go cache the gate's jobs pack, under the keys
// go-cache restores.
func publishesCaches(fs *findings, g, p *Workflow) {
	caches := slices.IndexFunc(p.Jobs, func(j Job) bool { return savesCache(j) && !savesToolCache(j) })
	if caches < 0 {
		fs.add(p.File, "", "the publish workflow saves no Go cache")
		return
	}
	cj := &p.Jobs[caches]
	if cj.Name != gocache.CacheJobName {
		fs.add(p.File, cj.ID, "the cache job is named %q; gocache wait reads its legs by %q", cj.Name, gocache.CacheJobName)
	}
	if got, want := savedSystems(cj), packedSystems(g); !slices.Equal(got, want) {
		fs.add(p.File, cj.ID, "the publish workflow saves the Go caches of %v; the gate's jobs pack %v", got, want)
	}
	if !slices.ContainsFunc(cj.Steps, func(s Step) bool {
		return s.ID == "unpack" && strings.Contains(s.Run, `pattern="go-cache-$KIND-$RUNNER_OS-$RUNNER_ARCH-*"`) &&
			strings.Contains(s.Run, `GOCACHE="$RUNNER_TEMP/lab-cache" go build`) && strings.Contains(s.Run, `gocache unpack --directory "$build"`)
	}) {
		fs.add(p.File, cj.ID, "no step unpack unpacks the landed run's packs of the job's system and kind into a cache infraweave-lab's build stays out of")
	}
	for key, path := range SavedCaches {
		if !slices.ContainsFunc(cj.Steps, func(s Step) bool {
			return strings.HasPrefix(s.Uses, "actions/cache/save@") && s.With["key"] == key && s.With["path"] == path
		}) {
			fs.add(p.File, cj.ID, "the publish workflow does not save %s from %s", key, path)
		}
	}
	publishesToolCache(fs, p)
}

// savedSystems are the "<os> <kind>" legs of the publish workflow's cache
// job.
func savedSystems(j *Job) []string {
	var out []string
	if j.Matrix.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(j.Matrix.Content); i += 2 {
		if j.Matrix.Content[i].Value != "include" {
			continue
		}
		for _, leg := range j.Matrix.Content[i+1].Content {
			var l struct{ OS, Kind string }
			_ = leg.Decode(&l) // a leg of another shape names no system
			out = append(out, l.OS+" "+l.Kind)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// packedSystems are the "<os> <kind>" of every gate job that packs the Go
// cache it used, its runner's system or each of its matrix's os values.
func packedSystems(g *Workflow) []string {
	var out []string
	for _, j := range g.Jobs {
		i := slices.IndexFunc(j.Steps, func(s Step) bool { return s.Uses == "./.github/actions/go-cache-pack" })
		if i < 0 {
			continue
		}
		kind := cmp.Or(j.Steps[i].With["kind"], "go")
		systems := []string{j.RunsOn}
		if j.RunsOn == "${{ matrix.os }}" {
			systems = matrixValues(&j.Matrix, "os")
			// The test selection's systems are every one whenever the job packs.
			if slices.Equal(systems, []string{fromSelection(testselection.OutputUnitSystems)}) {
				systems = testselection.UnitSystems()
			}
		}
		for _, os := range systems {
			out = append(out, os+" "+kind)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// matrixValues are a literal matrix's values of key.
func matrixValues(m *yaml.Node, key string) []string {
	if m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return scalars(*m.Content[i+1])
		}
	}
	return nil
}

// goCache holds every Go job of a workflow that runs tests to main's
// caches in place of setup-go's, so Go's test cache replays what did not
// change, and the jobs that pack what they used to the order that keeps Go's test
// cache replaying unchanged packages.
func goCache(w *Workflows, cfg *config) []Finding {
	var fs findings
	g, _ := gate(w, &fs)
	keysOnTheMergeBase(&fs, w, g)
	var goPackers []string
	var goPackerIf string
	for _, wf := range w.Files {
		for _, j := range wf.Jobs {
			toolsCacheOnly(&fs, wf.File, &j)
		}
		if !slices.ContainsFunc(wf.Jobs, func(j Job) bool { return j.Runs(testCommand) }) {
			continue
		}
		for _, j := range wf.Jobs {
			setup := slices.IndexFunc(j.Steps, func(s Step) bool { return strings.HasPrefix(s.Uses, "actions/setup-go@") })
			if setup < 0 {
				continue
			}
			if j.Steps[setup].With["cache"] != "false" {
				fs.add(wf.File, j.ID, "setup-go restores its own cache")
			}
			if jobTimingsOnly(&j) || !slices.ContainsFunc(j.Steps[setup+1:], func(s Step) bool { return goCommand.MatchString(s.Run) }) {
				continue
			}
			if setup+1 >= len(j.Steps) || j.Steps[setup+1].Uses != "./.github/actions/go-cache" {
				fs.add(wf.File, j.ID, "main's Go cache is not restored straight after setting up Go")
				continue
			}
			kind := cmp.Or(j.Steps[setup+1].With["kind"], "go")
			if (kind == "fips") != strings.Contains(j.Name, "fips=true") {
				fs.add(wf.File, j.ID, "the job named %q restores main's %s cache", j.Name, kind)
			}
			pack := slices.IndexFunc(j.Steps, func(s Step) bool { return s.Uses == "./.github/actions/go-cache-pack" })
			if pack < 0 {
				continue
			}
			packs(&fs, wf.File, &j, kind, pack)
			if want, ok := cfg.exact.packNames[j.ID]; ok && wf == g && j.Steps[pack].With["name"] != want {
				fs.add(wf.File, j.ID, "%s packs its Go cache entries as %q, not %q", j.ID, j.Steps[pack].With["name"], want)
			}
			if wf == g && kind == "go" {
				goPackers = append(goPackers, j.ID)
				if packIf := j.Steps[pack].If; len(goPackers) > 1 && goPackerIf != packIf {
					fs.add(wf.File, j.ID, "%s packs main's go cache under %q; %v pack it under %q: a system's cache is packed from all its jobs or none",
						j.ID, packIf, goPackers[:len(goPackers)-1], goPackerIf)
				}
				goPackerIf = j.Steps[pack].If
			}
		}
	}
	return fs
}

// The names by which a restore of main's Go cache says whose cache it is.
const (
	goCacheAction = "./.github/actions/go-cache"
	// goCacheKey is the key go-cache restores the build and test cache
	// under: the prefix publish saves under and the commit input. Any
	// other commit, the pull request's recorded base among them, misses
	// the cache the checkout merges into and restores the newest of the
	// prefix in its place.
	goCacheKey = "${{ steps.name.outputs.prefix }}${{ inputs.commit }}"
	// mergeBaseOutput is the test selection job's output naming the commit the
	// checkout merges into, from its merge-base step.
	mergeBaseOutput    = "merge-base"
	selectionMergeBase = "${{ needs.test-selection.outputs." + mergeBaseOutput + " }}"
	stepMergeBase      = "${{ steps.merge-base.outputs.commit }}"
	// mergeBaseCommand is the merge-base step's: the first parent of the
	// pull request's merge commit, GITHUB_SHA.
	mergeBaseCommand = `commit=$(git rev-parse --verify 'HEAD^1')`
	// ownCommit is the commit a workflow no pull request runs is on.
	ownCommit = "${{ github.sha }}"
	// selectionBudget is the test selection job's own minutes, beside the waits'.
	selectionBudget = 10
)

// waitCommand is the test selection job's wait for the merge base's go cache.
var waitCommand = regexp.MustCompile(`infraweave-lab"? gocache wait --commit "\$MERGE_BASE" --systems "\$SYSTEMS"`)

// mapsWaitCommand is the test selection job's wait for the merge base's
// landed run, which records the maps the test selection reads.
var mapsWaitCommand = regexp.MustCompile(`infraweave-lab"? maps wait --commit "\$MERGE_BASE"`)

// keysOnTheMergeBase holds every restore of main's build and test cache
// to the commit the job tests: the go-cache action keys it by its commit
// input alone, the gate's jobs pass the test selection's merge-base output, the test selection
// job its merge-base step's, and a workflow no pull request runs the
// commit it runs on. A key of another commit restores without a finding
// in the run, only replaying less.
func keysOnTheMergeBase(fs *findings, w *Workflows, g *Workflow) {
	switch a := w.Actions[goCacheAction]; {
	case a == nil:
		fs.add(goCacheAction, "", "the go-cache action is not loaded, so its restore key goes unchecked")
	case !slices.ContainsFunc(a.Steps, func(s Step) bool {
		return strings.HasPrefix(s.Uses, "actions/cache/restore@") && s.With["path"] == "${{ steps.name.outputs.build }}" &&
			s.With["key"] == goCacheKey && s.With["restore-keys"] == "${{ steps.name.outputs.prefix }}"
	}):
		fs.add(goCacheAction, "", "no step restores the build and test cache under %s, the newest of its prefix standing in", goCacheKey)
	case a.Inputs["commit"] != "":
		fs.add(goCacheAction, "", "the commit input defaults to %q, which a job naming no commit would restore", a.Inputs["commit"])
	}
	for _, wf := range w.Files {
		for _, j := range wf.Jobs {
			for _, s := range j.Steps {
				if s.Uses != goCacheAction {
					continue
				}
				commit := s.With["commit"]
				switch {
				case s.With["build"] == "false":
					if commit != "" {
						fs.add(wf.File, j.ID, "%s restores no build and test cache, yet names commit %q", j.ID, commit)
					}
				case wf != g:
					if commit != ownCommit {
						fs.add(wf.File, j.ID, "%s restores main's Go cache of %q, not of the commit it runs on, %s", j.ID, commit, ownCommit)
					}
				case j.ID == "test-selection":
					if commit != stepMergeBase {
						fs.add(wf.File, j.ID, "the test selection job restores main's Go cache of %q, not of its merge-base step's %s", commit, stepMergeBase)
					}
				case commit != selectionMergeBase || !slices.Contains(j.Needs, "test-selection"):
					fs.add(wf.File, j.ID, "%s restores main's Go cache of %q, not of the test selection's merge base %s", j.ID, commit, selectionMergeBase)
				}
			}
		}
	}
	if g != nil {
		if p := g.Job("test-selection"); p != nil {
			namesTheMergeBase(fs, g.File, p)
		}
	}
}

// namesTheMergeBase holds the test selection job to naming the merge base before it
// restores, to waiting before it selects for the run that landed the merge
// base to record it, and to waiting, when the unit jobs run, for main's
// publish of that commit's go cache, within the bounds its timeout holds.
func namesTheMergeBase(fs *findings, file string, p *Job) {
	named := slices.IndexFunc(p.Steps, func(s Step) bool { return s.ID == "merge-base" && strings.Contains(s.Run, mergeBaseCommand) })
	restore := slices.IndexFunc(p.Steps, func(s Step) bool { return s.Uses == goCacheAction })
	if named < 0 || restore >= 0 && restore < named {
		fs.add(file, p.ID, "no step merge-base names the merge commit's first parent with %s before the test selection job restores", mergeBaseCommand)
	}
	selected := slices.IndexFunc(p.Steps, func(s Step) bool { return s.ID == "test-selection" })
	waits := slices.IndexFunc(p.Steps, func(s Step) bool {
		return waitCommand.MatchString(s.Run) && s.If == "steps.test-selection.outputs."+testselection.OutputGoTests+" == 'true'" &&
			s.Env["MERGE_BASE"] == stepMergeBase && s.Env["SYSTEMS"] == "${{ steps.test-selection.outputs."+testselection.OutputUnitSystems+" }}" &&
			s.Env["GH_TOKEN"] == "${{ github.token }}"
	})
	if waits < 0 || waits < selected {
		fs.add(file, p.ID, "no step after the test selection waits, when the unit jobs run, for the go cache of the merge base on the unit jobs' systems")
	}
	mapsWaits := slices.IndexFunc(p.Steps, func(s Step) bool {
		return mapsWaitCommand.MatchString(s.Run) && s.If == "" && s.Env["MERGE_BASE"] == stepMergeBase && s.Env["GH_TOKEN"] == "${{ github.token }}"
	})
	if mapsWaits < 0 || selected >= 0 && mapsWaits > selected {
		fs.add(file, p.ID, "no step before the test selection waits, with maps wait, for the landed run of the merge base")
	}
	if p.Permissions["actions"] != "read" {
		fs.add(file, p.ID, "the test selection job's actions permission is %q; the wait reads the publish run with read", p.Permissions["actions"])
	}
	bound := int(gocache.PublishBound / time.Minute)
	landed := int(readmap.LandedBound / time.Minute)
	if minutes, err := strconv.Atoi(p.TimeoutMinutes); err != nil || minutes < selectionBudget+landed+bound {
		fs.add(file, p.ID, "the test selection job's timeout-minutes is %q, not the test selection's %d, the landed run wait's %d and the go cache wait's %d",
			p.TimeoutMinutes, selectionBudget, landed, bound)
	}
}

// ToolCacheKey is the key under which the publish workflow saves the
// cache of the tools under tools/, which go-cache restores for kind tools
// by its prefix up to the commit.
const ToolCacheKey = "go-cache-v1-tools-${{ runner.os }}-${{ runner.arch }}-${{ github.sha }}"

// goCacheKinds are the values of go-cache's kind input.
var goCacheKinds = []string{"go", "fips", "tools"}

func savesCache(j Job) bool {
	return slices.ContainsFunc(j.Steps, func(s Step) bool { return strings.HasPrefix(s.Uses, "actions/cache/save@") })
}

func savesToolCache(j Job) bool {
	return slices.ContainsFunc(j.Steps, func(s Step) bool {
		return strings.HasPrefix(s.Uses, "actions/cache/save@") && s.With["key"] == ToolCacheKey
	})
}

// toolsCacheOnly holds a job that restores the tools cache to what the
// cache holds: Linux builds of the tools alone. A job that runs a test
// binary of the module restores the whole cache, which replays its tests;
// a tools cache would build every package under test from nothing. Any
// other kind is a typo that restores a cache nothing publishes.
func toolsCacheOnly(fs *findings, file string, j *Job) {
	for _, s := range j.Steps {
		if s.Uses != "./.github/actions/go-cache" {
			continue
		}
		kind := cmp.Or(s.With["kind"], "go")
		switch {
		case !slices.Contains(goCacheKinds, kind):
			fs.add(file, j.ID, "go-cache restores kind %q, which nothing publishes; the kinds are %v", kind, goCacheKinds)
		case kind != "tools":
		case j.Runs(testCommand):
			fs.add(file, j.ID, "%s restores the tools cache and runs tests, which need main's whole Go cache", j.ID)
		case j.RunsOn != "ubuntu-latest":
			fs.add(file, j.ID, "%s restores the tools cache on %q; it is built on ubuntu-latest alone", j.ID, j.RunsOn)
		}
	}
}

// publishesToolCache holds the publish workflow to building every tool
// into a clean build cache and saving that directory under ToolCacheKey,
// on Linux, where the jobs that restore it run.
func publishesToolCache(fs *findings, p *Workflow) {
	i := slices.IndexFunc(p.Jobs, savesToolCache)
	if i < 0 {
		fs.add(p.File, "", "the publish workflow does not save %s", ToolCacheKey)
		return
	}
	j := &p.Jobs[i]
	if j.RunsOn != "ubuntu-latest" {
		fs.add(p.File, j.ID, "the tools cache is saved on %q, not ubuntu-latest", j.RunsOn)
	}
	if !slices.ContainsFunc(j.Steps, func(s Step) bool {
		return strings.Contains(s.Run, "GOCACHE=") && strings.Contains(s.Run, "go build ./tools/...")
	}) {
		fs.add(p.File, j.ID, "no step builds ./tools/... into a clean GOCACHE")
	}
	if !slices.ContainsFunc(j.Steps, func(s Step) bool {
		return strings.HasPrefix(s.Uses, "actions/cache/save@") && s.With["key"] == ToolCacheKey && strings.Contains(s.With["path"], "steps.build.outputs.build")
	}) {
		fs.add(p.File, j.ID, "the tools cache is not saved from the directory step build wrote")
	}
}

// packs holds a job that packs the cache entries it used: aged straight
// after the module downloads, each file stamped with its content's time
// before the first test, every package tested, packed under its kind as
// the last step. A test step may narrow its packages only when the pack
// runs in mode all alone, where the test selection lists every package: a cache
// packed from some packages would replace main's, which holds them all.
func packs(fs *findings, file string, j *Job, kind string, pack int) {
	steps := j.Steps
	download := slices.IndexFunc(steps, func(s Step) bool { return s.Uses == "./.github/actions/go-mod-download" })
	age := slices.IndexFunc(steps, func(s Step) bool { return s.Uses == "./.github/actions/go-cache-age" })
	if download < 0 || age != download+1 {
		fs.add(file, j.ID, "main's cache entries are not aged straight after the module downloads")
	}
	if pack != len(steps)-1 || cmp.Or(steps[pack].With["kind"], "go") != kind || steps[pack].With["name"] == "" {
		fs.add(file, j.ID, "the job does not pack its %s cache entries, named, as its last step", kind)
	}
	checkout := slices.IndexFunc(steps, func(s Step) bool { return strings.HasPrefix(s.Uses, "actions/checkout@") })
	stamp := slices.IndexFunc(steps, func(s Step) bool { return labMtimes.MatchString(s.Run) })
	tests := slices.IndexFunc(steps, func(s Step) bool { return s.ID == "suite" || testCommand.MatchString(s.Run) })
	if checkout < 0 || stamp < checkout || tests < stamp {
		fs.add(file, j.ID, "the tests run before each file is stamped with its content's time: checkout %d, mtimes %d, tests %d", checkout, stamp, tests)
	}
	for _, s := range steps {
		narrows := strings.Contains(s.Run, "--test-selection") || s.Env["PACKAGES"] != "" && steps[pack].If != modeAll
		if testCommand.MatchString(s.Run) && narrows {
			fs.add(file, j.ID, "step %q narrows the packages it tests on the cache it packs", s.Name)
		}
	}
}

// jobTimingsOnly reports a job that checks out sparsely for
// tools/jobtimings, which builds from the standard library alone.
func jobTimingsOnly(j *Job) bool {
	return slices.ContainsFunc(j.Steps, func(s Step) bool {
		return strings.HasPrefix(s.Uses, "actions/checkout@") && strings.Contains(s.With["sparse-checkout"], "tools/jobtimings")
	})
}

const jobTimingsAction = "./.github/actions/job-timings"

// timings holds the gate and the scheduled local workflow, and any other
// that reports timings, to a timings job after every other job.
func timings(w *Workflows, cfg *config) []Finding {
	var fs findings
	g, _ := gate(w, &fs)
	var required []string
	if g != nil {
		required = append(required, g.File)
	}
	required = append(required, cfg.timingsWorkflows...)
	for _, wf := range w.Files {
		uses := slices.ContainsFunc(wf.Jobs, func(j Job) bool {
			return slices.ContainsFunc(j.Steps, func(s Step) bool { return s.Uses == jobTimingsAction })
		})
		if !uses && !slices.Contains(required, wf.File) {
			continue
		}
		t := wf.Job("timings")
		want := "${{ !cancelled() }}"
		if wf == g {
			want = gateTimings
		}
		if t == nil || !slices.ContainsFunc(t.Steps, func(s Step) bool { return s.Uses == jobTimingsAction }) || t.If != want {
			fs.add(wf.File, "timings", "no timings job writes the jobs' queue and run times whatever their result, under %q", want)
			continue
		}
		others := slices.DeleteFunc(wf.IDs(), func(id string) bool { return id == "timings" })
		if got := slices.Sorted(slices.Values(t.Needs)); !slices.Equal(got, slices.Sorted(slices.Values(others))) {
			fs.add(wf.File, "timings", "timings needs %v, not every other job %v", got, others)
		}
	}
	for _, file := range cfg.timingsWorkflows {
		if w.File(file) == nil {
			fs.add(file, "", "%s does not exist", file)
		}
	}
	return fs
}

// fipsFailClosed holds the FIPS jobs to the test selection's verdict and fips-only to
// failing unless every selected FIPS job passed with its receipt.
func fipsFailClosed(w *Workflows, cfg *config) []Finding {
	var fs findings
	g, _ := gate(w, &fs)
	if g == nil {
		return fs
	}
	shards := slices.IndexFunc(g.Jobs, func(j Job) bool { return j.MatrixExpression() == fromSelection(testselection.OutputFIPSPartitions) })
	unit := slices.IndexFunc(g.Jobs, func(j Job) bool { return j.If == selectionVerdict(testselection.OutputFIPS) })
	only := g.Job("fips-only")
	if shards < 0 || unit < 0 || only == nil {
		fs.add(g.File, "", "the gate workflow lacks the FIPS shards' matrix job, the FIPS unit job under the test selection's fips verdict or fips-only")
		return fs
	}
	s, u := &g.Jobs[shards], &g.Jobs[unit]
	if s.FailFast != "false" || !slices.Equal(s.Needs, []string{"test-selection"}) || s.If != selectionVerdict(testselection.OutputFIPSPartitionsAny) {
		fs.add(g.File, s.ID, "the FIPS shards run under %q after %v with fail-fast %q: not every selected shard runs", s.If, s.Needs, s.FailFast)
	}
	if !slices.Equal(u.Needs, []string{"test-selection"}) || !u.Runs(regexp.MustCompile(`\bmake test FIPS=1\n`)) {
		fs.add(g.File, u.ID, "the FIPS unit job does not run make test FIPS=1 after the test selection alone")
	}
	var profiles []string
	for _, sh := range testselection.ParallelJobPartitionMatrix(cfg.catalog.Placement(), true, nil)["include"] {
		if !slices.Contains(profiles, sh.CapabilityProfile) {
			profiles = append(profiles, sh.CapabilityProfile)
		}
	}
	if !slices.ContainsFunc(s.Steps, func(st Step) bool {
		named := !slices.ContainsFunc(profiles, func(p string) bool { return !runsProfile(st, p) })
		return st.ID == "suite" && named && st.Env["SHARD"] == matrixShard && fromMatrix(st, partitionFlag, matrixParallelJobPartition) &&
			st.Env["INFRAWEAVE_ACCEPT_REQUIRE_DOCKER"] == "1" && st.Env["INFRAWEAVE_ACCEPT_PROGRESS"] == "1" && strings.Contains(st.Run, `infraweave-lab" progress `+cfg.exact.progressDirectory+` &`) &&
			strings.Contains(st.Run, "--fips") && !narrowsByFeature(st)
	}) {
		fs.add(g.File, s.ID, "no step suite runs each shard's capability profile %v, its whole parallel job partition, under --fips with Docker required and progress", profiles)
	}
	for _, j := range []*Job{u, s} {
		if !slices.ContainsFunc(j.Steps, func(st Step) bool { return st.ID == "suite" && st.If == "" && st.ContinueOnError == "" }) {
			fs.add(g.File, j.ID, "the job can skip or ignore its tests")
		}
		if !slices.ContainsFunc(j.Uploads(), func(st Step) bool {
			return st.If == "always()" && st.With["if-no-files-found"] == "error" &&
				strings.HasPrefix(st.With["name"], "fips-result-") && strings.Contains(st.With["name"], "github.run_attempt")
		}) {
			fs.add(g.File, j.ID, "the job can omit its execution receipt, unique to the attempt")
		}
	}
	fipsOnly(&fs, g.File, only, u, s)
	return fs
}

// fipsOnly holds fips-only to running, when the test selection selects FIPS, after
// any result of the FIPS jobs, and failing unless each selected one left
// its receipt.
func fipsOnly(fs *findings, file string, only, u, s *Job) {
	if want := afterAny(testselection.OutputFIPS); only.If != want {
		fs.add(file, only.ID, "fips-only runs under %q, not %q: after failures and skips when FIPS is selected", only.If, want)
	}
	if got, want := slices.Sorted(slices.Values(only.Needs)), slices.Sorted(slices.Values([]string{"test-selection", u.ID, s.ID})); !slices.Equal(got, want) {
		fs.add(file, only.ID, "fips-only needs %v, not %v", got, want)
	}
	if !slices.ContainsFunc(only.Steps, func(st Step) bool {
		return st.Shell == "bash" && strings.Contains(st.Run, `infraweave-lab" fips-gate check`) &&
			strings.Contains(st.Run, `--unit="$FIPS_UNIT" --everything="$EVERYTHING"`) && st.Env["FIPS_CHILDREN"] == "${{ toJSON(needs) }}" &&
			st.Env["FIPS_MATRIX"] == "${{ needs.test-selection.outputs."+testselection.OutputFIPSPartitions+" }}" &&
			st.Env["FIPS_UNIT"] == "${{ needs.test-selection.outputs."+testselection.OutputFIPS+" }}" && st.Env["EVERYTHING"] == "${{ needs.test-selection.outputs."+testselection.OutputEverything+" }}"
	}) {
		fs.add(file, only.ID, "fips-only does not check every selected FIPS job's receipt against the test selection's FIPS matrix")
	}
}

// recordPrefixes are the artifacts a job downloads to merge what other
// jobs recorded.
var recordPrefixes = []string{"cover-", "reads-", "fips-result-"}

// recordsCollected holds the coverage and maps jobs to every job that
// records coverage, and every job that merges records to every job that
// uploads one it downloads.
func recordsCollected(w *Workflows, cfg *config) []Finding {
	var fs findings
	g, _ := gate(w, &fs)
	if g == nil {
		return fs
	}
	if p := g.Job("parity"); p == nil || !slices.ContainsFunc(p.Downloads(), func(s Step) bool { return s.With["pattern"] == cfg.exact.parityPattern }) {
		fs.add(g.File, "parity", "no parity job downloads %s", cfg.exact.parityPattern)
	}
	var recorders []string
	for _, j := range g.Jobs {
		if j.UploadsPrefixed("cover-") {
			recorders = append(recorders, j.ID)
		}
	}
	slices.Sort(recorders)
	for _, id := range []string{"coverage", "maps"} {
		j := g.Job(id)
		if j == nil {
			fs.add(g.File, id, "the gate workflow has no %s job", id)
			continue
		}
		needs := slices.Sorted(slices.Values(slices.DeleteFunc(slices.Clone(j.Needs), func(n string) bool { return n == "test-selection" })))
		if !slices.Equal(needs, recorders) || !slices.Contains(j.Needs, "test-selection") {
			fs.add(g.File, id, "%s needs %v, not test selection and every job that records coverage %v", id, j.Needs, recorders)
		}
	}
	for _, wf := range w.Files {
		for _, j := range wf.Jobs {
			for _, d := range j.Downloads() {
				pattern := cmp.Or(d.With["pattern"], d.With["name"])
				if !slices.ContainsFunc(recordPrefixes, func(p string) bool { return strings.HasPrefix(pattern, p) }) {
					continue
				}
				for _, up := range wf.Jobs {
					if slices.ContainsFunc(up.Uploads(), func(u Step) bool { return matches(pattern, u.With["name"]) }) && !slices.Contains(j.Needs, up.ID) {
						fs.add(wf.File, j.ID, "%s downloads %s without waiting for %s, which uploads one", j.ID, pattern, up.ID)
					}
				}
			}
		}
	}
	if c := g.Job("coverage"); c != nil {
		for _, want := range []struct {
			what string
			ok   func(Step) bool
		}{
			{"checks out the whole history its baseline's entries are checked against", func(s Step) bool {
				return strings.HasPrefix(s.Uses, "actions/checkout@") && s.With["fetch-depth"] == "0"
			}},
			{"merges the run's coverage with the baseline main published beside the test selection's maps", func(s Step) bool {
				return strings.Contains(s.Run, " baseline fetch ") && strings.Contains(s.Run, " baseline merge ") &&
					strings.Contains(s.Run, `--commit "$GITHUB_SHA"`) && strings.Contains(s.Run, "--cover ")
			}},
			{"enforces the gate over the merged coverage", func(s Step) bool { return s.Run == "make cover" }},
		} {
			if !slices.ContainsFunc(c.Steps, want.ok) {
				fs.add(g.File, c.ID, "the coverage job no longer %s", want.what)
			}
		}
	}
	return fs
}

// readsCollected holds every job the maps job waits for that uploads a
// cover-<name> artifact to uploading reads-<name> too: the maps job takes
// each reads- artifact's name for the recording job whose reads it keeps,
// and a job that covers code without recording its reads would leave the
// files its tests open out of the read map, so a change to one of them
// would select nothing. The maps job downloads each artifact by name into a
// directory of its own: download-artifact with a pattern merges them when
// asked to, and extracts a lone match with no directory at all, so either
// loses the recording job.
func readsCollected(w *Workflows, _ *config) []Finding {
	var fs findings
	g, _ := gate(w, &fs)
	if g == nil {
		return fs
	}
	m := g.Job("maps")
	if m == nil {
		fs.add(g.File, "maps", "the gate workflow has no maps job")
		return fs
	}
	for _, id := range m.Needs {
		j := g.Job(id)
		if j == nil {
			continue
		}
		for _, u := range j.Uploads() {
			name, ok := strings.CutPrefix(u.With["name"], "cover-")
			if ok && !slices.ContainsFunc(j.Uploads(), func(s Step) bool { return s.With["name"] == readmap.ArtifactPrefix+name }) {
				fs.add(g.File, id, "%s uploads cover-%s and no %s%s, so the read map lacks what its tests read", id, name, readmap.ArtifactPrefix, name)
			}
		}
	}
	for _, d := range m.Downloads() {
		if strings.HasPrefix(d.With["pattern"], readmap.ArtifactPrefix) {
			fs.add(g.File, m.ID,
				"maps downloads the %s artifacts by pattern, which merges them or extracts a lone one without its directory, so their recording jobs cannot be told apart",
				d.With["pattern"])
		}
	}
	return fs
}

// coverNames holds each cover- artifact to the name the baseline resolves
// against the capability profiles' IDs, cover-<hosting-environment>-<name>
// and any dimension, or cover-unit- for the Go unit tests, uploaded only
// after the run it covers passed.
func coverNames(w *Workflows, cfg *config) []Finding {
	var fs findings
	if g, _ := gate(w, &fs); g != nil {
		for id, path := range cfg.exact.coverPaths {
			if j := g.Job(id); j == nil || !slices.ContainsFunc(j.Uploads(), func(s Step) bool { return strings.HasPrefix(s.With["name"], "cover-") && s.With["path"] == path }) {
				fs.add(g.File, id, "%s uploads no cover- artifact from %s", id, path)
			}
		}
	}
	for _, wf := range w.Files {
		for _, j := range wf.Jobs {
			for _, u := range j.Uploads() {
				name, ok := strings.CutPrefix(u.With["name"], "cover-")
				if !ok || strings.HasPrefix(name, "unit-") {
					continue
				}
				if !cfg.namesProfile(&j, name) {
					fs.add(wf.File, j.ID, "cover-%s names no capability profile, cover-<hosting-environment>-<capability-profile>", name)
				}
				for _, s := range j.Steps {
					if s.ID != "" && (labRun.MatchString(s.Run) || makeAccept.MatchString(s.Run)) &&
						u.If != "" && u.If != "success()" && u.If != "steps."+s.ID+".outcome == 'success'" {
						fs.add(wf.File, j.ID, "cover-%s uploads under %q, after a run of %s that may have failed", name, u.If, s.ID)
					}
				}
			}
		}
	}
	return fs
}

// namesProfile reports whether name, a cover- artifact's name without the
// prefix, starts with a capability profile's hosting environment and
// name, either literal or the capability-profiles matrix's. One named
// for the hosting environment matrix, ${{ matrix.hosting-environment }}-<name>,
// names a capability profile when <name> is one of every hosting
// environment the job's matrix may hold: its literal values, or every
// cloud hosting environment for a matrix an expression decides.
func (cfg *config) namesProfile(j *Job, name string) bool {
	for _, d := range cfg.catalog.Definitions() {
		id := d.HostingEnvironment + "-" + d.Name
		if name == id || strings.HasPrefix(name, id+"-") {
			return true
		}
	}
	if rest, ok := strings.CutPrefix(name, matrixHostingEnvironment+"-"); ok {
		hosting := matrixValues(&j.Matrix, "hosting-environment")
		if len(hosting) == 1 && strings.HasPrefix(hosting[0], "${{") {
			hosting = cfg.cloudHostingEnvironments()
		}
		return len(hosting) > 0 && !slices.ContainsFunc(hosting, func(he string) bool { return !cfg.namesProfile(&Job{}, he+"-"+rest) })
	}
	if j.MatrixExpression() != fromSelection(testselection.OutputCapabilityProfiles) {
		return false
	}
	gm := cfg.gateMatrix()
	for _, d := range gm {
		if name != d.HostingEnvironment+"-"+matrixCapabilityProfile {
			return false
		}
	}
	return len(gm) > 0
}

// evidence holds every job that records coverage or a FIPS receipt to
// recording the revision it tested, and every such record to
// infraweave-lab revision record or fips-gate record, which write the
// tested checkout's head, base, commit and tree.
func evidence(w *Workflows, _ *config) []Finding {
	var fs findings
	for _, wf := range w.Files {
		for _, j := range wf.Jobs {
			validation := j.UploadsPrefixed("validation-")
			if (j.UploadsPrefixed("cover-") || j.UploadsPrefixed("fips-result-")) && !slices.ContainsFunc(j.Uploads(), func(s Step) bool {
				return strings.HasPrefix(s.With["name"], "validation-") && strings.HasSuffix(s.With["path"], "/validation/revision.json")
			}) {
				fs.add(wf.File, j.ID, "%s records results but uploads no validation- artifact of the revision it tested", j.ID)
			}
			if validation && !slices.ContainsFunc(j.Steps, func(s Step) bool {
				return s.Shell == "bash" && s.Env["PR_HEAD"] != "" && s.Env["PR_BASE"] != "" && revisionRecord.MatchString(s.Run)
			}) {
				fs.add(wf.File, j.ID, "%s's validation- artifact is not recorded by infraweave-lab revision record or fips-gate record, in Bash with the head and the base", j.ID)
			}
		}
	}
	return fs
}

// provisionedCleanup holds every job that runs a capability profile on
// provisioned infrastructure to removing, whatever happened, what a
// cancelled run left.
func provisionedCleanup(w *Workflows, cfg *config) []Finding {
	var fs findings
	for _, wf := range w.Files {
		for _, j := range wf.Jobs {
			provisioned := slices.ContainsFunc(cfg.profilesRun(&j), func(d capabilityprofile.Definition) bool {
				return d.ProvisionedTestInfrastructure != capabilityprofile.InfrastructureLocalTestcontainers
			})
			if !provisioned {
				continue
			}
			dirs := map[string]bool{}
			for _, s := range j.Steps {
				if labRun.MatchString(s.Run) || makeAccept.MatchString(s.Run) {
					for _, m := range directoryFlag.FindAllStringSubmatch(s.Run, -1) {
						dirs[m[1]] = true
					}
				}
			}
			if !slices.ContainsFunc(j.Steps, func(s Step) bool {
				if !strings.Contains(s.If, "always()") || !labDown.MatchString(s.Run) {
					return false
				}
				for dir := range dirs {
					if !strings.Contains(s.Run, dir) {
						return false
					}
				}
				return true
			}) {
				fs.add(wf.File, j.ID, "%s provisions infrastructure and does not run infraweave-lab down on each run's --directory under always()", j.ID)
			}
		}
	}
	return fs
}

// missReport holds the miss report to rerunning, after any failure of a
// gherkin feature scenario job, what failed on the base, without deciding
// the run or reading the maps.
func missReport(w *Workflows, _ *config) []Finding {
	var fs findings
	g, _ := gate(w, &fs)
	if g == nil {
		return fs
	}
	m := g.Job("misses")
	if m == nil {
		fs.add(g.File, "misses", "the gate workflow has no miss report")
		return fs
	}
	if m.ContinueOnError != "true" || m.If != missesCondition {
		fs.add(g.File, m.ID, "the miss report runs under %q with continue-on-error %q: it must run after a failure and never fail the run", m.If, m.ContinueOnError)
	}
	for _, j := range g.Jobs {
		if j.ID != "timings" && slices.Contains(j.Needs, m.ID) {
			fs.add(g.File, j.ID, "%s waits for the miss report, which reports and never decides", j.ID)
		}
	}
	// The test selection names the merge base the report's Go cache restore keys on.
	want := gherkinJobs(g)
	if got, need := slices.Sorted(slices.Values(m.Needs)), slices.Sorted(slices.Values(append(slices.Clone(want), "test-selection"))); !slices.Equal(got, need) {
		fs.add(g.File, m.ID, "the miss report needs %v, not the test selection and every gherkin feature scenario job %v", got, want)
	}
	for _, id := range want {
		j := g.Job(id)
		if !slices.ContainsFunc(j.Uploads(), func(s Step) bool {
			return (s.If == "always()" || s.If == "${{ !cancelled() }}") && strings.Contains(s.With["path"], "result.json")
		}) {
			fs.add(g.File, id, "%s keeps no result.json after a failure for the miss report", id)
		}
	}
	if _, ok := m.Permissions["actions"]; ok {
		fs.add(g.File, m.ID, "the miss report asks for actions permission, which only a maps fetch needs")
	}
	for _, s := range m.Steps {
		if strings.HasPrefix(s.With["name"], "selector-misses-") || strings.Contains(s.Run, "maps fetch") || strings.Contains(s.Run, "--maps") ||
			strings.Contains(s.Run, "since") || strings.Contains(s.Run, ".paths") {
			fs.add(g.File, m.ID, "step %q uploads the misses, reads main's maps or names paths", s.Name)
		}
	}
	// The report's own text, which its issue and its reruns depend on, is
	// held literally: no structure of the workflow says what it reruns.
	for _, want := range []string{
		`gh api "repos/$GH_REPO/pulls/$NUMBER" --jq .head.sha`, "misses rerun --results", `git worktree add --detach "$base" "$BASE"`,
		`profile=$(jq -r '.capabilityProfile // empty' <<<"$rerun")`, `partition=$(jq -r '.parallelJobPartition // empty' <<<"$rerun")`,
		"The rerun names no capability profile; no rerun.", `args+=(--parallel-job-partition "$partition")`,
		`args=(run --hosting-environment "$hosting_environment" --capability-profile "$capability_profile"`,
		"misses --results", "--base-results", "--label selector-miss --label area:testing --label bug",
		"main is red, and no test selection selected the feature for the change that broke it: fix the selector so that change selects it.",
	} {
		if !m.Runs(regexp.MustCompile(regexp.QuoteMeta(want))) {
			fs.add(g.File, m.ID, "the miss report lacks %s", want)
		}
	}
	return fs
}

// scheduledGated holds a scheduled run to running only what changed since
// its last pass: no workflow runs on a schedule and on pull requests, and
// each scheduled test job waits for a changed job's verdict.
func scheduledGated(w *Workflows, cfg *config) []Finding {
	var fs findings
	for _, file := range cfg.scheduleExempt {
		if w.File(file) == nil {
			fs.add(file, "", "scheduleExempt names %s, which does not exist", file)
		}
	}
	runsTestsOnSchedule := func(j *Job) bool { return j.Runs(labRun) || j.Runs(anyGoTest) || j.Runs(makeAccept) }
	for _, wf := range w.Files {
		if wf.Triggers["schedule"] && wf.Triggers["pull_request"] {
			fs.add(wf.File, "", "%s runs on pull requests and on a schedule", wf.File)
		}
		if !wf.Triggers["schedule"] || slices.Contains(cfg.scheduleExempt, wf.File) {
			continue
		}
		for _, j := range wf.Jobs {
			if !runsTestsOnSchedule(&j) {
				continue
			}
			if !slices.ContainsFunc(j.Needs, func(n string) bool {
				c := wf.Job(n)
				return c != nil && c.Runs(labChanged) && strings.Contains(j.If, "needs."+n+".outputs.")
			}) {
				fs.add(wf.File, j.ID, "%s runs tests on a schedule without a changed job's verdict in its if", j.ID)
			}
		}
	}
	return fs
}

// taxonomyJobName is a test job's display name: its platform hosting
// environment, its platform capability profile, then each dimension it
// varies as name=value, separated by " · " (U+00B7). A matrix value is an
// expression, and a dimension only some legs have is a trailing format
// expression that prints nothing for the others.
var taxonomyJobName = func() *regexp.Regexp {
	expression := `\$\{\{ matrix\.\w+ \}\}`
	hosting := `(?:local-machine|aws|azure|gcp|\$\{\{ matrix\.hosting-environment \}\})`
	profile := `(?:[a-z][a-z-]*|` + expression + `)`
	dimension := ` · [a-z][a-z-]*=(?:[a-z0-9][a-z0-9-]*|` + expression + `)`
	optional := `\$\{\{ matrix\.\w+ && format\(' · [a-z][a-z-]*=\{0\}', matrix\.\w+\) \|\| '' \}\}`
	return regexp.MustCompile(`^` + hosting + ` · ` + profile + `(?:` + dimension + `)*(?:` + optional + `)?$`)
}()

// jobNames holds every job of a settled workflow that runs acceptance or
// live-service tests to the test taxonomy's grammar for its name, and the
// gate workflow to its job named Quality gate.
func jobNames(w *Workflows, cfg *config) []Finding {
	var fs findings
	g, _ := gate(w, &fs)
	tested := map[string]int{}
	for _, wf := range w.Files {
		for _, j := range wf.Jobs {
			if cfg.isUnsettled(wf.File, j.ID) {
				continue
			}
			if !j.Runs(labRun) && !j.Runs(makeAccept) && !j.Runs(liveGoTest) {
				continue
			}
			tested[wf.File]++
			if !taxonomyJobName.MatchString(j.Name) {
				fs.add(wf.File, j.ID, "%s is named %q, not <hosting environment> · <capability profile>[ · <dimension>=<value>]", j.ID, j.Name)
			}
		}
	}
	if g != nil && tested[g.File] == 0 {
		fs.add(g.File, "", "the gate workflow has no job that runs tests")
	}
	for _, file := range cfg.testedWorkflows {
		if tested[file] == 0 {
			fs.add(file, "", "%s has no job that runs tests", file)
		}
	}
	for _, u := range cfg.unsettled {
		if w.File(u.file) == nil {
			fs.add(u.file, "", "unsettledWorkflows names %s, which does not exist", u.file)
		} else if u.job != "" && w.File(u.file).Job(u.job) == nil {
			fs.add(u.file, "", "unsettledWorkflows names job %s of %s, which does not exist", u.job, u.file)
		}
	}
	return fs
}

// SavedCaches are the caches the publish workflow saves for main, by key,
// with the path each is saved from; .github/actions/go-cache restores them
// by the key's prefix up to the commit.
var SavedCaches = map[string]string{
	"go-cache-v1-${{ matrix.kind }}-${{ runner.os }}-${{ runner.arch }}-${{ github.sha }}": "${{ steps.unpack.outputs.build }}",
	"go-modules-v1-${{ runner.os }}-${{ hashFiles('go.sum') }}":                            "${{ steps.unpack.outputs.downloads }}",
}

var (
	handListedFlag   = regexp.MustCompile(`--(packages|paths|parallel-job-partitions)\b`)
	anyProfileFlag   = regexp.MustCompile(`--capability-profile\b`)
	anyHostingFlag   = regexp.MustCompile(`--hosting-environment\b`)
	variableSelector = regexp.MustCompile(`--(hosting-environment|capability-profile) "?\$`)
)

// scheduledDerived holds a scheduled run's changed step to deriving its
// inputs from the catalogue: a step that names a capability profile names
// its hosting environment too, a pair the catalogue holds when both are
// literal, and lists no input by hand. A changed step without the pair is
// allowed only in a workflow of handListed, each of which must exist and
// hold one.
func scheduledDerived(w *Workflows, cfg *config) []Finding {
	var fs findings
	handSteps := map[string]bool{}
	for _, wf := range w.Files {
		if !wf.Triggers["schedule"] {
			continue
		}
		for _, j := range wf.Jobs {
			for _, s := range j.Steps {
				if !labChanged.MatchString(s.Run) {
					continue
				}
				if !anyProfileFlag.MatchString(s.Run) && !anyHostingFlag.MatchString(s.Run) {
					handSteps[wf.File] = true
					if !slices.Contains(cfg.handListed, wf.File) {
						fs.add(wf.File, j.ID, "a changed step lists its inputs by hand, not by --hosting-environment and --capability-profile")
					}
					continue
				}
				derivedStep(&fs, cfg, wf.File, j.ID, s.Run)
			}
		}
	}
	for _, file := range cfg.handListed {
		switch {
		case w.File(file) == nil:
			fs.add(file, "", "handListed names %s, which does not exist", file)
		case !handSteps[file]:
			fs.add(file, "", "handListed names %s, which holds no scheduled changed step that lists its inputs by hand", file)
		}
	}
	return fs
}

// derivedStep holds one changed step that names a capability profile.
func derivedStep(fs *findings, cfg *config, file, job, run string) {
	if !anyProfileFlag.MatchString(run) || !anyHostingFlag.MatchString(run) {
		fs.add(file, job, "a changed step names --hosting-environment and --capability-profile together")
		return
	}
	if m := handListedFlag.FindStringSubmatch(run); m != nil {
		fs.add(file, job, "a changed step that derives its inputs also lists --%s by hand", m[1])
	}
	if variableSelector.MatchString(run) {
		return
	}
	hosting, profile := literalHosting.FindStringSubmatch(run), literalProfile.FindStringSubmatch(run)
	if hosting == nil || profile == nil {
		fs.add(file, job, "a changed step names a capability profile that is neither literal nor a variable")
		return
	}
	if _, err := cfg.catalog.Definition(hosting[1], profile[1]); err != nil {
		fs.add(file, job, "a changed step names %s/%s, which the catalogue does not hold", hosting[1], profile[1])
	}
}

var makeDocsCheck = regexp.MustCompile(`\bmake docs-check\b`)

// docsAlways holds the gate workflow to the docs check on every pull
// request: a job that runs make docs-check on ubuntu-latest from the run's
// start, with no needs and no condition, in a step that always runs, and
// that the gate needs as a job the test selection never skips. It is the floor of a
// documentation change's run.
func docsAlways(w *Workflows, cfg *config) []Finding {
	var fs findings
	g, gj := gate(w, &fs)
	if g == nil {
		return fs
	}
	i := slices.IndexFunc(g.Jobs, func(j Job) bool { return j.Runs(makeDocsCheck) })
	if i < 0 {
		fs.add(g.File, "", "no job of the gate workflow runs make docs-check")
		return fs
	}
	j := &g.Jobs[i]
	if len(j.Needs) != 0 || j.If != "" || j.RunsOn != "ubuntu-latest" {
		fs.add(g.File, j.ID, "%s runs on %q after %v under %q, not on ubuntu-latest from the run's start on every pull request", j.ID, j.RunsOn, j.Needs, j.If)
	}
	if slices.ContainsFunc(j.Steps, func(s Step) bool { return makeDocsCheck.MatchString(s.Run) && s.If != "" }) {
		fs.add(g.File, j.ID, "%s runs make docs-check under a condition", j.ID)
	}
	k := slices.IndexFunc(cfg.gateJobs, func(gjob testselection.GateJob) bool { return gjob.Job == j.ID })
	if k < 0 || cfg.gateJobs[k].Output != "" || !slices.Contains(gj.Needs, j.ID) {
		fs.add(g.File, j.ID, "the gate does not need %s as a job the test selection never skips", j.ID)
	}
	return fs
}

// cloudHostingEnvironments are the hosting environments with a managed
// cloud platform: every value a hosting environment matrix that a job
// output decides may hold.
func (cfg *config) cloudHostingEnvironments() []string {
	var out []string
	for _, he := range capabilityprofile.HostingEnvironments {
		if env, err := cfg.catalog.Environment(he); err == nil && env.ManagedCloudPlatform != nil {
			out = append(out, he)
		}
	}
	return out
}
