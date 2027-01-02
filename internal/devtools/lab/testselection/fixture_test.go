package testselection

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/graph"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/repo"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

type suiteCatalog = capabilityprofile.Catalog

// module is the fixture module's import path.
const module = "example.com/fixture/"

// git runs git in dir with an identity and without the user's hooks or
// signing, so a commit works on any machine.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitIn(t.Context(), dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// gitIn is git for a caller that reports the error itself.
func gitIn(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{
		"-c", "user.name=fixture", "-c", "user.email=fixture@example.com", "-c", "commit.gpgsign=false",
		"-c", "core.hooksPath=" + os.DevNull, "-c", "init.defaultBranch=main", "-c", "core.autocrlf=false",
	}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %w\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

// template is the fixture repository every fixtureRepo copies: building
// it once spares each test the four git processes that create it.
// TestMain removes it.
var template struct {
	once        sync.Once
	dir, commit string
	err         error
}

func TestMain(m *testing.M) {
	code := m.Run()
	if template.dir != "" {
		_ = os.RemoveAll(template.dir)
	}
	os.Exit(code)
}

// buildTemplate commits the fixture module into a new repository.
func buildTemplate(t *testing.T) {
	template.dir, template.err = os.MkdirTemp("", "testselection-fixture-")
	if template.err != nil {
		return
	}
	if template.err = os.CopyFS(template.dir, repofiles.FS(t, "internal/devtools/lab/testselection/testdata/module")); template.err != nil {
		return
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-q", "-m", "fixture"}} {
		if _, template.err = gitIn(context.Background(), template.dir, args...); template.err != nil {
			return
		}
	}
	template.commit, template.err = gitIn(context.Background(), template.dir, "rev-parse", "HEAD")
}

// fixtureRepo copies the fixture repository, the fixture module in one
// commit, into a new directory and returns the directory and that commit.
func fixtureRepo(t *testing.T) (string, string) {
	t.Helper()
	template.once.Do(func() { buildTemplate(t) })
	if template.err != nil {
		t.Fatal(template.err)
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, repofiles.FS(t, template.dir)); err != nil {
		t.Fatal(err)
	}
	return dir, template.commit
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
	return capabilityprofile.Parse(repofiles.FS(t, "internal/devtools/lab/testselection/testdata/hosting-environments"))
}

// noGH fails every gh call, as gh does without a login.
func noGH(string) selection.GH {
	return func(context.Context, ...string) ([]byte, error) { return nil, errors.New("gh: not logged in") }
}

func selector(t *testing.T, dir string) Selector {
	return Selector{Git: repo.Command, Go: func(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
		return sharedGo(ctx, t, dir, env, args...)
	}, GH: noGH, Catalog: func() (*capabilityprofile.Catalog, error) { return catalog(t) }, Dir: dir}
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
		selection.SelectionArtifact, selection.ArtifactPrefix, merge, selection.BaselinePrefix, merge)
	h.zips[800] = mapsZip(t, merge)
	h.zips[802] = zipOf(t, selection.SelectionFile, []byte(`{"schema":7,"head":"`+merge+`","records":{"coverage":true,"reads":true},"go":{"tests":{"mode":"all"}}}`))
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

// listings holds one go list output per module tree, listed system and
// arguments, so the tests that test selection an identical tree list it once.
var listings sync.Map

// listing is one go list run. Its output names the root that listed it,
// so a kept listing holds rootMark in its place and each caller gets its
// own root back. One that failed, or whose main module lies elsewhere than
// its root, is the lister's alone: an error names the lister's paths.
type listing struct {
	out    []byte
	err    error
	shared bool
}

// rootMark stands for the listed root in a kept listing; no path holds it.
const rootMark = "\x00root\x00"

// sharedGo runs graph.Go once per module tree, system and arguments, and
// answers every later call for the same tree from that run, as go list
// would answer it in the caller's root. graph.Load relates each package's
// directory to the root with filepath.Rel, so the caller's root, cleaned,
// stands where go list spelled the lister's.
func sharedGo(ctx context.Context, t *testing.T, dir string, env []string, args ...string) ([]byte, error) {
	key, err := listingKey(t, dir, env, args)
	if err != nil {
		return nil, err
	}
	mine := sync.OnceValue(func() listing {
		out, err := graph.Go(context.WithoutCancel(ctx), dir, env, args...)
		if err != nil {
			return listing{err: err}
		}
		root := mainModuleDir(out)
		if rel, err := filepath.Rel(dir, root); root == "" || err != nil || rel != "." {
			return listing{out: out}
		}
		return listing{out: bytes.ReplaceAll(out, jsonPath(root), []byte(rootMark)), shared: true}
	})
	got, loaded := listings.LoadOrStore(key, mine)
	l := got.(func() listing)()
	switch {
	case l.shared:
		return bytes.ReplaceAll(l.out, []byte(rootMark), jsonPath(filepath.Clean(dir))), nil
	case !loaded:
		return l.out, l.err
	}
	return graph.Go(ctx, dir, env, args...)
}

// listedModule is the module of one object of go list -json.
type listedModule struct {
	Module *struct {
		Main bool
		Dir  string
	}
}

// mainModuleDir is the main module's directory as go list's output names
// it, or "" when no listed package names it.
func mainModuleDir(out []byte) string {
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p listedModule
		//nolint:musttag // go list names its fields as its Go struct does, which encoding/json matches untagged
		if dec.Decode(&p) != nil {
			return ""
		}
		if p.Module != nil && p.Module.Main {
			return p.Module.Dir
		}
	}
}

// listingKey hashes env, args and the files go list can read in the tree
// at dir: its go.mod, go.sum and go.work, and every file in or below a
// directory that holds a .go file, where a package's sources and embedded
// files are. A file anywhere else, such as a document or a workflow, changes
// no listing, so the trees that differ only there share one.
func listingKey(t *testing.T, dir string, env, args []string) (string, error) {
	var files []string
	packages := map[string]bool{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		files = append(files, rel)
		if strings.HasSuffix(rel, ".go") {
			packages[path.Dir(rel)] = true
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, s := range slices.Concat(env, []string{"--"}, args) {
		fmt.Fprintf(h, "%q\n", s)
	}
	for _, rel := range files {
		if !listable(rel, packages) {
			continue
		}
		raw, err := repofiles.Read(t, filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%q %d\n", rel, len(raw))
		h.Write(raw)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// listable reports whether go list can read rel: a module file at the
// root, or a file in or below a directory of packages.
func listable(rel string, packages map[string]bool) bool {
	switch rel {
	case "go.mod", "go.sum", "go.work":
		return true
	}
	for d := path.Dir(rel); ; d = path.Dir(d) {
		if packages[d] {
			return true
		}
		if d == "." {
			return false
		}
	}
}

// jsonPath is path as go list's JSON spells it, without the quotes.
func jsonPath(path string) []byte {
	raw, _ := json.Marshal(path)
	return raw[1 : len(raw)-1]
}
