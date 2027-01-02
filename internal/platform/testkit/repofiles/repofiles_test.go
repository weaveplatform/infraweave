package repofiles

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// module writes a small module with nested packages to a temporary directory.
func module(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":                 "module example.com/m\n",
		"README.md":              "readme",
		"docs/guide.md":          "guide",
		"docs/gen/gen.go":        "package gen",
		"docs/gen/table.txt":     "table",
		"a/b/b.go":               "package b",
		"a/b/testdata/in.txt":    "in",
		"a/b/testdata/x/x.go":    "package x",
		"a/b/data/d.txt":         "d",
		"a/b/_skip/s.go":         "package s",
		"a/b/c/c.go":             "package c",
		"a/b/c/golden.txt":       "golden",
		"a/b/m/go.mod":           "module example.com/n\n",
		"a/b/m/readme.txt":       "nested",
		"a/b/data/deep/more.txt": "more",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// NTFS refreshes a directory's entry in its parent's listing lazily, so
	// after a write into it the listing can hold an older ModTime than Stat
	// and fstest.TestFS reports a mismatch. Setting the times writes both.
	// ref: https://go.dev/issue/42637
	written := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	if err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, written, written)
	}); err != nil {
		t.Fatal(err)
	}
	return root
}

// recorded returns the lines s recorded, as "kind path".
func recorded(t *testing.T, s *session) []string {
	t.Helper()
	if s.out == nil {
		return nil
	}
	raw, err := Read(t, s.out.Name())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var r Record
		if err := json.Unmarshal([]byte(line), &r); err != nil || r.Package != s.pkg {
			t.Fatalf("line %s is not a record of package %s: %v", line, s.pkg, err)
		}
		out = append(out, string(r.Kind)+" "+r.Path)
	}
	return out
}

func newRecording(t *testing.T) (*session, string) {
	t.Helper()
	root := module(t)
	s, err := newSession(filepath.Join(root, "a", "b"), "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Windows cannot remove the recording directory while the recording
	// is open, and this cleanup runs before the TempDir removal.
	t.Cleanup(func() {
		if s.out != nil {
			_ = s.out.Close()
		}
	})
	return s, root
}

func TestUnitReadRecordsOutsideThePackage(t *testing.T) {
	s, root := newRecording(t)
	if s.root != root || s.pkg != "a/b" {
		t.Fatalf("session root %s package %s; want %s and a/b", s.root, s.pkg, root)
	}
	computed := path.Join("docs", strings.ToLower("GUIDE")+".md")
	for _, p := range []string{
		"README.md", computed, computed,
		filepath.Join(root, "docs", "gen", "table.txt"),
		"a/b/c/golden.txt", "a/b/m/readme.txt",
		"a/b/b.go", "a/b/testdata/in.txt", "a/b/testdata/x/x.go", "a/b/data/d.txt", "a/b/_skip/s.go",
		"docs/missing.md",
	} {
		_, _ = s.read(t, p)
	}
	outside := filepath.Join(t.TempDir(), "temp.txt")
	if err := os.WriteFile(outside, []byte("temp"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := s.read(t, outside); err != nil || string(b) != "temp" {
		t.Fatalf("read of %s = %q, %v", outside, b, err)
	}
	if b, err := s.read(t, "../outside.txt"); err == nil {
		t.Fatalf("read above the module = %q; want an error", b)
	}
	f, err := s.open(t, "docs/gen/gen.go")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	got := recorded(t, s)
	want := []string{
		"file README.md", "file docs/guide.md", "file docs/gen/table.txt",
		"file a/b/c/golden.txt", "file a/b/m/readme.txt", "file docs/missing.md", "file docs/gen/gen.go",
	}
	if !slices.Equal(got, want) {
		t.Errorf("recorded\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestUnitReadWithoutRecording(t *testing.T) {
	root := module(t)
	s, err := newSession(filepath.Join(root, "a", "b"), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := s.read(t, "docs/guide.md"); err != nil || string(b) != "guide" {
		t.Fatalf("read = %q, %v", b, err)
	}
	if err := s.walk(t, "docs", func(string, fs.DirEntry, error) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if s.out != nil {
		t.Error("an unrecorded session opened a recording")
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 4 {
		t.Errorf("module root holds %d entries, %v; want the 4 written", len(entries), err)
	}
}

func TestUnitFSRecordsFilesAndListings(t *testing.T) {
	s, root := newRecording(t)
	repo := s.fs(t, ".")
	if err := fstest.TestFS(s.fs(t, "docs"), "guide.md", "gen/gen.go", "gen/table.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.ReadFile(repo, "README.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(repo, "docs/gen"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(repo, "docs/absent.md"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat of a missing file = %v; want fs.ErrNotExist", err)
	}
	if _, err := repo.Open("../escape"); err == nil {
		t.Fatal("opening ../escape succeeded")
	}
	if _, err := fs.ReadFile(repo, "/abs"); err == nil {
		t.Fatal("reading /abs succeeded")
	}
	if _, err := fs.ReadDir(repo, "/abs"); err == nil {
		t.Fatal("listing /abs succeeded")
	}
	if _, err := fs.Stat(repo, "/abs"); err == nil {
		t.Fatal("stat of /abs succeeded")
	}
	if _, err := fs.ReadDir(repo, "."); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.ReadFile(repo, "."); err == nil {
		t.Fatal("reading the root as a file succeeded")
	}
	if _, err := s.read(t, "."); err == nil {
		t.Fatal("reading the root as a file succeeded")
	}
	if _, err := fs.ReadDir(repo, "a/b/testdata"); err != nil {
		t.Fatal(err)
	}
	f, err := repo.Open("a")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	got := recorded(t, s)
	for _, want := range []string{
		"dir docs", "file docs/guide.md", "dir docs/gen", "file docs/gen/table.txt",
		"file README.md", "file docs/absent.md", "dir a",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("recorded %v; want %s among them", got, want)
		}
	}
	if !slices.Contains(got, "dir .") {
		t.Errorf("recorded %v; want the root's listing, dir .", got)
	}
	for _, unwanted := range []string{"file .", "file docs/gen", "dir a/b/testdata", `file docs/gen\gen.go`} {
		if slices.Contains(got, unwanted) {
			t.Errorf("recorded %s", unwanted)
		}
	}
	if s.fs(t, filepath.Dir(root)) == nil {
		t.Fatal("no FS outside the module")
	}
	if outside := s.fs(t, t.TempDir()); fmt.Sprintf("%T", outside) == "*repofiles.recordingFS" {
		t.Error("a directory outside the module records")
	}
}

func TestUnitWalkRecordsTheDirectory(t *testing.T) {
	s, root := newRecording(t)
	var seen []string
	err := s.walk(t, "docs", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			if _, err := s.read(t, p); err != nil {
				return err
			}
		}
		seen = append(seen, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"docs", "docs/gen", "docs/gen/gen.go", "docs/gen/table.txt", "docs/guide.md"}; !slices.Equal(seen, want) {
		t.Errorf("walk saw %v; want %v", seen, want)
	}
	var abs []string
	if err := s.walk(t, filepath.Join(root, "docs", "gen"), func(p string, _ fs.DirEntry, _ error) error {
		abs = append(abs, p)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(abs) != 3 || abs[0] != filepath.Join(root, "docs", "gen") {
		t.Errorf("walk of an absolute directory saw %v", abs)
	}
	got := recorded(t, s)
	if got[0] != "dir docs" || !slices.Contains(got, "dir docs/gen") || !slices.Contains(got, "file docs/guide.md") {
		t.Errorf("recorded %v", got)
	}
}

func TestUnitWalkOfTheRootRecordsItsListingAndTopLevelDirectories(t *testing.T) {
	s, _ := newRecording(t)
	if err := s.walk(t, ".", func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "a" {
			return fs.SkipDir
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got := recorded(t, s)
	if want := []string{"dir .", "dir a", "dir docs"}; !slices.Equal(got, want) {
		t.Errorf("recorded %v; want %v", got, want)
	}
}

func TestUnitSessionNeedsAModuleAndAnAbsoluteRecording(t *testing.T) {
	if _, err := newSession(t.TempDir(), "", ""); !errors.Is(err, errNoModule) {
		t.Errorf("session outside a module: %v; want errNoModule", err)
	}
	if _, err := newSession(module(t), "", "relative"); err == nil || !strings.Contains(err.Error(), EnvVar) {
		t.Errorf("relative recording directory: %v; want an error naming %s", err, EnvVar)
	}
	root := module(t)
	s, err := newSession(root, "", "")
	if err != nil || s.pkg != "." {
		t.Fatalf("session at the module root: package %q, %v", s.pkg, err)
	}
	if !s.own("README.md", KindFile) || !s.own("docs/guide.md", KindFile) {
		t.Error("the root package does not own its own directory's files")
	}
	if s.own("docs/gen/table.txt", KindFile) || s.own("a/b/data/d.txt", KindFile) {
		t.Error("the root package owns another package's file")
	}
	if !s.own(".", KindDir) {
		t.Error("the root package does not own the root's listing")
	}
}

// failing records the errors a test reports.
type failing struct {
	testing.TB
	errs []string
}

func (f *failing) Helper()                        {}
func (f *failing) Errorf(format string, a ...any) { f.errs = append(f.errs, fmt.Sprintf(format, a...)) }

func TestUnitRecordingFailureFailsTheTest(t *testing.T) {
	root := module(t)
	s, err := newSession(filepath.Join(root, "a", "b"), "", filepath.Join(t.TempDir(), "missing"))
	if err != nil {
		t.Fatal(err)
	}
	tb := &failing{TB: t}
	if b, err := s.read(tb, "README.md"); err != nil || string(b) != "readme" {
		t.Fatalf("read = %q, %v", b, err)
	}
	if len(tb.errs) != 1 || !strings.Contains(tb.errs[0], "recording reads") {
		t.Errorf("errors %v; want one about recording", tb.errs)
	}

	s, _ = newRecording(t)
	_, _ = s.read(t, "README.md")
	_ = s.out.Close()
	tb = &failing{TB: t}
	_, _ = s.read(tb, "docs/guide.md")
	if len(tb.errs) != 1 {
		t.Errorf("errors %v; want one about the closed recording", tb.errs)
	}
}

func TestUnitPublicReaders(t *testing.T) {
	root := Root(t)
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("Root %s holds no go.mod: %v", root, err)
	}
	want, err := Read(t, "internal/platform/testkit/repofiles/testdata/reads.json")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Open(t, filepath.Join(root, "internal", "platform", "testkit", "repofiles", "testdata", "reads.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() != int64(len(want)) {
		t.Fatalf("Open's file is %v bytes, %v; want %d", info, err, len(want))
	}
	if got, err := fs.ReadFile(FS(t, "internal/platform/testkit/repofiles"), "testdata/reads.json"); err != nil || string(got) != string(want) {
		t.Fatalf("FS read %d bytes, %v", len(got), err)
	}
	var walked int
	if err := Walk(t, "internal/platform/testkit/repofiles/testdata", func(string, fs.DirEntry, error) error {
		walked++
		return nil
	}); err != nil || walked < 2 {
		t.Fatalf("Walk saw %d entries, %v", walked, err)
	}
}

func TestUnitTheRootIsTheStartingDirectoryLessThePackagesPath(t *testing.T) {
	for _, c := range []struct {
		path, main, want string
	}{
		{"example.com/m/a/b.test", "example.com/m", "a/b"},
		{"example.com/m.test", "example.com/m", "."},
		{"command-line-arguments.test", "", ""},
		{"example.com/mx/a.test", "example.com/m", ""},
		{"example.com/m/a", "example.com/m", ""},
	} {
		info := &debug.BuildInfo{Path: c.path, Main: debug.Module{Path: c.main}}
		if got := binaryPackage(info); got != c.want {
			t.Errorf("binaryPackage(%s of %s) = %q; want %q", c.path, c.main, got, c.want)
		}
	}
	if got := binaryPackage(nil); got != "" {
		t.Errorf("binaryPackage without build information = %q", got)
	}

	// No go.mod anywhere: the root comes from the path alone.
	base := t.TempDir()
	s, err := newSession(filepath.Join(base, "a", "b"), "a/b", "")
	if err != nil || s.root != base || s.pkg != "a/b" {
		t.Fatalf("session of a/b in %s: root %q, package %q, %v", base, s.root, s.pkg, err)
	}
	if root, ok := rootAbove(base, "."); !ok || root != base {
		t.Errorf("rootAbove of the root package = %q, %v", root, ok)
	}
	for _, below := range []string{"", "x/b", strings.Repeat("a/", 64) + "b"} {
		if root, ok := rootAbove(filepath.Join(base, "a", "b"), below); ok {
			t.Errorf("rootAbove(%q) = %q; want no root", below, root)
		}
	}

	// A path the directory does not end in falls back to the nearest go.mod.
	root := module(t)
	s, err = newSession(filepath.Join(root, "a", "b"), "x/y", "")
	if err != nil || s.root != root || s.pkg != "a/b" {
		t.Fatalf("session with another package's path: root %q, package %q, %v", s.root, s.pkg, err)
	}
}

// helperVar makes TestUnitHelperProcess read one file through repofiles.
const helperVar = "REPOFILES_HELPER"

// TestUnitHelperProcess is not a test: TestUnitGoKeysAReadOnTheFileAndNotOnGoMod
// runs this binary to read one file and keep Go's test log of it.
func TestUnitHelperProcess(t *testing.T) {
	if os.Getenv(helperVar) != "read" {
		return
	}
	if _, err := Read(t, "internal/platform/testkit/repofiles/testdata/reads.json"); err != nil {
		t.Fatal(err)
	}
}

// Go's test cache reruns a test when a file its test log names changes, and
// keys a stat on the file's size and time: the log of a read through
// repofiles names the file read, so a change to it reruns the test, and
// names no go.mod, so a dependency change alone does not.
func TestUnitGoKeysAReadOnTheFileAndNotOnGoMod(t *testing.T) {
	log := filepath.Join(t.TempDir(), "testlog.txt")
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestUnitHelperProcess$", "-test.testlogfile="+log)
	cmd.Dir = startDir
	cmd.Env = append(os.Environ(), helperVar+"=read", EnvVar+"=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("helper: %v\n%s", err, out)
	}
	raw, err := Read(t, log)
	if err != nil {
		t.Fatal(err)
	}
	root := Root(t)
	read := filepath.Join(root, "internal", "platform", "testkit", "repofiles", "testdata", "reads.json")
	opened := false
	for line := range strings.SplitSeq(string(raw), "\n") {
		op, name, _ := strings.Cut(line, " ")
		if op != "open" && op != "stat" {
			continue
		}
		if !filepath.IsAbs(name) {
			name = filepath.Join(startDir, name)
		}
		if filepath.Base(name) == "go.mod" {
			t.Errorf("the test log holds %q", line)
		}
		opened = opened || (op == "open" && name == read)
	}
	if !opened {
		t.Errorf("the test log does not open %s:\n%s", read, raw)
	}
}
