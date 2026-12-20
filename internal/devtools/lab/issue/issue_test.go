package issue_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/issue"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/status"
)

// gh answers issue list with listed and records each call and its input.
type gh struct {
	listed string
	fail   string
	calls  [][]string
	input  string
}

func (g *gh) Start(s command.Spec) (command.Process, error) {
	g.calls = append(g.calls, s.Args)
	code := 0
	if s.Args[1] == g.fail {
		code = 1
	}
	if s.Args[1] == "list" && s.Stdout != nil {
		_, _ = io.WriteString(s.Stdout, g.listed)
	}
	if s.Stdin != nil {
		raw, _ := io.ReadAll(s.Stdin)
		g.input = string(raw)
	}
	return &process{code: code}, nil
}

type process struct{ code int }

func (p *process) Done() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

func (p *process) Wait() error {
	if p.code != 0 {
		return &command.ExitError{Code: p.code}
	}
	return nil
}

func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

func getenv(k string) string {
	return map[string]string{"GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": "o/r", "GITHUB_RUN_ID": "9"}[k]
}

func TestUnitTheBodyNamesEachFailedPhase(t *testing.T) {
	r := &journal.Result{
		CapabilityProfile: "local-machine/vcs-provider-integration", VersionControlProvider: "github", Revision: "abc",
		Phases: []journal.Phase{
			{Name: "source", Passed: true},
			{Name: "webhooks", Error: "the step failed\nstack"},
			{Name: "feedback", Error: strings.Repeat("x", 400)},
		},
		CleanupError: "the run's resources remain: infraweave-lab-1-run",
	}
	body := issue.Body(r, nil, getenv)
	for _, want := range []string{
		"The local-machine/vcs-provider-integration run on github failed at abc: https://github.com/o/r/actions/runs/9",
		"- `webhooks`: the step failed\n", strings.Repeat("x", 300) + "...", "The cleanup failed too", "infraweave-lab-1-run",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the body lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "`source`") || strings.Contains(body, "stack") {
		t.Errorf("the body names a phase that passed or a second line:\n%s", body)
	}
}

func TestUnitTheBodyQuotesTheRunsErrorWithoutPhases(t *testing.T) {
	body := issue.Body(&journal.Result{CapabilityProfile: "local-machine/vcs-provider-integration", Error: "preflight on vcs: no Docker"}, nil, getenv)
	if !strings.Contains(body, "The local-machine/vcs-provider-integration run failed") || !strings.Contains(body, "preflight on vcs: no Docker") {
		t.Errorf("body:\n%s", body)
	}
	if body := issue.Body(&journal.Result{CapabilityProfile: "local-machine/vcs-provider-integration"}, nil, getenv); strings.Contains(body, "Error:") {
		t.Errorf("a result without an error:\n%s", body)
	}
	body = issue.Body(nil, errors.New("open result.json: no such file"), getenv)
	if !strings.Contains(body, "before it wrote its result: open result.json") {
		t.Errorf("an unreadable result:\n%s", body)
	}
	if body := issue.Body(&journal.Result{Phases: []journal.Phase{{Name: "sources"}}}, nil, getenv); !strings.Contains(body, "no error recorded") {
		t.Errorf("a phase without an error:\n%s", body)
	}
}

func TestUnitFileCommentsOnTheOpenIssueOfItsTitle(t *testing.T) {
	const title = "local-machine · vcs-provider-integration failed on github"
	g := &gh{listed: `[{"number":3,"title":"` + title + ` (old)"},{"number":7,"title":"` + title + `"}]`}
	if err := issue.File(t.Context(), issue.Tools{Commands: g, GH: "gh"}, title, "body", io.Discard); err != nil {
		t.Fatal(err)
	}
	if last := strings.Join(g.calls[1], " "); last != "issue comment 7 --body-file -" || g.input != "body" {
		t.Errorf("gh %s with %q", last, g.input)
	}
	if search := strings.Join(g.calls[0], " "); !strings.Contains(search, `"`+title+`" in:title`) {
		t.Errorf("gh %s", search)
	}
	g = &gh{listed: `[{"number":3,"title":"` + title + ` (old)"}]`}
	if err := issue.File(t.Context(), issue.Tools{Commands: g, GH: "gh"}, title, "body", io.Discard); err != nil {
		t.Fatal(err)
	}
	if last := strings.Join(g.calls[1], " "); last != "issue create --title "+title+" --body-file -" {
		t.Errorf("gh %s", last)
	}
}

func TestUnitFileNamesWhatGHCouldNotDo(t *testing.T) {
	for name, g := range map[string]*gh{
		"list":    {fail: "list"},
		"json":    {listed: "not json"},
		"comment": {listed: `[{"number":1,"title":"t"}]`, fail: "comment"},
	} {
		if err := issue.File(t.Context(), issue.Tools{Commands: g, GH: "gh"}, "t", "b", io.Discard); !errors.Is(err, issue.ErrIssue) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func load(cmd *cobra.Command) (issue.Settings, error) {
	title, _ := cmd.Flags().GetString("title")
	result, _ := cmd.Flags().GetString("result")
	directory, _ := cmd.Flags().GetString("directory")
	prefix, _ := cmd.Flags().GetString("title-prefix")
	return issue.Settings{Title: title, Result: result, Directory: directory, TitlePrefix: prefix}, nil
}

func TestUnitTheIssueCommandFilesTheRunsResult(t *testing.T) {
	dir := t.TempDir()
	result := filepath.Join(dir, journal.ResultFile)
	if err := journal.WriteJSON(
		result,
		journal.Result{CapabilityProfile: "local-machine/vcs-provider-integration", VersionControlProvider: "gitlab", Error: "up on vcs: GitLab did not start"},
	); err != nil {
		t.Fatal(err)
	}
	g := &gh{listed: "[]"}
	cmd := issue.NewCommand(load, issue.Tools{Commands: g, GH: "gh", Getenv: getenv})
	cmd.SetArgs([]string{"--title", "local-machine · vcs-provider-integration failed on gitlab", "--result", result})
	cmd.SetOut(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(g.input, "GitLab did not start") {
		t.Errorf("the issue's body %q", g.input)
	}
	cmd = issue.NewCommand(load, issue.Tools{Commands: g, GH: "gh", Getenv: getenv})
	cmd.SetArgs([]string{"--title", "t"})
	if err := cmd.Execute(); !errors.Is(err, issue.ErrIssue) {
		t.Errorf("no --result = %v", err)
	}
	errLoad := errors.New("settings")
	cmd = issue.NewCommand(func(*cobra.Command) (issue.Settings, error) { return issue.Settings{}, errLoad }, issue.Tools{})
	cmd.SetArgs(nil)
	if err := cmd.Execute(); !errors.Is(err, errLoad) {
		t.Errorf("settings that do not load = %v", err)
	}
}

// A whole cloud run's directory files one issue for each capability
// profile whose result.json did not pass, titled by the prefix and the
// capability profile's name, and none for one that passed.
func TestUnitADirectoryOpensOneIssuePerFailedCapabilityProfile(t *testing.T) {
	dir := t.TempDir()
	for name, passed := range map[string]bool{"object-storage-drivers": true, "vcs-provider-integration": false, "worker-pools": false} {
		if err := os.MkdirAll(filepath.Join(dir, status.ProfilesDirectory, name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteJSON(
			filepath.Join(dir, status.ProfilesDirectory, name, journal.ResultFile),
			journal.Result{CapabilityProfile: "aws/" + name, Passed: passed, Error: name + " did not pass"},
		); err != nil {
			t.Fatal(err)
		}
	}
	g := &gh{listed: `[{"number":7,"title":"aws · worker-pools failed"}]`}
	cmd := issue.NewCommand(load, issue.Tools{Commands: g, GH: "gh", Getenv: getenv})
	cmd.SetArgs([]string{"--directory", dir, "--title-prefix", "aws · "})
	cmd.SetOut(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var filed []string
	for _, c := range g.calls {
		switch c[1] {
		case "create":
			filed = append(filed, "create "+c[3])
		case "comment":
			filed = append(filed, "comment "+c[2])
		}
	}
	if want := []string{"create aws · vcs-provider-integration failed", "comment 7"}; !slices.Equal(filed, want) {
		t.Errorf("filed %q; want %q", filed, want)
	}

	// A run that failed before any capability profile wrote a result files
	// one issue from the run's own result.json.
	early := t.TempDir()
	if err := journal.WriteJSON(
		filepath.Join(early, journal.ResultFile),
		journal.Result{CapabilityProfile: "aws/managed-cloud-platform", Error: "preflight: a secret is unset"},
	); err != nil {
		t.Fatal(err)
	}
	g = &gh{listed: "[]"}
	cmd = issue.NewCommand(load, issue.Tools{Commands: g, GH: "gh", Getenv: getenv})
	cmd.SetArgs([]string{"--directory", early, "--title-prefix", "aws · "})
	cmd.SetOut(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if len(g.calls) != 2 || g.calls[1][3] != "aws · managed-cloud-platform failed" || !strings.Contains(g.input, "a secret is unset") {
		t.Errorf("an early failure filed %q with %q", g.calls, g.input)
	}

	for _, args := range [][]string{{"--directory", dir}, {"--directory", dir, "--title", "t"}, {"--title-prefix", "aws · ", "--result", "r"}} {
		cmd = issue.NewCommand(load, issue.Tools{Commands: g, GH: "gh", Getenv: getenv})
		cmd.SetArgs(args)
		if err := cmd.Execute(); !errors.Is(err, issue.ErrIssue) {
			t.Errorf("%q = %v; want ErrIssue", args, err)
		}
	}
	g = &gh{listed: "[]", fail: "create"}
	cmd = issue.NewCommand(load, issue.Tools{Commands: g, GH: "gh", Getenv: getenv})
	cmd.SetArgs([]string{"--directory", dir, "--title-prefix", "aws · "})
	if err := cmd.Execute(); !errors.Is(err, issue.ErrIssue) {
		t.Errorf("a create that fails = %v", err)
	}
}

// A whole cloud run whose preflight failed skips every capability
// profile: each profile's issue names why it was skipped, and the run's
// own error, which its result.json holds.
func TestUnitASkippedCapabilityProfilesIssueNamesWhyAndTheRunsError(t *testing.T) {
	dir := t.TempDir()
	write := func(file string, r journal.Result) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteJSON(file, r); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, journal.ResultFile), journal.Result{
		CapabilityProfile: "aws", Revision: "abc", Error: "preflight: 3 problems\ndetail",
		Phases: []journal.Phase{{Name: "cross-cloud-workers", Directory: "profiles/cross-cloud-workers", Skipped: "preflight failed"}},
	})
	write(filepath.Join(dir, status.ProfilesDirectory, "cross-cloud-workers", journal.ResultFile),
		journal.Result{CapabilityProfile: "aws/cross-cloud-workers", Revision: "abc", Skipped: "preflight failed"})
	g := &gh{listed: "[]"}
	if err := issue.FileDirectory(t.Context(), issue.Tools{Commands: g, GH: "gh", Getenv: getenv}, dir, "aws · ", io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"The aws/cross-cloud-workers run failed at abc", "Skipped: preflight failed", "preflight: 3 problems"} {
		if !strings.Contains(g.input, want) {
			t.Errorf("the issue lacks %q:\n%s", want, g.input)
		}
	}
	if strings.Contains(g.input, "detail") {
		t.Errorf("the issue quotes more than the run error's first line:\n%s", g.input)
	}

	// The run's own result names each skipped phase's reason.
	body := issue.Body(&journal.Result{CapabilityProfile: "aws", Phases: []journal.Phase{{Name: "deployed-server-journeys", Skipped: "preflight failed"}}}, nil, getenv)
	if !strings.Contains(body, "- `deployed-server-journeys`: skipped: preflight failed\n") {
		t.Errorf("the body does not name the phase's skip reason:\n%s", body)
	}
}
