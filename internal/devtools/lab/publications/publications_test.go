package publications_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/publications"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

var (
	// underTest is the commit the cloud run tests, and older the commit of
	// the newest publication when underTest has none.
	underTest = strings.Repeat("c", 40)
	older     = strings.Repeat("a", 40)
)

// branch is the cloud-run branch the branch tests run on.
const branch = "cloud-run/published-artifacts"

// run is a workflow run as the model serves it.
type run struct {
	id   int64
	head string
	// branch is the run's branch; empty is main.
	branch string
}

// actions is a chi model of the Actions API's listing of a workflow's
// successful runs on a branch, newest first, as GitHub orders them, and
// of a run's artifacts.
type actions struct {
	t *testing.T
	// runs are each workflow's successful runs, newest first.
	runs map[string][]run
	// artifacts are the artifacts each run uploaded, by run and name,
	// each with the head commit of the run that uploaded it.
	artifacts map[int64]map[string]string
	// broken fails every listing.
	broken bool
	srv    *httptest.Server
}

func newActions(t *testing.T, runs map[string][]run) *actions {
	t.Helper()
	a := &actions{t: t, runs: runs, artifacts: map[int64]map[string]string{}}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if a.broken {
				http.Error(w, "broken", http.StatusBadGateway)
				return
			}
			next.ServeHTTP(w, req)
		})
	})
	r.Get("/repos/owner/repo/actions/workflows/{workflow}/runs", func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		if q.Get("branch") == "" || q.Get("status") != "success" {
			t.Errorf("the listing asks for branch %q, status %q", q.Get("branch"), q.Get("status"))
		}
		out := []map[string]any{}
		for _, r := range a.runs[chi.URLParam(req, "workflow")] {
			on := cmp.Or(r.branch, "main")
			if head := q.Get("head_sha"); on == q.Get("branch") && (head == "" || head == r.head) {
				out = append(out, map[string]any{"id": r.id, "head_sha": r.head, "head_branch": on, "conclusion": "success"})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(out), "workflow_runs": out})
	})
	r.Get("/repos/owner/repo/actions/runs/{run}/artifacts", func(w http.ResponseWriter, req *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(req, "run"), 10, 64)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		// Every run also holds an unrelated artifact and an expired copy of
		// each, which no choice may take.
		out := []map[string]any{{"id": 1, "name": "reads-unit", "expired": false, "workflow_run": map[string]any{"id": id, "head_sha": underTest}}}
		for name, head := range a.artifacts[id] {
			out = append(out,
				map[string]any{"id": 2, "name": name, "expired": true, "workflow_run": map[string]any{"id": id, "head_sha": underTest}},
				map[string]any{"id": 3, "name": name, "expired": false, "workflow_run": map[string]any{"id": id, "head_sha": head}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(out), "artifacts": out})
	})
	a.srv = httptest.NewServer(r)
	t.Cleanup(a.srv.Close)
	return a
}

// rebuilt answers Rebuilt from changes, the rebuilt images of each base;
// a base it lacks fails, as a commit the checkout lacks does.
func rebuilt(changes map[string][]testselection.Rebuild) func(context.Context, string) ([]testselection.Rebuild, error) {
	return func(_ context.Context, base string) ([]testselection.Rebuild, error) {
		r, ok := changes[base]
		if !ok {
			return nil, errors.New("diff " + base + ": bad object")
		}
		return r, nil
	}
}

// choose runs publications choose against a and changes, returning the
// output file's text, standard output and the error.
func choose(t *testing.T, a *actions, changes map[string][]testselection.Rebuild, args ...string) (string, string, error) {
	t.Helper()
	env := map[string]string{"GH_TOKEN": "token", "GH_REPO": "owner/repo", "GITHUB_API_URL": a.srv.URL + "/"}
	output := filepath.Join(t.TempDir(), "output")
	cmd := publications.NewCommand(func(c *cobra.Command) (publications.Settings, error) {
		commit, _ := c.Flags().GetString("commit")
		out, _ := c.Flags().GetString("output")
		branch, _ := c.Flags().GetString("branch")
		run, _ := c.Flags().GetInt64("run")
		plan, _ := c.Flags().GetBool("plan")
		return publications.Settings{Commit: commit, Output: out, Branch: branch, Run: run, Plan: plan}, nil
	}, publications.Tools{Getenv: func(k string) string { return env[k] }, Rebuilt: rebuilt(changes)})
	var out, errOut strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(append([]string{"choose", "--output", output}, args...))
	err := cmd.ExecuteContext(t.Context())
	raw, readErr := repofiles.Read(t, output)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		t.Fatal(readErr)
	}
	return string(raw), out.String(), err
}

// A publication of the commit under test is used as it is, without a
// comparison of sources, even when an older one is newer.
func TestUnitChooseUsesThePublicationOfTheCommitUnderTest(t *testing.T) {
	t.Parallel()
	a := newActions(t, map[string][]run{
		"worker-artifacts.yml": {{id: 12, head: older}, {id: 11, head: underTest}},
		"server-image.yml":     {{id: 21, head: underTest}},
	})
	output, stdout, err := choose(t, a, nil, "--commit", underTest)
	if err != nil {
		t.Fatal(err)
	}
	if want := "worker-artifacts=11\nserver-image=21\n"; output != want {
		t.Errorf("output = %q; want %q", output, want)
	}
	for _, line := range []string{
		"worker-artifacts: run 11 of worker-artifacts.yml published " + underTest + ", the commit under test.",
		"server-image: run 21 of server-image.yml published " + underTest + ", the commit under test.",
	} {
		if !strings.Contains(stdout, line+"\n") {
			t.Errorf("stdout lacks %q:\n%s", line, stdout)
		}
	}
}

// An older publication stands in for the commit under test when none of
// its image's inputs changed since its commit, and the line says which
// commit and why.
func TestUnitChooseUsesAnOlderPublicationWhoseSourcesAreUnchanged(t *testing.T) {
	t.Parallel()
	a := newActions(t, map[string][]run{
		"worker-artifacts.yml": {{id: 12, head: older}},
		"server-image.yml":     {{id: 22, head: older}},
	})
	// A runner image rebuilt is no input of either publication.
	changes := map[string][]testselection.Rebuild{older: {{Target: image.RunnerPrefix + "terraform", Paths: []string{"deploy/images/runner-terraform/Dockerfile"}}}}
	output, stdout, err := choose(t, a, changes, "--commit", underTest)
	if err != nil {
		t.Fatal(err)
	}
	if want := "worker-artifacts=12\nserver-image=22\n"; output != want {
		t.Errorf("output = %q; want %q", output, want)
	}
	want := "worker-artifacts: run 12 of worker-artifacts.yml published " + older + ", not the commit under test " + underTest +
		"; none of the worker image's inputs changed from " + older + " to " + underTest + ", so it stands in for one of " + underTest + ".\n"
	if !strings.Contains(stdout, want) {
		t.Errorf("stdout lacks %q:\n%s", want, stdout)
	}
}

// An older publication whose image's inputs changed since its commit is
// refused before anything is provisioned: the error names the changed
// paths, the commit under test and the dispatch that publishes it, for
// each publication refused, and no run is written.
func TestUnitChooseRefusesAnOlderPublicationWhoseSourcesChanged(t *testing.T) {
	t.Parallel()
	a := newActions(t, map[string][]run{
		"worker-artifacts.yml": {{id: 12, head: older}},
		"server-image.yml":     {{id: 22, head: older}},
	})
	changes := map[string][]testselection.Rebuild{older: {
		{Target: image.TargetServer, Paths: []string{"cmd/infraweave/main.go"}},
		{Target: image.TargetWorker, Paths: []string{"cmd/infraweave/main.go", "deploy/helm/infraweave-workers/values.schema.json"}},
	}}
	output, _, err := choose(t, a, changes, "--commit", underTest)
	if err == nil {
		t.Fatal("no error")
	}
	if output != "" {
		t.Errorf("output = %q; want none", output)
	}
	for _, want := range []string{
		"the newest successful worker-artifacts.yml run on main, run 12, published " + older + ", and the worker image's inputs changed from it to the commit under test " +
			underTest + ": cmd/infraweave/main.go, deploy/helm/infraweave-workers/values.schema.json; publish " + underTest +
			" first with gh workflow run worker-artifacts.yml --ref main",
		"the newest successful server-image.yml run on main, run 22, published " + older + ", and the server image's inputs changed from it to the commit under test " +
			underTest + ": cmd/infraweave/main.go; publish " + underTest + " first with gh workflow run server-image.yml --ref main",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
}

// A refusal names the first ten changed paths and counts the rest.
func TestUnitChooseCountsThePathsBeyondTheFirstTen(t *testing.T) {
	t.Parallel()
	a := newActions(t, map[string][]run{
		"worker-artifacts.yml": {{id: 12, head: older}},
		"server-image.yml":     {{id: 21, head: underTest}},
	})
	paths := make([]string, 0, 12)
	for _, c := range "abcdefghijkl" {
		paths = append(paths, "internal/"+string(c)+".go")
	}
	_, _, err := choose(t, a, map[string][]testselection.Rebuild{older: {{Target: image.TargetWorker, Paths: paths}}}, "--commit", underTest)
	if want := strings.Join(paths[:10], ", ") + " and 2 more; publish"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v; want it to hold %q", err, want)
	}
}

// No successful publication on main fails as the step always has, naming
// the workflow and its artifact.
func TestUnitChooseFailsWithoutAPublication(t *testing.T) {
	t.Parallel()
	a := newActions(t, map[string][]run{"server-image.yml": {{id: 21, head: underTest}}})
	output, _, err := choose(t, a, nil, "--commit", underTest)
	if err == nil || !strings.Contains(err.Error(), "no successful worker-artifacts.yml run on main publishes worker-artifacts") {
		t.Fatalf("err = %v", err)
	}
	if output != "" {
		t.Errorf("output = %q; want none", output)
	}
}

// A comparison that cannot run, as for a published commit the checkout
// lacks, a listing that fails and settings that name no commit, no output
// or no token fail the command rather than pass a publication unchecked.
func TestUnitChooseFailsWhatItCannotCheck(t *testing.T) {
	t.Parallel()
	a := newActions(t, map[string][]run{
		"worker-artifacts.yml": {{id: 12, head: older}},
		"server-image.yml":     {{id: 21, head: underTest}},
	})
	if _, _, err := choose(t, a, nil, "--commit", underTest); err == nil || !strings.Contains(err.Error(), "diff "+older+": bad object") ||
		!strings.Contains(err.Error(), "fetch-depth: 0") {
		t.Errorf("a published commit the checkout lacks: %v", err)
	}
	if _, _, err := choose(t, a, nil, "--commit", "main"); !errors.Is(err, publications.ErrPublication) {
		t.Errorf("a commit that is no full hash: %v", err)
	}
	broken := newActions(t, nil)
	broken.broken = true
	if _, _, err := choose(t, broken, nil, "--commit", underTest); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Errorf("a listing that fails: %v", err)
	}
	cmd := publications.NewCommand(func(*cobra.Command) (publications.Settings, error) {
		return publications.Settings{Commit: underTest}, nil
	}, publications.Tools{Getenv: func(string) string { return "" }})
	cmd.SetArgs([]string{"choose"})
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&strings.Builder{})
	if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, publications.ErrPublication) {
		t.Errorf("no output: %v", err)
	}
	exact := newActions(t, map[string][]run{
		"worker-artifacts.yml": {{id: 11, head: underTest}},
		"server-image.yml":     {{id: 21, head: underTest}},
	})
	reads := map[string]string{"GH_TOKEN": "token", "GH_REPO": "owner/repo", "GITHUB_API_URL": exact.srv.URL + "/"}
	for name, c := range map[string]struct {
		settings publications.Settings
		env      map[string]string
		want     string
	}{
		"no token":                   {publications.Settings{Commit: underTest, Output: "output"}, nil, "GH_TOKEN"},
		"a repository of no owner":   {publications.Settings{Commit: underTest, Output: "output"}, map[string]string{"GH_TOKEN": "token", "GH_REPO": "repo"}, `"repo" is not owner/name`},
		"an output it cannot create": {publications.Settings{Commit: underTest, Output: filepath.Join(t.TempDir(), "missing", "output")}, reads, "missing"},
	} {
		env := c.env
		cmd := publications.NewCommand(func(*cobra.Command) (publications.Settings, error) { return c.settings, nil },
			publications.Tools{Getenv: func(k string) string { return env[k] }, Rebuilt: rebuilt(nil)})
		cmd.SetArgs([]string{"choose"})
		cmd.SetOut(&strings.Builder{})
		cmd.SetErr(&strings.Builder{})
		if err := cmd.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	cmd = publications.NewCommand(func(*cobra.Command) (publications.Settings, error) {
		return publications.Settings{}, errors.New("settings do not load")
	},
		publications.Tools{})
	cmd.SetArgs([]string{"choose"})
	cmd.SetOut(&strings.Builder{})
	cmd.SetErr(&strings.Builder{})
	if err := cmd.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), "settings do not load") {
		t.Errorf("settings that do not load: %v", err)
	}
}

// publications alone prints its help, naming choose.
func TestUnitPublicationsPrintsItsHelp(t *testing.T) {
	t.Parallel()
	cmd := publications.NewCommand(nil, publications.Tools{})
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetArgs(nil)
	if err := cmd.ExecuteContext(t.Context()); err != nil || !strings.Contains(out.String(), "choose") {
		t.Errorf("help = %q, %v", out.String(), err)
	}
}

// thisRun is the cloud run's own workflow run.
const thisRun = 99

// The publications the cloud run made itself, artifacts of --run of the
// commit under test, come first: they are the commit's whatever the
// standalone runs hold, and nothing is diffed.
func TestUnitChooseUsesThePublicationsThisRunMade(t *testing.T) {
	t.Parallel()
	a := newActions(t, map[string][]run{
		"worker-artifacts.yml": {{id: 12, head: older}},
		"server-image.yml":     {{id: 22, head: older}},
	})
	a.artifacts[thisRun] = map[string]string{"worker-artifacts": underTest, "server-image": underTest}
	output, stdout, err := choose(t, a, nil, "--commit", underTest, "--run", "99")
	if err != nil {
		t.Fatal(err)
	}
	if want := "worker-artifacts=99\nserver-image=99\n"; output != want {
		t.Errorf("output = %q; want %q", output, want)
	}
	if want := "worker-artifacts: this run, 99, published " + underTest + ", the commit under test, through worker-artifacts.yml.\n"; !strings.Contains(stdout, want) {
		t.Errorf("stdout lacks %q:\n%s", want, stdout)
	}
}

// An artifact of --run from another commit, or a --run that uploaded
// none, is no publication of the commit under test, and the choice goes on
// to the workflows' own runs.
func TestUnitChooseIgnoresThisRunsArtifactsOfAnotherCommit(t *testing.T) {
	t.Parallel()
	a := newActions(t, map[string][]run{
		"worker-artifacts.yml": {{id: 11, head: underTest}},
		"server-image.yml":     {{id: 21, head: underTest}},
	})
	a.artifacts[thisRun] = map[string]string{"worker-artifacts": older}
	output, _, err := choose(t, a, nil, "--commit", underTest, "--run", "99")
	if err != nil {
		t.Fatal(err)
	}
	if want := "worker-artifacts=11\nserver-image=21\n"; output != want {
		t.Errorf("output = %q; want %q", output, want)
	}
}

// On a cloud-run branch the choice reads the branch's publications, then
// main's; an older publication is compared before main's, and a refusal
// tells to publish on the run's own branch.
func TestUnitChooseOnACloudRunBranchReadsTheBranchsPublicationsFirst(t *testing.T) {
	t.Parallel()
	a := newActions(t, map[string][]run{
		"worker-artifacts.yml": {{id: 13, head: underTest, branch: branch}, {id: 12, head: underTest}},
		"server-image.yml":     {{id: 23, head: older, branch: branch}, {id: 22, head: older}},
	})
	changes := map[string][]testselection.Rebuild{older: {{Target: image.TargetServer, Paths: []string{"cmd/infraweave/main.go"}}}}
	_, stdout, err := choose(t, a, changes, "--commit", underTest, "--branch", branch)
	if want := "worker-artifacts: run 13 of worker-artifacts.yml published " + underTest + ", the commit under test.\n"; !strings.Contains(stdout, want) {
		t.Errorf("stdout lacks %q:\n%s", want, stdout)
	}
	if want := "the newest successful server-image.yml run on " + branch + ", run 23, published " + older +
		", and the server image's inputs changed from it to the commit under test " + underTest +
		": cmd/infraweave/main.go; publish " + underTest + " first with gh workflow run server-image.yml --ref " + branch; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v; want it to hold %q", err, want)
	}
	// main's exact publication stands in when the branch has none.
	b := newActions(t, map[string][]run{
		"worker-artifacts.yml": {{id: 12, head: underTest}},
		"server-image.yml":     {{id: 23, head: older, branch: branch}, {id: 21, head: underTest}},
	})
	output, _, err := choose(t, b, changes, "--commit", underTest, "--branch", branch)
	if err != nil || output != "worker-artifacts=12\nserver-image=21\n" {
		t.Errorf("output = %q, %v", output, err)
	}
}

// --plan decides whether the cloud run publishes its own commit before it
// provisions: publish=false when every publication can be chosen, and
// publish=true, with each refusal printed rather than failing, when one is
// refused or none exists. A listing that fails still fails it.
func TestUnitChoosePlanSaysWhetherTheRunPublishes(t *testing.T) {
	t.Parallel()
	exact := newActions(t, map[string][]run{
		"worker-artifacts.yml": {{id: 11, head: underTest}},
		"server-image.yml":     {{id: 21, head: underTest}},
	})
	if output, _, err := choose(t, exact, nil, "--commit", underTest, "--plan"); err != nil || output != "publish=false\n" {
		t.Errorf("exact publications: output %q, %v", output, err)
	}
	stale := newActions(t, map[string][]run{
		"worker-artifacts.yml": {{id: 12, head: older}},
		"server-image.yml":     {{id: 21, head: underTest}},
	})
	changes := map[string][]testselection.Rebuild{older: {{Target: image.TargetWorker, Paths: []string{"deploy/helm/infraweave-workers/values.yaml"}}}}
	output, stdout, err := choose(t, stale, changes, "--commit", underTest, "--plan")
	if err != nil || output != "publish=true\n" {
		t.Errorf("a refused publication: output %q, %v", output, err)
	}
	if want := "worker image's inputs changed from it to the commit under test " + underTest + ": deploy/helm/infraweave-workers/values.yaml"; !strings.Contains(stdout, want) {
		t.Errorf("stdout names no refusal:\n%s", stdout)
	}
	none := newActions(t, nil)
	if output, _, err := choose(t, none, nil, "--commit", underTest, "--plan"); err != nil || output != "publish=true\n" {
		t.Errorf("no publication: output %q, %v", output, err)
	}
	none.broken = true
	if _, _, err := choose(t, none, nil, "--commit", underTest, "--plan"); err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Errorf("a listing that fails: %v", err)
	}
}
