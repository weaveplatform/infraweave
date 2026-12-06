package mtimes_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/mtimes"
)

// commit is one commit of a git log as Set reads it: a NUL, the time, and
// for a commit that changed files a newline before its NUL-ended paths.
func commit(secs string, paths ...string) string {
	if len(paths) == 0 {
		return "\x00" + secs + "\x00"
	}
	return "\x00" + secs + "\x00\n" + strings.Join(paths, "\x00") + "\x00"
}

func TestUnitParseKeepsTheNewestCommitOfEachPath(t *testing.T) {
	history := commit("2000", "dir/sub/c.txt", "link") + commit("1500") + commit("1000", "a.txt", "dir/sub/c.txt")
	got, err := mtimes.Parse(history)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{"dir/sub/c.txt": 2000, "link": 2000, "a.txt": 1000}
	if len(got) != len(want) {
		t.Errorf("Parse = %v", got)
	}
	for p, secs := range want {
		if got[p].Unix() != secs {
			t.Errorf("%s at %v, want %d", p, got[p], secs)
		}
	}
	if got, err := mtimes.Parse(""); err != nil || len(got) != 0 {
		t.Errorf("an empty history = %v, %v", got, err)
	}
}

func TestUnitParseRefusesWhatIsNoCommitTime(t *testing.T) {
	for name, history := range map[string]string{
		"a time that is no number": "\x00yesterday\x00\na.txt\x00",
		"a path before any time":   "a.txt\x00",
	} {
		if _, err := mtimes.Parse(history); !errors.Is(err, mtimes.ErrMtimes) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// fakeGit answers Set's queries, with dirty.txt alone differing from HEAD,
// and fails the one named fail.
func fakeGit(shallow, files, history, fail string) mtimes.Git {
	return func(_ context.Context, args ...string) (string, error) {
		if args[0] == fail {
			return "", errors.New("exit status 128")
		}
		switch args[0] {
		case "rev-parse":
			return shallow + "\n", nil
		case "ls-files":
			return files, nil
		case "diff":
			return "dirty.txt\x00", nil
		default:
			return history, nil
		}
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

func modified(t *testing.T, root, name string) int64 {
	t.Helper()
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime().Unix()
}

func TestUnitSetStampsTrackedFilesWithTheirCommitsTimesAndDirectoriesWithOne(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.txt", "dir/b.txt", "dir/sub/c.txt", "dirty.txt", "staged.txt", "untracked.txt", ".git/HEAD", "cover/unit.out"} {
		put(t, root, name)
	}
	before := modified(t, root, "staged.txt")
	dirty := modified(t, root, "dirty.txt")
	tracked := []string{"a.txt", "dir/b.txt", "dir/sub/c.txt", "dirty.txt", "missing.txt", "staged.txt"}
	// A symbolic link to a.txt, listed after it and changed later, keeps
	// a.txt at its own commit's time: Set never follows a link.
	links := runtime.GOOS != "windows" && os.Symlink("a.txt", filepath.Join(root, "link")) == nil
	if links {
		tracked = append(tracked, "link")
	}
	history := commit("2000", "dir/sub/c.txt", "link") + commit("1500") +
		commit("1000", "a.txt", "dir/b.txt", "dir/sub/c.txt", "dirty.txt", "missing.txt")
	r, err := mtimes.Set(t.Context(), fakeGit("false", strings.Join(tracked, "\x00")+"\x00", history, ""), root)
	if err != nil {
		t.Fatal(err)
	}
	if r != (mtimes.Result{Files: 3, Dirs: 5}) {
		t.Errorf("Set = %+v, want 3 files and 5 directories", r)
	}
	dir := mtimes.DirTime.Unix()
	for name, secs := range map[string]int64{
		"a.txt": 1000, "dir/b.txt": 1000, "dir/sub/c.txt": 2000, "dir/sub": dir, "dir": dir, ".": dir, ".git": dir, "cover": dir,
	} {
		if got := modified(t, root, name); got != secs {
			t.Errorf("%s at %d, want %d", name, got, secs)
		}
	}
	if got := modified(t, root, "staged.txt"); got != before {
		t.Errorf("staged.txt, which no commit changed, moved from %d to %d", before, got)
	}
	if got := modified(t, root, "dirty.txt"); got != dirty {
		t.Errorf("dirty.txt, which differs from HEAD, moved from %d to %d", dirty, got)
	}
}

func TestUnitSetRefusesAShallowRepository(t *testing.T) {
	_, err := mtimes.Set(t.Context(), fakeGit("true", "", "", ""), t.TempDir())
	if !errors.Is(err, mtimes.ErrMtimes) || !strings.Contains(err.Error(), "fetch-depth: 0") {
		t.Errorf("Set in a shallow repository: %v", err)
	}
}

func TestUnitSetFailsWhenGitOrTheTreeFails(t *testing.T) {
	for _, query := range []string{"rev-parse", "ls-files", "diff", "log"} {
		if _, err := mtimes.Set(t.Context(), fakeGit("false", "", "", query), t.TempDir()); !errors.Is(err, mtimes.ErrMtimes) {
			t.Errorf("git %s failing: %v", query, err)
		}
	}
	if _, err := mtimes.Set(t.Context(), fakeGit("false", "a.txt\x00", "a.txt\x00", ""), t.TempDir()); !errors.Is(err, mtimes.ErrMtimes) {
		t.Errorf("a history that is no log: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	// A path below a regular file is neither missing nor stat-able.
	root := t.TempDir()
	put(t, root, "a.txt")
	if _, err := mtimes.Set(t.Context(), fakeGit("false", "a.txt/b\x00", commit("1000", "a.txt/b"), ""), root); !errors.Is(err, mtimes.ErrMtimes) {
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
	out, err := run(t, nil, fakeGit("false", "a.txt\x00", commit("1000", "a.txt"), ""), at)
	if err != nil || out != "mtimes: set 1 files to their last commit's time and 1 directories to 2000-01-01\n" {
		t.Errorf("mtimes = %q, %v", out, err)
	}
	if got := modified(t, root, "a.txt"); got != time.Unix(1000, 0).Unix() {
		t.Errorf("a.txt at %d", got)
	}
	errConfig := errors.New("config: unknown key")
	if _, err := run(t, errConfig, fakeGit("false", "", "", ""), at); !errors.Is(err, errConfig) {
		t.Errorf("a config that does not load: %v", err)
	}
	errRoot := errors.New("no go.mod")
	if _, err := run(t, nil, fakeGit("false", "", "", ""), func() (string, error) { return "", errRoot }); !errors.Is(err, errRoot) {
		t.Errorf("outside the repository: %v", err)
	}
	if _, err := run(t, nil, fakeGit("true", "", "", ""), at); !errors.Is(err, mtimes.ErrMtimes) {
		t.Errorf("a shallow repository: %v", err)
	}
}

func TestUnitStampRootStampsTheRootAndTheDirectoriesDirectlyInIt(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{".git", "cover/unit/coverage.out", "bin/infraweave", "README.md"} {
		put(t, root, name)
	}
	unchanged := map[string]int64{}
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
		if got := modified(t, root, name); got != mtimes.DirTime.Unix() {
			t.Errorf("%s at %d, want %d", name, got, mtimes.DirTime.Unix())
		}
	}
	for name, before := range unchanged {
		if got := modified(t, root, name); got != before {
			t.Errorf("%s moved from %d to %d", name, before, got)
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
