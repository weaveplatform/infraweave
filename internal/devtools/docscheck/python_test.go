package docscheck

import (
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/pythonallowlist"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// tracked returns the files git tracks under root, and every directory
// above one, or nil sets when root is no git checkout: then every walked
// file counts.
func tracked(t *testing.T, root string) (files, dirs map[string]bool) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		return nil, nil
	}
	out, err := exec.CommandContext(t.Context(), "git", "-C", root, "ls-files", "-z").Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	files, dirs = map[string]bool{}, map[string]bool{}
	for p := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		files[p] = true
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	return files, dirs
}

// repositoryFiles reads every tracked regular file through repofiles, so
// that Go's test cache sees each listing and file the guard depends on.
// Untracked directories are not entered.
func repositoryFiles(t *testing.T) []pythonallowlist.File {
	t.Helper()
	trackedFiles, trackedDirs := tracked(t, repofiles.Root(t))
	var files []pythonallowlist.File
	err := repofiles.Walk(t, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && (d.Name() == ".git" || trackedDirs != nil && !trackedDirs[p]) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || trackedFiles != nil && !trackedFiles[p] {
			return nil
		}
		content, err := repofiles.Read(t, p)
		if err != nil {
			return err
		}
		files = append(files, pythonallowlist.File{Path: p, Content: content})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// shown keeps a violation's line readable: a diagram export is one line of
// a hundred kilobytes.
func shown(text string) string {
	const limit = 200
	if r := []rune(text); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return text
}

// TestUnitRepositoryKeepsThePythonAllowlist holds every tracked file to
// pythonallowlist's Default allowlist. It reads the whole tree, so it runs
// in make docs-check alone.
func TestUnitRepositoryKeepsThePythonAllowlist(t *testing.T) {
	files := repositoryFiles(t)
	if len(files) == 0 {
		t.Fatal("read no files from the repository")
	}
	violations, unused := pythonallowlist.Scan(files, pythonallowlist.Default())
	for _, v := range violations {
		t.Errorf("%s:%d: %s", v.Path, v.Line, shown(v.Text))
	}
	for _, e := range unused {
		t.Errorf("allowlist entry %s allows nothing; delete it", e.Path)
	}
}
