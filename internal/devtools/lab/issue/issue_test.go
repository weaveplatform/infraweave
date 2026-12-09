package issue_test

import (
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/issue"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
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
			{Name: "webhooks", Error: "the scenario failed\nstack"},
			{Name: "feedback", Error: strings.Repeat("x", 400)},
		},
		CleanupError: "the run's resources remain: infraweave-lab-1-run",
	}
	body := issue.Body(r, nil, getenv)
	for _, want := range []string{
		"The local-machine/vcs-provider-integration run on github failed at abc: https://github.com/o/r/actions/runs/9",
		"- `webhooks`: the scenario failed\n", strings.Repeat("x", 300) + "...", "The cleanup failed too", "infraweave-lab-1-run",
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
	return issue.Settings{Title: title, Result: result}, nil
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
