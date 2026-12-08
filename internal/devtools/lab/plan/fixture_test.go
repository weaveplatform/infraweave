package plan

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/graph"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/repo"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

type suiteCatalog = capabilityprofile.Catalog

// module is the fixture module's import path.
const module = "example.com/fixture/"

// git runs git in dir with an identity and without the user's hooks or
// signing, so a commit works on any machine.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-c", "user.name=fixture", "-c", "user.email=fixture@example.com", "-c", "commit.gpgsign=false",
		"-c", "core.hooksPath=" + os.DevNull, "-c", "init.defaultBranch=main", "-c", "core.autocrlf=false",
	}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// fixtureRepo copies the fixture module into a new repository with one
// commit and returns its directory and that commit.
func fixtureRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, repofiles.FS(t, "internal/devtools/lab/plan/testdata/module")); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "fixture")
	return dir, git(t, dir, "rev-parse", "HEAD")
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// edit appends a line to name, as Go or as any other text.
func edit(t *testing.T, dir, name string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	raw, err := repofiles.Read(t, p)
	if err != nil {
		t.Fatal(err)
	}
	line := "\n# edited\n"
	if strings.HasSuffix(name, ".go") {
		line = "\n// edited\n"
	}
	write(t, dir, name, string(raw)+line)
}

func catalog(t *testing.T) (*capabilityprofile.Catalog, error) {
	t.Helper()
	return capabilityprofile.Parse(repofiles.FS(t, "internal/devtools/lab/plan/testdata/hosting-environments"))
}

// noGH fails every gh call, as gh does without a login.
func noGH(string) selection.GH {
	return func(context.Context, ...string) ([]byte, error) { return nil, errors.New("gh: not logged in") }
}

func planner(t *testing.T, dir string) Planner {
	return Planner{Git: repo.Command, Go: graph.Go, GH: noGH, Catalog: func() (*capabilityprofile.Catalog, error) { return catalog(t) }, Dir: dir}
}

func fixtureMaps(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("testdata", "maps"))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

// names are a section's entry names, or a features section's
// partition:feature pairs.
func names(entries []Entry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, strings.TrimPrefix(e.Name, module))
	}
	return out
}

func featureNames(f FeaturesSection) []string {
	out := []string{}
	for _, q := range f.ParallelJobPartitions {
		for _, e := range q.Entries {
			out = append(out, q.Name+":"+e.Name)
		}
	}
	return out
}
