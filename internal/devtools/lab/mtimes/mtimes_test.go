package mtimes_test

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/mtimes"
)

// Object IDs of three contents, and the time each maps to.
const (
	objectA = "9c1baf16710caf42520c8fd7d7a7cc26bca5adcd"
	objectB = "65f643e397a8a3b335870c6035918d730270894e"
	objectC = "5955285c1571b3602de82ec91f6d2de255ebc7c6"
)

// entry is one file of a git ls-tree -r -z as Set reads it.
func entry(object, file string) string {
	return "100644 blob " + object + "\t" + file + "\x00"
}

func contentTime(t *testing.T, object string) time.Time {
	t.Helper()
	when, err := mtimes.ContentTime(object)
	if err != nil {
		t.Fatal(err)
	}
	return when
}

func TestUnitContentTimeIsAPastTickOfTheObjectAlone(t *testing.T) {
	a := contentTime(t, objectA)
	if again := contentTime(t, objectA); !again.Equal(a) {
		t.Errorf("one object maps to %v and %v", a, again)
	}
	if b := contentTime(t, objectB); b.Equal(a) {
		t.Errorf("two objects share %v", a)
	}
	// A SHA-256 repository's IDs are longer; the first 60 bits decide.
	if long := contentTime(t, objectA+"0123456789abcdef0123456789ab"); !long.Equal(a) {
		t.Errorf("a longer ID of the same prefix maps to %v, want %v", long, a)
	}
	for _, object := range []string{objectA, objectB, objectC, "0000000000000000", "ffffffffffffffff"} {
		when := contentTime(t, object)
		if when.Before(mtimes.Epoch) || !when.Before(mtimes.DirTime) || when.Sub(mtimes.Epoch)%(100*time.Nanosecond) != 0 {
			t.Errorf("%s maps to %v, outside [Epoch, DirTime) or off a 100ns tick", object, when)
		}
	}
	for _, object := range []string{"", "9c1baf16", "not-hexadecimal!"} {
		if _, err := mtimes.ContentTime(object); !errors.Is(err, mtimes.ErrMtimes) {
			t.Errorf("ContentTime(%q): %v", object, err)
		}
	}
}

func TestUnitParseTreeKeepsEachBlobsObject(t *testing.T) {
	tree := entry(objectA, "a.txt") + entry(objectB, "dir/b c.txt") +
		"160000 commit " + objectC + "\tvendor/sub\x00" + "120000 blob " + objectC + "\tlink\x00"
	got, err := mtimes.ParseTree(tree)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"a.txt": objectA, "dir/b c.txt": objectB, "link": objectC}
	if !maps.Equal(got, want) {
		t.Errorf("ParseTree = %v, want %v: a submodule's commit is no file", got, want)
	}
	if got, err := mtimes.ParseTree(""); err != nil || len(got) != 0 {
		t.Errorf("an empty tree = %v, %v", got, err)
	}
	for name, tree := range map[string]string{
		"an entry without its path":   "100644 blob " + objectA + "\x00",
		"an entry with an empty path": "100644 blob " + objectA + "\t\x00",
		"an entry of two fields":      "100644 " + objectA + "\ta.txt\x00",
	} {
		if _, err := mtimes.ParseTree(tree); !errors.Is(err, mtimes.ErrMtimes) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// fakeGit answers Set's queries with tree, with dirty.txt alone differing
// from HEAD, and fails the one named fail.
func fakeGit(tree, fail string) mtimes.Git {
	return func(_ context.Context, args ...string) (string, error) {
		if args[0] == fail {
			return "", errors.New("exit status 128")
		}
		if args[0] == "diff" {
			return "dirty.txt\x00", nil
		}
		return tree, nil
	}
}

func put(t *testing.T, root, name string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(name), 0o600); err != nil {
		t.Fatal(err)
	}
}

func modified(t *testing.T, root, name string) time.Time {
	t.Helper()
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}

func TestUnitSetStampsTrackedFilesWithTheirContentsTimesAndDirectoriesWithOne(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.txt", "dir/b.txt", "dir/sub/c.txt", "dirty.txt", "staged.txt", "untracked.txt", ".git/HEAD", "cover/unit.out"} {
		put(t, root, name)
	}
	before := modified(t, root, "staged.txt")
	dirty := modified(t, root, "dirty.txt")
	tree := entry(objectA, "a.txt") + entry(objectB, "dir/b.txt") + entry(objectA, "dir/sub/c.txt") +
		entry(objectC, "dirty.txt") + entry(objectC, "missing.txt")
	// A symbolic link to a.txt keeps a.txt at its own content's time: Set
	// never follows a link.
	if runtime.GOOS != "windows" && os.Symlink("a.txt", filepath.Join(root, "link")) == nil {
		tree += "120000 blob " + objectC + "\tlink\x00"
	}
	r, err := mtimes.Set(t.Context(), fakeGit(tree, ""), root)
	if err != nil {
		t.Fatal(err)
	}
	if r != (mtimes.Result{Files: 3, Dirs: 5}) {
		t.Errorf("Set = %+v, want 3 files and 5 directories", r)
	}
	for name, want := range map[string]time.Time{
		"a.txt": contentTime(t, objectA), "dir/b.txt": contentTime(t, objectB), "dir/sub/c.txt": contentTime(t, objectA),
		"dir/sub": mtimes.DirTime, "dir": mtimes.DirTime, ".": mtimes.DirTime, ".git": mtimes.DirTime, "cover": mtimes.DirTime,
	} {
		if got := modified(t, root, name); !got.Equal(want) {
			t.Errorf("%s at %v, want %v", name, got, want)
		}
	}
	if got := modified(t, root, "staged.txt"); !got.Equal(before) {
		t.Errorf("staged.txt, which HEAD does not hold, moved from %v to %v", before, got)
	}
	if got := modified(t, root, "dirty.txt"); !got.Equal(dirty) {
		t.Errorf("dirty.txt, which differs from HEAD, moved from %v to %v", dirty, got)
	}
}

// A squash merge commits a pull request's content anew, under another
// commit and at another time; the stamps follow the content alone.
func TestUnitSetGivesTheSameContentTheSameTimeInEveryCheckout(t *testing.T) {
	tree := entry(objectA, "a.txt") + entry(objectB, "dir/b.txt")
	stamp := func() []time.Time {
		root := t.TempDir()
		put(t, root, "a.txt")
		put(t, root, "dir/b.txt")
		if _, err := mtimes.Set(t.Context(), fakeGit(tree, ""), root); err != nil {
			t.Fatal(err)
		}
		return []time.Time{modified(t, root, "a.txt"), modified(t, root, "dir/b.txt")}
	}
	pullRequest, merged := stamp(), stamp()
	if !slices.EqualFunc(pullRequest, merged, time.Time.Equal) {
		t.Errorf("one tree stamped %v in one checkout and %v in another", pullRequest, merged)
	}
}

func TestUnitSetFailsWhenGitOrTheTreeFails(t *testing.T) {
	for _, query := range []string{"ls-tree", "diff"} {
		if _, err := mtimes.Set(t.Context(), fakeGit("", query), t.TempDir()); !errors.Is(err, mtimes.ErrMtimes) {
			t.Errorf("git %s failing: %v", query, err)
		}
	}
	if _, err := mtimes.Set(t.Context(), fakeGit("a.txt\x00", ""), t.TempDir()); !errors.Is(err, mtimes.ErrMtimes) {
		t.Errorf("a tree that is no ls-tree: %v", err)
	}
	root := t.TempDir()
	put(t, root, "a.txt")
	if _, err := mtimes.Set(t.Context(), fakeGit(entry("not-an-object-id", "a.txt"), ""), root); !errors.Is(err, mtimes.ErrMtimes) {
		t.Errorf("a tree entry whose object is no ID: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	// A path below a regular file is neither missing nor stat-able.
	if _, err := mtimes.Set(t.Context(), fakeGit(entry(objectA, "a.txt/b"), ""), root); !errors.Is(err, mtimes.ErrMtimes) {
		t.Errorf("a path below a file: %v", err)
	}
}

// run runs mtimes with check, the fake git and root.
func run(t *testing.T, check error, git mtimes.Git, root func() (string, error)) (string, error) {
	t.Helper()
	cmd := mtimes.NewCommand(func(*cobra.Command) error { return check }, mtimes.Tools{Git: git, Root: root})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(nil)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestUnitMtimesPrintsWhatItSet(t *testing.T) {
	root := t.TempDir()
	put(t, root, "a.txt")
	at := func() (string, error) { return root, nil }
	out, err := run(t, nil, fakeGit(entry(objectA, "a.txt"), ""), at)
	if err != nil || out != "mtimes: set 1 files to their content's time and 1 directories to 2000-01-01\n" {
		t.Errorf("mtimes = %q, %v", out, err)
	}
	if got := modified(t, root, "a.txt"); !got.Equal(contentTime(t, objectA)) {
		t.Errorf("a.txt at %v", got)
	}
	errConfig := errors.New("config: unknown key")
	if _, err := run(t, errConfig, fakeGit("", ""), at); !errors.Is(err, errConfig) {
		t.Errorf("a config that does not load: %v", err)
	}
	errRoot := errors.New("no go.mod")
	if _, err := run(t, nil, fakeGit("", ""), func() (string, error) { return "", errRoot }); !errors.Is(err, errRoot) {
		t.Errorf("outside the repository: %v", err)
	}
	if _, err := run(t, nil, fakeGit("", "ls-tree"), at); !errors.Is(err, mtimes.ErrMtimes) {
		t.Errorf("git failing: %v", err)
	}
}

func TestUnitStampRootStampsTheRootAndTheDirectoriesDirectlyInIt(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{".git", "cover/unit/coverage.out", "bin/infraweave", "README.md"} {
		put(t, root, name)
	}
	unchanged := map[string]time.Time{}
	for _, name := range []string{".git", "cover/unit", "README.md"} {
		unchanged[name] = modified(t, root, name)
	}
	// A symbolic link to a directory is an entry that is no directory;
	// stamping it would stamp what it points to.
	linked := filepath.Join(root, "linked")
	var link os.FileInfo
	if runtime.GOOS != "windows" && os.Symlink("README.md", linked) == nil {
		var err error
		if link, err = os.Lstat(linked); err != nil {
			t.Fatal(err)
		}
	}
	stamped, err := mtimes.StampRoot(root)
	if err != nil || !slices.Equal(stamped, []string{".", "bin", "cover"}) {
		t.Errorf("StampRoot = %v, %v; want ., bin and cover: a worktree's .git file is no directory", stamped, err)
	}
	for _, name := range stamped {
		if got := modified(t, root, name); !got.Equal(mtimes.DirTime) {
			t.Errorf("%s at %v, want %v", name, got, mtimes.DirTime)
		}
	}
	for name, before := range unchanged {
		if got := modified(t, root, name); !got.Equal(before) {
			t.Errorf("%s moved from %v to %v", name, before, got)
		}
	}
	if link != nil {
		if after, err := os.Lstat(linked); err != nil || !after.ModTime().Equal(link.ModTime()) {
			t.Errorf("the link moved: %v", err)
		}
	}
	if _, err := mtimes.StampRoot(filepath.Join(root, "missing")); !errors.Is(err, mtimes.ErrMtimes) {
		t.Errorf("a missing root: %v", err)
	}
}
