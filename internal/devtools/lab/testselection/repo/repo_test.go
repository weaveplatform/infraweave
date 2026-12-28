package repo

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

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

// repository makes a repository with one commit of a few files.
func repository(t *testing.T) (*Repo, string) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		".gitignore": "ignored.txt\nbuild/\n", "edit.txt": "a\n", "delete.txt": "b\n", "rename.txt": "c\n", "sub/keep.txt": "d\n",
	} {
		write(t, dir, name, content)
	}
	git(t, dir, "init", "-q")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "base")
	r, err := Open(context.Background(), Command, filepath.Join(dir, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	return r, git(t, dir, "rev-parse", "HEAD")
}

// The working tree's change is every edit, deletion, both sides of a
// rename, and every untracked file git does not ignore, staged or not.
func TestUnitChangedInTheWorkingTree(t *testing.T) {
	ctx := context.Background()
	r, base := repository(t)
	write(t, r.Root, "edit.txt", "a2\n")
	write(t, r.Root, "sub/keep.txt", "d2\n")
	write(t, r.Root, "untracked.txt", "u\n")
	if err := os.Remove(filepath.Join(r.Root, "delete.txt")); err != nil {
		t.Fatal(err)
	}
	git(t, r.Root, "mv", "rename.txt", "renamed.txt")
	write(t, r.Root, "staged.txt", "s\n")
	git(t, r.Root, "add", "staged.txt")
	write(t, r.Root, "untracked dir/new file.txt", "u\n")
	write(t, r.Root, "ignored.txt", "i\n")
	write(t, r.Root, "build/out.bin", "o\n")
	got, err := r.Changed(ctx, base, "")
	want := &Change{
		Paths: []string{"delete.txt", "edit.txt", "rename.txt", "renamed.txt", "staged.txt", "sub/keep.txt", "untracked dir/new file.txt", "untracked.txt"},
		Root:  []string{"delete.txt", "rename.txt", "renamed.txt", "staged.txt", "untracked.txt"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Changed = %+v, %v; want %+v", got, err, want)
	}
	git(t, r.Root, "add", "-A")
	git(t, r.Root, "commit", "-q", "-m", "next")
	head, err := r.Resolve(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.Changed(ctx, base, head); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Changed to the commit = %+v, %v; want %+v", got, err, want)
	}
	if got, err := r.Changed(ctx, head, ""); err != nil || len(got.Paths) != 0 || len(got.Root) != 0 {
		t.Errorf("a clean working tree changed %+v, %v", got, err)
	}
	if parents, err := r.FirstParents(ctx, head, 50); err != nil || !slices.Equal(parents, []string{head, base}) {
		t.Errorf("FirstParents = %v, %v", parents, err)
	}
	if parents, err := r.FirstParents(ctx, head, 0); err != nil || !slices.Equal(parents, []string{head}) {
		t.Errorf("FirstParents within 0 = %v, %v", parents, err)
	}
}

func TestUnitRevisions(t *testing.T) {
	ctx := context.Background()
	r, base := repository(t)
	if got, err := r.Resolve(ctx, "main"); err != nil || got != base {
		t.Errorf("Resolve(main) = %s, %v", got, err)
	}
	for _, rev := range []string{"no-such-branch", strings.Repeat("0", 40), "--all"} {
		if _, err := r.Resolve(ctx, rev); !errors.Is(err, ErrRevision) {
			t.Errorf("Resolve(%s): %v", rev, err)
		}
	}
	git(t, r.Root, "checkout", "-q", "-b", "topic")
	write(t, r.Root, "topic.txt", "t\n")
	git(t, r.Root, "add", "-A")
	git(t, r.Root, "commit", "-q", "-m", "topic")
	if got, err := r.MergeBase(ctx, "HEAD", "main"); err != nil || got != base {
		t.Errorf("MergeBase = %s, %v", got, err)
	}
	if _, err := r.MergeBase(ctx, "HEAD", "origin/main"); !errors.Is(err, ErrRevision) {
		t.Errorf("a merge-base with a missing branch: %v", err)
	}
	if _, err := r.Changed(ctx, "no-such-base", ""); err == nil {
		t.Error("a diff from an unresolvable base passed")
	}
	if _, err := r.FirstParents(ctx, "no-such-rev", 5); err == nil {
		t.Error("the ancestors of an unresolvable revision")
	}
	if _, err := Open(ctx, Command, t.TempDir()); err == nil {
		t.Error("a directory outside a repository opened")
	}
}

// Without a repository to list untracked files from, Changed fails rather
// than select tests for a partial change.
func TestUnitChangedFailsWithoutUntrackedFiles(t *testing.T) {
	r := &Repo{Root: ".", git: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if slices.Contains(args, "ls-files") {
			return nil, errors.New("ls-files")
		}
		return []byte("M\x00a\x00"), nil
	}}
	if _, err := r.Changed(context.Background(), "base", ""); err == nil {
		t.Error("a failed ls-files passed")
	}
}

func TestUnitChangedRefusesAStatusWithoutAPath(t *testing.T) {
	r := &Repo{Root: ".", git: func(context.Context, string, ...string) ([]byte, error) {
		return []byte("M\x00a\x00D\x00"), nil
	}}
	if _, err := r.Changed(context.Background(), "base", "head"); err == nil {
		t.Error("a status without a path passed")
	}
}

// Describe names a commit's date and subject, a subject with spaces and an
// empty one included, and fails for a revision that does not exist.
func TestUnitDescribe(t *testing.T) {
	ctx := context.Background()
	r, base := repository(t)
	date, subject, err := r.Describe(ctx, base)
	if err != nil || subject != "base" || len(date) != len("2006-01-02") {
		t.Errorf("Describe = %q, %q, %v", date, subject, err)
	}
	git(t, r.Root, "commit", "-q", "--allow-empty", "--allow-empty-message", "-m", "")
	if _, subject, err := r.Describe(ctx, "HEAD"); err != nil || subject != "" {
		t.Errorf("Describe of an empty subject = %q, %v", subject, err)
	}
	git(t, r.Root, "commit", "-q", "--allow-empty", "-m", "feat(x): two words")
	if _, subject, err := r.Describe(ctx, "HEAD"); err != nil || subject != "feat(x): two words" {
		t.Errorf("Describe of a spaced subject = %q, %v", subject, err)
	}
	if _, _, err := r.Describe(ctx, "no-such-rev"); err == nil {
		t.Error("Describe of a missing revision passed")
	}
}

// Show reads a file as the commit holds it, whatever the working tree
// holds, and tells a path the commit lacks from a revision that fails.
func TestUnitShowReadsAFileOfACommit(t *testing.T) {
	r, base := repository(t)
	write(t, r.Root, "edit.txt", "changed\n")
	got, err := r.Show(context.Background(), base, "edit.txt")
	if err != nil || string(got) != "a\n" {
		t.Errorf("Show(edit.txt) = %q, %v", got, err)
	}
	if got, err := r.Show(context.Background(), base, "sub/keep.txt"); err != nil || string(got) != "d\n" {
		t.Errorf("Show(sub/keep.txt) = %q, %v", got, err)
	}
	if _, err := r.Show(context.Background(), base, "missing.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Show(missing.txt) = %v; want fs.ErrNotExist", err)
	}
	if _, err := r.Show(context.Background(), base, "sub"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Show(sub) = %v; want a failure that is not fs.ErrNotExist", err)
	}
	if _, err := r.Show(context.Background(), "no-such-commit", "edit.txt"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Show of an unknown commit = %v", err)
	}
}

func TestUnitAncestryListsEachCommitBeforeItsParents(t *testing.T) {
	r, base := repository(t)
	commit := func(name string) string {
		write(t, r.Root, name, name)
		git(t, r.Root, "add", "-A")
		git(t, r.Root, "commit", "-q", "-m", name)
		return git(t, r.Root, "rev-parse", "HEAD")
	}
	git(t, r.Root, "checkout", "-q", "-b", "topic")
	topic := commit("topic.txt")
	git(t, r.Root, "checkout", "-q", "main")
	trunk := commit("trunk.txt")
	git(t, r.Root, "merge", "-q", "--no-ff", "-m", "merge", "topic")
	merge := git(t, r.Root, "rev-parse", "HEAD")
	git(t, r.Root, "checkout", "-q", "-b", "other", base)
	commit("other.txt")
	git(t, r.Root, "checkout", "-q", "main")

	got, err := r.Ancestry(t.Context())
	if err != nil || len(got) != 4 || got[0] != merge || got[3] != base || !slices.Contains(got, topic) || !slices.Contains(got, trunk) {
		t.Errorf("Ancestry = %v, %v; want %s, then %s and %s, then %s", got, err, merge, topic, trunk, base)
	}

	shallow := filepath.Join(t.TempDir(), "shallow")
	git(t, r.Root, "clone", "-q", "--depth=1", "file:///"+strings.TrimPrefix(filepath.ToSlash(r.Root), "/"), shallow)
	s, err := Open(t.Context(), Command, shallow)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Ancestry(t.Context()); !errors.Is(err, ErrRevision) {
		t.Errorf("Ancestry of a shallow clone = %v, %v; want ErrRevision", got, err)
	}

	for _, fails := range []string{"rev-parse", "rev-list"} {
		broken := &Repo{Root: ".", git: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if args[0] == fails {
				return nil, errors.New(fails)
			}
			return []byte("false\n"), nil
		}}
		if _, err := broken.Ancestry(t.Context()); err == nil {
			t.Errorf("a failing %s passed", fails)
		}
	}
}
