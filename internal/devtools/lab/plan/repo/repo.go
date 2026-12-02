package repo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

// Repo is the git repository whose change is planned.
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

// Changed returns every path, relative to Root, that differs between base
// and head; an empty head compares base with the working tree, including
// staged, unstaged and untracked files that git does not ignore. A rename
// lists both of its paths, so the old location's readers are selected too.
func (r *Repo) Changed(ctx context.Context, base, head string) ([]string, error) {
	args := []string{"-c", "core.quotePath=false", "diff", "--name-only", "--no-renames", "--no-relative", "-z", base}
	if head != "" {
		args = append(args, head)
	}
	out, err := r.run(ctx, append(args, "--")...)
	if err != nil {
		return nil, fmt.Errorf("diff %s: %w", base, err)
	}
	paths := split(out)
	if head == "" {
		untracked, err := r.run(ctx, "ls-files", "-z", "--others", "--exclude-standard", "--full-name")
		if err != nil {
			return nil, fmt.Errorf("list untracked files: %w", err)
		}
		paths = append(paths, split(untracked)...)
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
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
