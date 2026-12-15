package lab

import (
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// passedOnce answers changed's queries for a nightly whose run 20 passed
// postgres-next at commit 1111…, with nothing changed since.
type passedOnce struct{ specs []command.Spec }

func (p *passedOnce) Start(s command.Spec) (command.Process, error) {
	p.specs = append(p.specs, s)
	call := strings.Join(s.Args, " ")
	switch {
	case s.Path == "gh" && strings.Contains(call, "/runs/20/jobs"):
		_, _ = io.WriteString(s.Stdout, `{"jobs": [{"name": "postgres-next (core)", "conclusion": "success"}]}`)
	case s.Path == "gh":
		_, _ = io.WriteString(
			s.Stdout,
			`{"workflow_runs": [{"id": 30}, {"id": 20, "head_branch": "main", "head_sha": "1111111111111111111111111111111111111111", "html_url": "https://example.test/runs/20"}]}`,
		)
	case s.Path == "go":
		_, _ = io.WriteString(s.Stdout, `{"Dir": "/repo/internal/store/pg", "Module": {"Main": true, "Dir": "/repo"}, "GoFiles": ["pg.go"]}`)
	case slices.Contains(s.Args, "diff"):
		_, _ = io.WriteString(s.Stdout, "docs/README.md\x00")
	}
	return done{}, nil
}

func TestUnitChangedDecidesFromTheLastPassInTheRepository(t *testing.T) {
	repo := repository(t)
	tl, _ := labTools(t, repo)
	tl.environ = func() []string { return []string{"PATH=/bin", "GITHUB_RUN_ID=30"} }
	p := &passedOnce{}
	tl.commands = p
	output := filepath.Join(t.TempDir(), "github-output")
	out, errOut, code := runWith(t, tl, "changed", "--workflow", "nightly.yml", "--job", "postgres-next",
		"--packages", "./internal/store/pg", "--output", output)
	if code != 0 || !strings.HasPrefix(out, "**postgres-next** has nothing to run: ") {
		t.Fatalf("changed: %d\n%s\n%s", code, out, errOut)
	}
	raw, err := repofiles.Read(t, output)
	if err != nil || string(raw) != "run=false\nlast-pass=1111111111111111111111111111111111111111\n" {
		t.Errorf("output %q, %v", raw, err)
	}
	for _, s := range p.specs {
		if s.Path == "git" && s.Args[1] != repo || s.Path != "git" && s.Dir != repo {
			t.Errorf("%s %q runs outside the repository", s.Path, s.Args)
		}
		if s.Path == "go" && !slices.Contains(s.Env, "GOWORK=off") {
			t.Errorf("go list without GOWORK=off: %q", s.Env)
		}
		if s.Path == "gh" && strings.Contains(strings.Join(s.Args, " "), "/runs/30/jobs") {
			t.Error("the deciding run was searched for its own pass")
		}
	}
	if _, errOut, code := runWith(t, tl, "changed", "--job", "postgres-next", "--paths", "a"); code != 1 || !strings.Contains(errOut, "--workflow") {
		t.Errorf("changed without a workflow: %d %s", code, errOut)
	}
	tl.dir = t.TempDir()
	out, _, code = runWith(t, tl, "changed", "--workflow", "nightly.yml", "--job", "postgres-next", "--packages", "./internal/store/pg")
	if code != 0 || !strings.Contains(out, "runs: its last pass could not be found: ") {
		t.Errorf("changed outside the repository: %d %s", code, out)
	}
}
