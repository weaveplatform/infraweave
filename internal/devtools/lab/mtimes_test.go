package lab

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// history answers mtimes' git queries for a repository whose one commit,
// at Unix time 1000, changed go.mod.
type history struct{ calls [][]string }

func (h *history) Start(s command.Spec) (command.Process, error) {
	h.calls = append(h.calls, s.Args)
	switch {
	case slices.Contains(s.Args, "rev-parse"):
		_, _ = io.WriteString(s.Stdout, "false\n")
	case slices.Contains(s.Args, "ls-files"):
		_, _ = io.WriteString(s.Stdout, "go.mod\x00")
	case slices.Contains(s.Args, "log"):
		_, _ = io.WriteString(s.Stdout, "\x001000\x00\ngo.mod\x00")
	}
	return done{}, nil
}

func TestUnitMtimesStampsTheRepositoryFromItsHistory(t *testing.T) {
	repo := repository(t)
	tl, _ := labTools(t, repo)
	h := &history{}
	tl.commands = h
	out, errOut, code := runWith(t, tl, "mtimes")
	if code != 0 || out != "mtimes: set 1 files to their last commit's time and 1 directories to 2000-01-01\n" {
		t.Fatalf("mtimes: %d\n%s\n%s", code, out, errOut)
	}
	info, err := os.Stat(filepath.Join(repo, "go.mod"))
	if err != nil || info.ModTime().Unix() != 1000 {
		t.Errorf("go.mod: %v, %v", info, err)
	}
	if len(h.calls) != 4 || h.calls[0][0] != "-C" || !slices.Equal(h.calls[0][2:], []string{"rev-parse", "--is-shallow-repository"}) {
		t.Errorf("git calls %q", h.calls)
	}
	tl.commands = failing{}
	if _, errOut, code := runWith(t, tl, "mtimes"); code != 1 || !strings.Contains(errOut, "mtimes") {
		t.Errorf("mtimes without git: %d %s", code, errOut)
	}
	tl.dir = t.TempDir()
	if _, errOut, code := runWith(t, tl, "mtimes"); code != 1 || !strings.Contains(errOut, "go.mod") {
		t.Errorf("mtimes outside the repository: %d %s", code, errOut)
	}
	config := filepath.Join(t.TempDir(), "lab.yaml")
	if err := os.WriteFile(config, []byte("unknown: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := runWith(t, tl, "mtimes", "--config", config); code != 1 || !strings.Contains(errOut, "unknown") {
		t.Errorf("mtimes with an unknown setting: %d %s", code, errOut)
	}
}
