package ci

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

const cloudWorkflow = "cloud-hosting-environments.yml"

// cloudHostingEnvironments are the hosting environments the workflow runs
// on, the taxonomy's fixed cloud values.
var cloudHostingEnvironments = []string{"aws", "azure", "gcp"}

// bootstrappedProfiles are the capability profiles that each run in a job
// of their own name, on the bootstrapped cloud resources.
var bootstrappedProfiles = []string{"object-storage-drivers", "key-encryption-keys"}

// mainOnly is the condition of everything a cloud-run/* branch run never
// writes.
const mainOnly = "github.ref == 'refs/heads/main'"

// appVariables are the four variables the lab tool reads a hosting
// environment's test GitHub App from.
var appVariables = []string{"LAB_GITHUB_APP_ID", "LAB_GITHUB_APP_PRIVATE_KEY", "LAB_GITHUB_HOOK_READY", "LAB_GITHUB_HOOK_PARKED_URL"}

var (
	labStatus    = regexp.MustCompile(`infraweave-lab"? status `)
	labBaseline  = regexp.MustCompile(`infraweave-lab"? baseline `)
	labIssue     = regexp.MustCompile(`infraweave-lab"? issue `)
	labRunOrDown = regexp.MustCompile(`infraweave-lab"? (run|down) |args=\(run `)
)

func cloudWorkflowOf(t *testing.T) *Workflow {
	t.Helper()
	wf := repositoryWorkflows(t).File(cloudWorkflow)
	if wf == nil {
		t.Fatalf("%s does not exist", cloudWorkflow)
	}
	return wf
}

func cloudCatalog(t *testing.T) *capabilityprofile.Catalog {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// platformProfiles are the names of the capability profiles each cloud
// hosting environment's managed cloud platform runs, by hosting
// environment.
func platformProfiles(t *testing.T) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, he := range cloudHostingEnvironments {
		for _, d := range cloudCatalog(t).InHostingEnvironment(he) {
			if d.ProvisionedTestInfrastructure == capabilityprofile.InfrastructureManagedCloudPlatform {
				out[he] = append(out[he], d.Name)
			}
		}
	}
	return out
}

// reviewed are the jobs that wait on a GitHub environment, by ID.
func reviewed(wf *Workflow) map[string]*Job {
	out := map[string]*Job{}
	for i := range wf.Jobs {
		if wf.Jobs[i].Environment.Value != "" {
			out[wf.Jobs[i].ID] = &wf.Jobs[i]
		}
	}
	return out
}

// upstream are every job j waits on, directly or through another.
func upstream(wf *Workflow, j *Job) []string {
	var out []string
	queue := slices.Clone(j.Needs)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if slices.Contains(out, id) {
			continue
		}
		out = append(out, id)
		if n := wf.Job(id); n != nil {
			queue = append(queue, n.Needs...)
		}
	}
	return out
}

// Each Monday's run decides each cloud hosting environment's capability
// profiles apart: one changed step per hosting environment reads the
// names from infraweave-lab matrix and decides each from its commit
// status, so this file lists no capability profile of the managed cloud
// platform. A dispatch's inputs are strings the lab validates, with no
// list that drifts from the files. The managed cloud platform signs in to
// Google Cloud through one action and to AWS and Azure through none.
func TestUnitCloudProfilesRunWeeklyOnlyWhenChanged(t *testing.T) {
	wf := cloudWorkflowOf(t)
	if !wf.Triggers["schedule"] || !wf.Triggers["workflow_dispatch"] || !strings.Contains(wf.Raw, "- cron: '17 4 * * 1'") {
		t.Errorf("the workflow runs on %v, not each Monday and on dispatch", wf.Triggers)
	}
	var doc struct {
		On struct {
			Dispatch struct {
				Inputs map[string]struct {
					Type    string   `yaml:"type"`
					Default string   `yaml:"default"`
					Options []string `yaml:"options"`
				} `yaml:"inputs"`
			} `yaml:"workflow_dispatch"` //nolint:tagliatelle // GitHub Actions field
		} `yaml:"on"`
	}
	if err := yaml.Unmarshal([]byte(wf.Raw), &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{
		"hosting-environment": {"string", "all"}, "capability-profile": {"string", "all"},
		"worker-pool-cloud": {"string", ""}, "version-control-provider": {"string", ""},
		"credential-issuing-path": {"string", ""}, "run-deploys-into-cloud": {"string", ""},
		"cadence": {"string", "manual-dispatch"}, "fips": {"boolean", "true"}, "coverage": {"boolean", "false"},
	}
	inputs := doc.On.Dispatch.Inputs
	if !slices.Equal(slices.Sorted(maps.Keys(inputs)), slices.Sorted(maps.Keys(want))) {
		t.Errorf("the dispatch's inputs are %v, want %v", slices.Sorted(maps.Keys(inputs)), slices.Sorted(maps.Keys(want)))
	}
	for name, w := range want {
		if in := inputs[name]; in.Type != w[0] || in.Default != w[1] || in.Options != nil {
			t.Errorf("the input %s is %+v, want a %s defaulting to %q with no options", name, in, w[0], w[1])
		}
	}

	changed := wf.Job("changed")
	if changed == nil {
		t.Fatal("no changed job")
	}
	steps := map[string]Step{}
	for _, s := range changed.Steps {
		steps[s.ID] = s
	}
	for _, he := range cloudHostingEnvironments {
		s := steps[he]
		for _, part := range []string{
			`matrix capability-profiles --cadence weekly-if-changed --hosting-environment "$HOSTING_ENVIRONMENT"`,
			`changed --hosting-environment "$HOSTING_ENVIRONMENT" --capability-profile "$name"`,
			`--status-context "cloud/$HOSTING_ENVIRONMENT/$name"`,
		} {
			if !strings.Contains(s.Run, part) {
				t.Errorf("the changed job's step %s does not run %s", he, part)
			}
		}
		if s.Env["HOSTING_ENVIRONMENT"] != he || s.Env["GH_TOKEN"] != "${{ github.token }}" ||
			strings.Contains(s.Run, "--workflow") || strings.Contains(s.Run, "--job ") {
			t.Errorf("the changed job's step %s is %+v", he, s)
		}
		for _, out := range []string{"platform", "profiles"} {
			if got, w := changed.Outputs[out+"-"+he], fmt.Sprintf("${{ steps.%s.outputs.%s }}", he, out); got != w {
				t.Errorf("the changed job's output %s-%s is %q, want %q", out, he, got, w)
			}
		}
		for _, profile := range bootstrappedProfiles {
			if got, w := changed.Outputs[he+"-"+profile], fmt.Sprintf("${{ steps.%s.outputs.%s }}", he, profile); got != w {
				t.Errorf("the changed job's output %s-%s is %q, want %q", he, profile, got, w)
			}
		}
		for _, name := range platformProfiles(t)[he] {
			if strings.Contains(s.Run, name) {
				t.Errorf("the changed job's step %s lists the capability profile %s by hand", he, name)
			}
		}
	}

	for _, profile := range bootstrappedProfiles {
		if changed.Outputs[profile] != fmt.Sprintf("${{ steps.%s.outputs.hosting-environments }}", profile) {
			t.Errorf("the changed job's output %s is %q", profile, changed.Outputs[profile])
		}
		job := wf.Job(profile)
		if job == nil || !slices.Equal(job.Needs, []string{"changed"}) || job.If != fmt.Sprintf("needs.changed.outputs.%s != '[]'", profile) ||
			!strings.Contains(wf.Raw, fmt.Sprintf("hosting-environment: ${{ fromJSON(needs.changed.outputs.%s) }}", profile)) {
			t.Fatalf("the %s job is %+v", profile, job)
		}
		if job.Environment.Value != profile {
			t.Errorf("the %s job waits on the environment %q", profile, job.Environment.Value)
		}
		for perm, want := range map[string]string{"contents": "read", "id-token": "write", "issues": "write", "statuses": "write"} {
			if job.Permissions[perm] != want {
				t.Errorf("the %s job's permissions are %v", profile, job.Permissions)
			}
		}
		for _, s := range job.Steps {
			if strings.Contains(strings.ToLower(s.Name), "skip") || strings.Contains(s.Run, "exit 0") {
				t.Errorf("the %s job's step %q skips a hosting environment", profile, s.Name)
			}
		}
	}
	if changed.Outputs["platform"] != "${{ steps.platform.outputs.hosting-environments }}" {
		t.Errorf("the changed job's output platform is %q", changed.Outputs["platform"])
	}
	platform := wf.Job("platform")
	if platform == nil || !strings.Contains(wf.Raw, "hosting-environment: ${{ fromJSON(needs.changed.outputs.platform) }}") ||
		!strings.Contains(platform.If, "needs.changed.outputs.platform != '[]'") {
		t.Fatalf("the platform job is %+v", platform)
	}

	var google []Step
	for _, j := range wf.Jobs {
		for _, s := range j.Steps {
			for _, login := range []string{"aws-actions/configure-aws-credentials@", "azure/login@"} {
				if strings.HasPrefix(s.Uses, login) {
					t.Errorf("the %s job signs in through %s", j.ID, s.Uses)
				}
			}
			if strings.HasPrefix(s.Uses, "google-github-actions/auth@") {
				google = append(google, s)
			}
		}
	}
	if len(google) != 1 || google[0].With["create_credentials_file"] != "true" ||
		google[0].With["workload_identity_provider"] != "${{ secrets.WORKERS_GCP_WORKLOAD_IDENTITY_PROVIDER }}" ||
		google[0].With["service_account"] != "${{ secrets.WORKERS_GCP_SERVICE_ACCOUNT }}" {
		t.Errorf("the workflow signs in to Google Cloud through %+v, not one credentials file of the workers identity", google)
	}
	if !slices.ContainsFunc(platform.Steps, func(s Step) bool {
		return strings.HasPrefix(s.Uses, "actions/github-script@") &&
			strings.Contains(s.With["script"], "core.setSecret(process.env.ACTIONS_ID_TOKEN_REQUEST_TOKEN)") &&
			strings.Contains(s.With["script"], "core.exportVariable('ACTIONS_ID_TOKEN_REQUEST_URL', process.env.ACTIONS_ID_TOKEN_REQUEST_URL)") &&
			strings.Contains(s.With["script"], "core.exportVariable('ACTIONS_ID_TOKEN_REQUEST_TOKEN', process.env.ACTIONS_ID_TOKEN_REQUEST_TOKEN)")
	}) {
		t.Error("the platform job does not export GitHub's token endpoint to its later steps")
	}
}

// A run starts only from main or a cloud-run/* branch: the changed job's
// first step refuses any other ref, and every other job waits on it.
func TestUnitCloudRunsStartOnlyFromMainOrACloudRunBranch(t *testing.T) {
	wf := cloudWorkflowOf(t)
	changed := wf.Job("changed")
	if changed == nil || len(changed.Steps) == 0 {
		t.Fatal("no changed job")
	}
	first := changed.Steps[0]
	for _, part := range []string{
		`"$REF" != refs/heads/main`, `"$REF" != refs/heads/cloud-run/*`,
		"::error::cloud runs start only from main or a branch named cloud-run/*", "exit 1",
	} {
		if !strings.Contains(first.Run, part) {
			t.Errorf("the changed job's first step %q does not hold %s", first.Run, part)
		}
	}
	if first.Env["REF"] != "${{ github.ref }}" || first.If != "" {
		t.Errorf("the changed job's first step reads %v under %q", first.Env, first.If)
	}
	for i := range wf.Jobs {
		j := &wf.Jobs[i]
		if j.ID != "changed" && !slices.Contains(upstream(wf, j), "changed") {
			t.Errorf("%s does not wait on the changed job", j.ID)
		}
	}
}

// A cloud-run/* branch's run writes no baseline, no selection map and no
// commit status: every step that would, and the coverage job, run on main
// alone. The publication jobs run on a branch only to publish its commit,
// which TestUnitTheCloudWorkflowCallsThePublishingWorkflowsWithoutAVersion
// holds, and its run deploys no -cover image.
func TestUnitABranchRunWritesNoBaselineMapOrStatus(t *testing.T) {
	wf := cloudWorkflowOf(t)
	writers := 0
	for _, j := range wf.Jobs {
		for _, s := range j.Steps {
			writes := labStatus.MatchString(s.Run) || labBaseline.MatchString(s.Run) || strings.Contains(s.Run, "maps publish") ||
				strings.HasPrefix(s.Uses, "actions/upload-artifact@") && strings.HasPrefix(s.With["name"], "coverage-baseline-")
			if !writes {
				continue
			}
			writers++
			if !strings.Contains(s.If, mainOnly) && !strings.Contains(j.If, mainOnly) {
				t.Errorf("%s's step %q writes on any branch: step if %q, job if %q", j.ID, s.Name, s.If, j.If)
			}
		}
	}
	if writers == 0 {
		t.Error("no step writes a status or a baseline")
	}
	for _, id := range []string{"coverage"} {
		if j := wf.Job(id); j == nil || !strings.Contains(j.If, mainOnly) {
			t.Errorf("the %s job runs on any branch: %+v", id, j)
		}
	}
}

// The three hosting environments run at the same time: the file has no
// top-level concurrency group, no matrix caps its legs, and the platform
// job waits on no reviewed job.
func TestUnitTheCloudHostingEnvironmentsRunAtTheSameTime(t *testing.T) {
	wf := cloudWorkflowOf(t)
	if wf.Concurrency.Group != "" {
		t.Errorf("the workflow has the top-level concurrency group %q", wf.Concurrency.Group)
	}
	if strings.Contains(wf.Raw, "max-parallel") {
		t.Error("the workflow caps a matrix with max-parallel")
	}
	for _, j := range wf.Jobs {
		if j.MaxParallel != "" {
			t.Errorf("%s caps its matrix at %s legs", j.ID, j.MaxParallel)
		}
	}
	platform := wf.Job("platform")
	if platform == nil || platform.FailFast != "false" {
		t.Fatalf("the platform job is %+v", platform)
	}
	waiting := reviewed(wf)
	for _, n := range upstream(wf, platform) {
		if _, ok := waiting[n]; ok {
			t.Errorf("the platform job waits on the reviewed job %s", n)
		}
	}
}

// Each reviewed job's concurrency group is its own job's on its own
// hosting environment, so two runs of one hosting environment never
// overlap, the hosting environments never wait for each other, and no
// group is the hosted version control provider workflow's.
func TestUnitEachCloudJobHasAConcurrencyGroupOfItsHostingEnvironment(t *testing.T) {
	w := repositoryWorkflows(t)
	wf := w.File(cloudWorkflow)
	vcs := w.File("vcs-provider-integration.yml")
	if wf == nil || vcs == nil {
		t.Fatal("a workflow is missing")
	}
	others := make([]string, 0, 1+len(vcs.Jobs))
	others = append(others, vcs.Concurrency.Group)
	for _, j := range vcs.Jobs {
		others = append(others, j.Concurrency.Group)
	}
	seen := map[string]string{}
	waiting := reviewed(wf)
	if len(waiting) != 3 {
		t.Errorf("the reviewed jobs are %v, want platform and the two bootstrapped capability profiles'", slices.Sorted(maps.Keys(waiting)))
	}
	for id, j := range waiting {
		c := j.Concurrency
		if !strings.Contains(c.Group, "${{ matrix.hosting-environment }}") || !strings.Contains(c.Group, cmpName(id)) || c.CancelInProgress != "false" {
			t.Errorf("%s's concurrency is %+v", id, c)
		}
		if other, ok := seen[c.Group]; ok {
			t.Errorf("%s and %s share the concurrency group %s", id, other, c.Group)
		}
		seen[c.Group] = id
		if slices.Contains(others, c.Group) {
			t.Errorf("%s shares the concurrency group %s with vcs-provider-integration.yml", id, c.Group)
		}
	}
	if g := wf.Job("platform"); g == nil || g.Concurrency.Group != "cloud-${{ matrix.hosting-environment }}-managed-cloud-platform" {
		t.Errorf("the platform job's group is %+v", g)
	}
}

// cmpName is the part of a reviewed job's group that names the job: the
// platform job's is the provisioned test infrastructure it runs on.
func cmpName(id string) string {
	if id == "platform" {
		return string(capabilityprofile.InfrastructureManagedCloudPlatform)
	}
	return id
}

// Each platform job's process holds its own hosting environment's test
// GitHub App and no other: each of the four variables is one term per
// cloud, each comparing the matrix's hosting environment with the cloud
// whose secret it reads, on every step that runs or tears down the
// deployment, and no App secret is read anywhere else.
func TestUnitEachCloudJobReadsOnlyItsOwnGitHubApp(t *testing.T) {
	wf := cloudWorkflowOf(t)
	platform := wf.Job("platform")
	if platform == nil {
		t.Fatal("no platform job")
	}
	want := map[string]string{}
	for _, v := range appVariables {
		var b strings.Builder
		for _, he := range cloudHostingEnvironments {
			fmt.Fprintf(&b, "${{ matrix.hosting-environment == '%s' && secrets.%s_%s || '' }}", he, v, strings.ToUpper(he))
		}
		want[v] = b.String()
	}
	carriers := 0
	for _, s := range platform.Steps {
		if !labRunOrDown.MatchString(s.Run) {
			continue
		}
		carriers++
		for v, expr := range want {
			if s.Env[v] != expr {
				t.Errorf("the step %q sets %s to %q, want %q", s.Name, v, s.Env[v], expr)
			}
		}
	}
	if carriers < 2 {
		t.Errorf("%d steps run or tear down the deployment, want the run and its cleanup", carriers)
	}
	secret := regexp.MustCompile(`secrets\.LAB_GITHUB_(?:APP_ID|APP_PRIVATE_KEY|HOOK_READY|HOOK_PARKED_URL)_(?:AWS|AZURE|GCP)\b`)
	term := regexp.MustCompile(
		`matrix\.hosting-environment == '(aws|azure|gcp)' && secrets\.LAB_GITHUB_(?:APP_ID|APP_PRIVATE_KEY|HOOK_READY|HOOK_PARKED_URL)_(AWS|AZURE|GCP) \|\| ''`,
	)
	terms := 0
	for _, m := range term.FindAllStringSubmatch(wf.Raw, -1) {
		if strings.ToUpper(m[1]) != m[2] {
			t.Errorf("a term reads the %s App on %s: %s", m[2], m[1], m[0])
		}
		terms++
	}
	if n := len(secret.FindAllString(wf.Raw, -1)); n != terms || n != carriers*len(appVariables)*len(cloudHostingEnvironments) {
		t.Errorf("the file reads an App secret %d times, %d of them in a term of its own cloud, on %d steps", n, terms, carriers)
	}
	if strings.Contains(wf.Raw, "VCS_GITHUB_") {
		t.Error("the file names a VCS_GITHUB_ secret, the local-machine App's")
	}
}

// No reviewed job waits on another, so every one is waiting for its
// review at once and one dialog approves them together or each alone.
func TestUnitNoApprovedCloudJobWaitsOnAnother(t *testing.T) {
	wf := cloudWorkflowOf(t)
	waiting := reviewed(wf)
	if !slices.Equal(slices.Sorted(maps.Keys(waiting)), []string{"key-encryption-keys", "object-storage-drivers", "platform"}) {
		t.Errorf("the reviewed jobs are %v", slices.Sorted(maps.Keys(waiting)))
	}
	for id, j := range waiting {
		for _, n := range upstream(wf, j) {
			if _, ok := waiting[n]; ok {
				t.Errorf("the reviewed job %s waits on the reviewed job %s", id, n)
			}
		}
	}
}

// The platform job's timeout is each cloud hosting environment's TTL and
// its cleanup bound, so a run that expires still has its whole teardown,
// and stays within the 360 minutes a GitHub-hosted runner allows a job;
// the run is told the same timeout.
func TestUnitTheCloudJobTimeoutIsTheRunTTLPlusItsCleanupBound(t *testing.T) {
	wf := cloudWorkflowOf(t)
	platform := wf.Job("platform")
	if platform == nil {
		t.Fatal("no platform job")
	}
	timeout, err := strconv.Atoi(platform.TimeoutMinutes)
	if err != nil {
		t.Fatalf("the platform job's timeout-minutes %q: %v", platform.TimeoutMinutes, err)
	}
	if timeout > 360 {
		t.Errorf("the platform job's %d-minute timeout passes the 360 minutes a hosted runner allows", timeout)
	}
	for _, he := range cloudHostingEnvironments {
		env, err := cloudCatalog(t).Environment(he)
		if err != nil || env.ManagedCloudPlatform == nil {
			t.Fatalf("%s: %v", he, err)
		}
		b := env.ManagedCloudPlatform.Bounds
		if b.JobTimeoutMinutes() != timeout {
			t.Errorf("%s's TTL %d and cleanup bound make a %d-minute job, not the platform job's %d", he, b.TTLMinutes, b.JobTimeoutMinutes(), timeout)
		}
	}
	if !slices.ContainsFunc(platform.Steps, func(s Step) bool {
		return labRun.MatchString(s.Run) && strings.Contains(s.Run, "--job-timeout-minutes "+platform.TimeoutMinutes)
	}) {
		t.Errorf("the run is not told the job's %s-minute timeout", platform.TimeoutMinutes)
	}
}

// Every reviewed job reports its result as commit statuses after the
// run, whatever happened; the platform job tears the deployment down
// first, whatever happened, and files an issue only after that.
func TestUnitCloudCleanupRunsAlwaysAndBeforeStatuses(t *testing.T) {
	wf := cloudWorkflowOf(t)
	for id, j := range reviewed(wf) {
		run := slices.IndexFunc(j.Steps, func(s Step) bool { return labRun.MatchString(s.Run) })
		status := slices.IndexFunc(j.Steps, func(s Step) bool { return labStatus.MatchString(s.Run) })
		if run < 0 || status < run || j.Steps[status].If != "always() && "+mainOnly {
			t.Errorf("%s runs at step %d and posts its statuses at step %d", id, run, status)
		}
		if id != "platform" {
			profile := id
			if s := j.Steps[max(status, 0)]; !strings.Contains(s.Run, `--context "cloud/$HOSTING_ENVIRONMENT/`+profile+`"`) ||
				!strings.Contains(s.Run, `--result "$RUNNER_TEMP/run/profiles/`+profile+`/result.json"`) || !strings.Contains(s.Run, `--commit "$GITHUB_SHA"`) {
				t.Errorf("%s posts %q", id, s.Run)
			}
			continue
		}
		down := slices.IndexFunc(j.Steps, func(s Step) bool { return labDown.MatchString(s.Run) })
		if down < run || j.Steps[down].If != "always()" || !strings.Contains(j.Steps[down].Run, `down --directory "$RUNNER_TEMP/run"`) {
			t.Fatalf("the platform job tears down at step %d under %q", down, j.Steps[max(down, 0)].If)
		}
		for i, s := range j.Steps {
			if (labStatus.MatchString(s.Run) || labIssue.MatchString(s.Run)) && i < down {
				t.Errorf("the platform job's step %q runs before the teardown", s.Name)
			}
		}
		if s := j.Steps[status]; !strings.Contains(s.Run, `status --directory "$RUNNER_TEMP/run" --hosting-environment "$HOSTING_ENVIRONMENT" --commit "$GITHUB_SHA"`) {
			t.Errorf("the platform job posts %q", s.Run)
		}
		if !slices.ContainsFunc(j.Steps, func(s Step) bool {
			return s.If == "failure()" && strings.Contains(s.Run, `issue --directory "$RUNNER_TEMP/run" --title-prefix "$HOSTING_ENVIRONMENT · "`)
		}) {
			t.Error("the platform job files no issue per failed capability profile")
		}
	}
}

// publicationJobs are the publication jobs and the workflow each calls.
var publicationJobs = map[string]string{
	"publish-server-image":     "./.github/workflows/server-image.yml",
	"publish-worker-artifacts": "./.github/workflows/worker-artifacts.yml",
}

// bothPublished is the condition of the steps that read both publication
// jobs' artifacts.
const bothPublished = "needs.publish-server-image.result == 'success' && needs.publish-worker-artifacts.result == 'success'"

// The two publication jobs call the publishing workflows with no version,
// a preview of this commit with its -cover twin, granting what they
// publish with: on main when the run collects coverage, and on any branch
// when the changed job's plan finds no publication the platform jobs can
// install. The platform job downloads both artifacts when both ran, and
// deploys the -cover images exactly when the run collects coverage on
// main and both ran.
func TestUnitTheCloudWorkflowCallsThePublishingWorkflowsWithoutAVersion(t *testing.T) {
	wf := cloudWorkflowOf(t)
	for id, uses := range publicationJobs {
		j := wf.Job(id)
		if j == nil || j.Uses != uses || len(j.With) != 0 || !slices.Equal(j.Needs, []string{"changed"}) ||
			!maps.Equal(j.Permissions, map[string]string{"contents": "write", "packages": "write", "id-token": "write"}) ||
			j.If != "("+mainOnly+" && needs.changed.outputs.coverage == 'true') || needs.changed.outputs.publish == 'true'" {
			t.Errorf("the %s job is %+v", id, j)
		}
	}
	platform := wf.Job("platform")
	if platform == nil || !slices.Equal(platform.Needs, []string{"changed", "publish-server-image", "publish-worker-artifacts"}) ||
		!strings.HasPrefix(platform.If, "${{ !cancelled() && !failure() && ") {
		t.Fatalf("the platform job is %+v", platform)
	}
	if !slices.ContainsFunc(platform.Steps, func(s Step) bool {
		return labRun.MatchString(s.Run) && s.Env["COVERAGE"] == "${{ "+mainOnly+" && needs.changed.outputs.coverage == 'true' && "+bothPublished+" }}" &&
			strings.Contains(s.Run, `--cover-images "$RUNNER_TEMP/this-run/server/images.json"`) &&
			strings.Contains(s.Run, `--cover-images "$RUNNER_TEMP/this-run/worker/images.json"`)
	}) {
		t.Error("the run does not deploy the -cover images exactly when it collects coverage on main and both publications ran")
	}
	for name, dir := range map[string]string{"server-image": "${{ runner.temp }}/this-run/server", "worker-artifacts": "${{ runner.temp }}/this-run/worker"} {
		if !slices.ContainsFunc(platform.Downloads(), func(s Step) bool { return s.With["name"] == name && s.With["path"] == dir && s.If == bothPublished }) {
			t.Errorf("the platform job does not download this run's %s into %s when both publications ran", name, dir)
		}
	}
}

// The changed job plans whether the run publishes its own commit, with
// infraweave-lab on the run's branch, before any publication job, which
// reads its answer; it plans only when a platform job runs.
func TestUnitTheChangedJobPlansWhetherTheRunPublishes(t *testing.T) {
	changed := cloudWorkflowOf(t).Job("changed")
	if changed == nil {
		t.Fatal("no changed job")
	}
	i := slices.IndexFunc(changed.Steps, func(s Step) bool {
		return s.ID == "publish" &&
			strings.Contains(s.Run, `infraweave-lab" publications choose --plan --commit "$GITHUB_SHA" --branch "$GITHUB_REF_NAME" --output "$GITHUB_OUTPUT"`) &&
			s.Env["GH_TOKEN"] == "${{ github.token }}" && s.Env["GH_REPO"] == "${{ github.repository }}" &&
			s.If == "steps.platform.outputs.hosting-environments != '[]'"
	})
	if i < 0 {
		t.Fatal("the changed job does not plan the run's publication with infraweave-lab publications choose --plan")
	}
	if changed.Outputs["publish"] != "${{ steps.publish.outputs.publish }}" {
		t.Errorf("the changed job's publish output is %q", changed.Outputs["publish"])
	}
	platform := slices.IndexFunc(changed.Steps, func(s Step) bool { return s.ID == "platform" })
	if platform < 0 || platform > i {
		t.Errorf("the plan, step %d, runs before the platform choice, step %d", i, platform)
	}
}

// The platform job chooses the publications it installs with
// infraweave-lab, which takes this run's own publication of the commit
// first and refuses an older publication whose image's inputs changed,
// before the run provisions anything, on a checkout that holds the
// published commits; the download step only downloads the runs it chose,
// so no shell picks a run.
func TestUnitThePlatformJobChoosesItsPublicationsBeforeItProvisions(t *testing.T) {
	platform := cloudWorkflowOf(t).Job("platform")
	if platform == nil {
		t.Fatal("no platform job")
	}
	steps := platform.Steps
	index := func(match func(Step) bool) int { return slices.IndexFunc(steps, match) }
	checkout := index(func(s Step) bool { return strings.HasPrefix(s.Uses, "actions/checkout@") })
	build := index(func(s Step) bool {
		return strings.Contains(s.Run, `go build -o "$RUNNER_TEMP/bin/infraweave-lab" ./tools/infraweave-lab`)
	})
	thisRun := index(func(s Step) bool {
		return strings.HasPrefix(s.Uses, "actions/download-artifact@") && s.If == bothPublished
	})
	choose := index(func(s Step) bool {
		return s.ID == "publications" &&
			strings.Contains(s.Run, `infraweave-lab" publications choose --commit "$GITHUB_SHA" --branch "$GITHUB_REF_NAME" --run "$GITHUB_RUN_ID" --output "$GITHUB_OUTPUT"`) &&
			s.Env["GH_TOKEN"] == "${{ github.token }}" && s.Env["GH_REPO"] == "${{ github.repository }}"
	})
	download := index(func(s Step) bool { return s.ID == "release" })
	run := index(func(s Step) bool { return labRun.MatchString(s.Run) })
	switch {
	case checkout < 0 || steps[checkout].With["fetch-depth"] != "0":
		t.Error("the platform job's checkout does not hold the whole history the choice diffs")
	case choose < 0:
		t.Fatal("the platform job does not choose its publications with infraweave-lab publications choose")
	case build < 0 || build > choose:
		t.Error("the platform job builds infraweave-lab after it chooses its publications")
	case thisRun < 0 || thisRun > choose:
		t.Errorf("the platform job downloads this run's publications at step %d, not before it chooses at step %d", thisRun, choose)
	case download < choose || run < download:
		t.Errorf("the platform job chooses at step %d, downloads at step %d and runs at step %d", choose, download, run)
	}
	if download >= 0 {
		d := steps[download]
		if d.Env["WORKER_ARTIFACTS_RUN"] != "${{ steps.publications.outputs.worker-artifacts }}" ||
			d.Env["SERVER_IMAGE_RUN"] != "${{ steps.publications.outputs.server-image }}" || strings.Contains(d.Run, "gh run list") {
			t.Errorf("the download step picks its runs itself: %+v", d)
		}
	}
}

// Each capability profile of a cloud hosting environment's managed cloud
// platform has its coverage uploaded after a passing run under the name
// baseline merge records, cover-<hosting environment>-<name>, which the
// coverage job reads once, after every platform job.
func TestUnitThePlatformJobUploadsEachCapabilityProfilesCoverage(t *testing.T) {
	wf := cloudWorkflowOf(t)
	platform := wf.Job("platform")
	if platform == nil {
		t.Fatal("no platform job")
	}
	var uploaded []string
	for _, u := range platform.Uploads() {
		name, ok := strings.CutPrefix(u.With["name"], "cover-${{ matrix.hosting-environment }}-")
		if !ok {
			continue
		}
		uploaded = append(uploaded, name)
		if u.With["path"] != "${{ runner.temp }}/run/cover-${{ matrix.hosting-environment }}-"+name || u.If != "steps.run.outcome == 'success'" {
			t.Errorf("cover-%s uploads %q under %q", name, u.With["path"], u.If)
		}
	}
	slices.Sort(uploaded)
	for he, names := range platformProfiles(t) {
		if !slices.Equal(uploaded, slices.Sorted(slices.Values(names))) {
			t.Errorf("the platform job uploads the coverage of %v; %s's managed cloud platform runs %v", uploaded, he, names)
		}
	}
	c := wf.Job("coverage")
	if c == nil || !slices.Equal(c.Needs, []string{"platform"}) || c.If != "always() && "+mainOnly || c.Environment.Value != "" {
		t.Fatalf("the coverage job is %+v", c)
	}
}

// The records of the credential federation combinations outlive the runner,
// which is all that holds them, and are searched for the clouds'
// identifiers first.
func TestUnitThePlatformJobKeepsTheFederationRecords(t *testing.T) {
	wf := repositoryWorkflows(t).File("cloud-hosting-environments.yml")
	if wf == nil || wf.Job("platform") == nil {
		t.Fatal("cloud-hosting-environments.yml has no platform job")
	}
	j := wf.Job("platform")
	searched, search := step(t, j, " identifiers check ")
	kept := slices.IndexFunc(j.Steps, func(s Step) bool {
		return strings.HasPrefix(s.Uses, "actions/upload-artifact@") && strings.Contains(s.With["path"], "run/evidence")
	})
	if kept < searched {
		t.Fatalf("step %d uploads what step %d searches", kept, searched)
	}
	for _, name := range []string{managedcloudplatform.CombinationsFile, managedcloudplatform.AuditFile} {
		file := "/run/profiles/*/" + name
		if !strings.Contains(search.Run, `"$RUNNER_TEMP`+file+`"`) || !strings.Contains(j.Steps[kept].With["path"], "${{ runner.temp }}"+file+"\n") {
			t.Errorf("%s is not both searched and uploaded", name)
		}
	}
}
