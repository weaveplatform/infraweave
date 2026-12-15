package plan

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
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

// names are a section's entry names, without the fixture module.
func names(entries []Entry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, strings.TrimPrefix(e.Name, module))
	}
	return out
}

// partitionNames are the names of the selected parallel job partitions.
func partitionNames(f FeaturesSection) []string { return names(f.ParallelJobPartitions) }

// fixtureCommit is the commit the fixture read map names.
const fixtureCommit = "0123456789abcdef0123456789abcdef01234567"

// hub is a fake GitHub API: each gh api path answers with its body, and
// an artifact ID downloads its zip. A commit without an answer of its own
// has its own tree and no pull request, and a name without artifacts an
// empty listing, as GitHub answers them; any other path fails.
type hub struct {
	paths map[string]string
	zips  map[int64][]byte
}

func newHub() *hub { return &hub{paths: map[string]string{}, zips: map[int64][]byte{}} }

func (h *hub) gh(string) selection.GH {
	return func(_ context.Context, args ...string) ([]byte, error) {
		if len(args) != 2 || args[0] != "api" {
			return nil, fmt.Errorf("gh %v", args)
		}
		path := strings.TrimPrefix(args[1], "repos/{owner}/{repo}/")
		if body, ok := h.paths[path]; ok {
			return []byte(body), nil
		}
		var id int64
		if _, err := fmt.Sscanf(path, "actions/artifacts/%d/zip", &id); err == nil && h.zips[id] != nil {
			return h.zips[id], nil
		}
		switch {
		case strings.HasPrefix(path, "actions/artifacts?name="):
			return []byte(`{"artifacts":[]}`), nil
		case strings.HasPrefix(path, "git/commits/"):
			return []byte(`{"tree":{"sha":"tree-of-` + strings.TrimPrefix(path, "git/commits/") + `"}}`), nil
		case strings.HasPrefix(path, "commits/") && strings.HasSuffix(path, "/pulls"):
			return []byte(`[]`), nil
		}
		return nil, errors.New("HTTP 404: " + path)
	}
}

// mapsZip is the fixture read map recorded at commit, zipped as its
// selection-maps artifact.
func mapsZip(t *testing.T, commit string) []byte {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(fixtureMaps(t), selection.ReadsFile))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(selection.ReadsFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(bytes.ReplaceAll(raw, []byte(fixtureCommit), []byte(commit))); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// mainRun is the workflow_run of an artifact a run on main of the
// repository uploaded.
const mainRun = `"workflow_run":{"id":70,"repository_id":1,"head_repository_id":1,"head_branch":"main"}`

// publishedGH serves the fixture maps, rekeyed to commit, as the
// selection-maps and coverage-baseline artifacts main published there.
func (h *hub) publishedGH(t *testing.T, commit string) *hub {
	t.Helper()
	for i, prefix := range []string{selection.ArtifactPrefix, selection.BaselinePrefix} {
		h.paths["actions/artifacts?name="+prefix+commit+"&per_page=100"] = fmt.Sprintf(
			`{"artifacts":[{"id":%d,"name":"%s","expired":false,"created_at":"2026-12-01T00:00:00Z",%s}]}`, 700+i, prefix+commit, mainRun)
	}
	h.zips[700] = mapsZip(t, commit)
	return h
}

// landedGH answers the calls Landed makes for commit: the pull request
// that landed it, whose successful run of the quality gate recorded the
// fixture maps and a baseline at merge, whose tree is mergeTree, and
// serves both artifacts by ID. A merge commit of commit's tree makes the
// run commit's landed record.
func (h *hub) landedGH(t *testing.T, commit, merge, mergeTree string, run int64) *hub {
	t.Helper()
	head := strings.Repeat("e", 40)
	h.paths["git/commits/"+commit] = `{"tree":{"sha":"tree-of-` + commit + `"}}`
	h.paths["git/commits/"+merge] = `{"tree":{"sha":"` + mergeTree + `"}}`
	h.paths["commits/"+commit+"/pulls"] = `[{"number":5,"merged_at":"2026-12-01T00:00:00Z"}]`
	h.paths["pulls/5"] = `{"head":{"sha":"` + head + `"}}`
	h.paths["actions/workflows/"+selection.GateWorkflow+"/runs?event=pull_request&status=success&head_sha="+head+"&per_page=20"] = fmt.Sprintf(
		`{"workflow_runs":[{"id":%d,"run_number":1,"run_attempt":1,"conclusion":"success"}]}`, run)
	h.paths[fmt.Sprintf("actions/runs/%d/artifacts?per_page=100&page=1", run)] = fmt.Sprintf(
		`{"artifacts":[{"id":802,"name":"%s","expired":false},{"id":800,"name":"%s%s","expired":false},{"id":801,"name":"%s%s","expired":false}]}`,
		selection.PlanArtifact, selection.ArtifactPrefix, merge, selection.BaselinePrefix, merge)
	h.zips[800] = mapsZip(t, merge)
	h.zips[802] = zipOf(t, selection.PlanFile, []byte(`{"schema":7,"head":"`+merge+`","records":{"coverage":true,"reads":true},"go":{"tests":{"mode":"all"}}}`))
	return h
}

// zipOf is an artifact holding one file, name, of content.
func zipOf(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
