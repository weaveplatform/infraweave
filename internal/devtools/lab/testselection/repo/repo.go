package repo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

// ErrRevision is returned for a revision that does not name a commit.
var ErrRevision = errors.New("revision")

// Git runs git with args in dir and returns its standard output.
type Git func(ctx context.Context, dir string, args ...string) ([]byte, error)

// Repo is the git repository whose change is selected.
type Repo struct {
	// Root is the top of the working tree.
	Root string
	git  Git
}

// Open returns the repository whose working tree holds dir.
func Open(ctx context.Context, git Git, dir string) (*Repo, error) {
	out, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("find the repository: %w", err)
	}
	return &Repo{Root: strings.TrimSpace(string(out)), git: git}, nil
}

func (r *Repo) run(ctx context.Context, args ...string) ([]byte, error) {
	return r.git(ctx, r.Root, args...)
}

// Resolve returns the commit hash rev names, or ErrRevision.
func (r *Repo) Resolve(ctx context.Context, rev string) (string, error) {
	out, err := r.run(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("%w %q does not resolve to a commit", ErrRevision, rev)
	}
	return strings.TrimSpace(string(out)), nil
}

// MergeBase returns the best common ancestor of a and b, or ErrRevision.
func (r *Repo) MergeBase(ctx context.Context, a, b string) (string, error) {
	out, err := r.run(ctx, "merge-base", "--end-of-options", a, b)
	if err != nil {
		return "", fmt.Errorf("%w: %s and %s have no merge-base", ErrRevision, a, b)
	}
	return strings.TrimSpace(string(out)), nil
}

var errUnpaired = errors.New("diff output is not status and path pairs")

// Change is what differs between two trees.
type Change struct {
	// Paths are every changed path, relative to Root.
	Paths []string
	// Root are the changed paths directly at Root that one side lacks:
	// those a listing of the root sees appear or disappear. An edit of a
	// file both sides hold is not among them.
	Root []string
}

// Changed returns what differs between base and head; an empty head
// compares base with the working tree, including staged, unstaged and
// untracked files that git does not ignore. A rename lists both of its
// paths, so the old location's readers are selected too.
func (r *Repo) Changed(ctx context.Context, base, head string) (*Change, error) {
	args := []string{"-c", "core.quotePath=false", "diff", "--name-status", "--no-renames", "--no-relative", "-z", base}
	if head != "" {
		args = append(args, head)
	}
	out, err := r.run(ctx, append(args, "--")...)
	if err != nil {
		return nil, fmt.Errorf("diff %s: %w", base, err)
	}
	fields := split(out)
	if len(fields)%2 != 0 {
		return nil, fmt.Errorf("%w: diff %s printed %d fields", errUnpaired, base, len(fields))
	}
	c := &Change{}
	for i := 0; i < len(fields); i += 2 {
		status, p := fields[i], fields[i+1]
		c.Paths = append(c.Paths, p)
		if !strings.Contains(p, "/") && status != "M" {
			c.Root = append(c.Root, p)
		}
	}
	if head == "" {
		untracked, err := r.run(ctx, "ls-files", "-z", "--others", "--exclude-standard", "--full-name")
		if err != nil {
			return nil, fmt.Errorf("list untracked files: %w", err)
		}
		for _, p := range split(untracked) {
			c.Paths = append(c.Paths, p)
			if !strings.Contains(p, "/") {
				c.Root = append(c.Root, p)
			}
		}
	}
	slices.Sort(c.Paths)
	slices.Sort(c.Root)
	c.Paths, c.Root = slices.Compact(c.Paths), slices.Compact(c.Root)
	return c, nil
}

// FirstParents returns rev and up to n of its first-parent ancestors,
// newest first.
func (r *Repo) FirstParents(ctx context.Context, rev string, n int) ([]string, error) {
	out, err := r.run(ctx, "rev-list", "--first-parent", "--max-count="+strconv.Itoa(n+1), rev, "--")
	if err != nil {
		return nil, fmt.Errorf("list the ancestors of %s: %w", rev, err)
	}
	return strings.Fields(string(out)), nil
}

// Ancestry returns the checked-out commit and all its ancestors, each commit
// before its parents. A shallow clone fails: the commits it lacks would read
// as commits HEAD does not descend from.
func (r *Repo) Ancestry(ctx context.Context) ([]string, error) {
	shallow, err := r.run(ctx, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return nil, fmt.Errorf("list the ancestors of HEAD: %w", err)
	}
	if strings.TrimSpace(string(shallow)) != "false" {
		return nil, fmt.Errorf("%w: %s is a shallow clone, which lacks ancestors of HEAD", ErrRevision, r.Root)
	}
	out, err := r.run(ctx, "rev-list", "--topo-order", "HEAD", "--")
	if err != nil {
		return nil, fmt.Errorf("list the ancestors of HEAD: %w", err)
	}
	return strings.Fields(string(out)), nil
}

func split(out []byte) []string {
	var paths []string
	for p := range strings.SplitSeq(string(out), "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

// Command runs git on PATH. The repository's configuration applies, but
// not an editor, a pager or a terminal prompt.
func Command(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "GIT_OPTIONAL_LOCKS=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// Describe returns the committer date, as YYYY-MM-DD, and the subject of
// commit.
func (r *Repo) Describe(ctx context.Context, commit string) (date, subject string, err error) {
	out, err := r.run(ctx, "show", "--no-patch", "--format=%cs %s", "--end-of-options", commit)
	if err != nil {
		return "", "", fmt.Errorf("describe %s: %w", commit, err)
	}
	// A committer date has no space, so the first one ends it.
	date, subject, _ = strings.Cut(strings.TrimRight(string(out), "\n"), " ")
	return date, subject, nil
}

// Show returns the content of the file at p, relative to Root, in commit.
// A commit without the file fails with an error that wraps
// fs.ErrNotExist, so the caller can tell a path the commit lacks from a
// git that failed.
func (r *Repo) Show(ctx context.Context, commit, p string) ([]byte, error) {
	listed, err := r.run(ctx, "ls-tree", "-z", "--full-tree", "--end-of-options", commit, "--", p)
	if err != nil {
		return nil, fmt.Errorf("list %s in %s: %w", p, commit, err)
	}
	if len(listed) == 0 {
		return nil, fmt.Errorf("%s in %s: %w", p, commit, fs.ErrNotExist)
	}
	out, err := r.run(ctx, "cat-file", "blob", commit+":"+p)
	if err != nil {
		return nil, fmt.Errorf("show %s in %s: %w", p, commit, err)
	}
	return out, nil
}
