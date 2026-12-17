package lab

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/mtimes"
)

// tree answers mtimes' git queries for a repository whose HEAD holds
// go.mod alone.
type tree struct{ calls [][]string }

func (h *tree) Start(s command.Spec) (command.Process, error) {
	h.calls = append(h.calls, s.Args)
	if slices.Contains(s.Args, "ls-tree") {
		_, _ = io.WriteString(s.Stdout, "100644 blob "+goModObject+"\tgo.mod\x00")
	}
	return done{}, nil
}

// goModObject is the object ID the fake tree gives go.mod.
const goModObject = "9c1baf16710caf42520c8fd7d7a7cc26bca5adcd"

func TestUnitMtimesStampsTheRepositoryFromItsTree(t *testing.T) {
	repo := repository(t)
	tl, _ := labTools(t, repo)
	h := &tree{}
	tl.commands = h
	out, errOut, code := runWith(t, tl, "mtimes")
	if code != 0 || out != "mtimes: set 1 files to their content's time and 1 directories to 2000-01-01\n" {
		t.Fatalf("mtimes: %d\n%s\n%s", code, out, errOut)
	}
	want, err := mtimes.ContentTime(goModObject)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(repo, "go.mod"))
	if err != nil || !info.ModTime().Equal(want) {
		t.Errorf("go.mod: %v, %v; want %v", info, err, want)
	}
	if len(h.calls) != 2 || h.calls[0][0] != "-C" || !slices.Equal(h.calls[0][2:], []string{"ls-tree", "-r", "-z", "--full-tree", "HEAD"}) {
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
	config := filepath.Join(t.TempDir(), "infraweave-lab.yaml")
	if err := os.WriteFile(config, []byte("unknown: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := runWith(t, tl, "mtimes", "--config", config); code != 1 || !strings.Contains(errOut, "unknown") {
		t.Errorf("mtimes with an unknown setting: %d %s", code, errOut)
	}
}
