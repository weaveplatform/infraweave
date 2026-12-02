package affected

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
)

// ErrChange is a change whose paths git cannot name with certainty.
var ErrChange = errors.New("affected: read the change")

// Changed answers every path that differs between the base revision and
// the working tree at root: what git diff names between base and head,
// with a rename as its old and its new path, and whatever the working
// tree holds beyond head, uncommitted or untracked. head must be the
// commit that is checked out, because the import graph is read from the
// working tree. root must be the top of the repository, so that git's
// paths are the module's.
func Changed(ctx context.Context, root, base, head string) ([]string, error) {
	if base == "" {
		return nil, fmt.Errorf("%w: no base revision", ErrChange)
	}
	if up, err := git(ctx, root, "rev-parse", "--show-cdup"); err != nil {
		return nil, err
	} else if strings.TrimSpace(up) != "" {
		return nil, fmt.Errorf("%w: %s is not the top of its repository", ErrChange, root)
	}
	baseCommit, err := resolve(ctx, root, base, "commit")
	if err != nil {
		return nil, err
	}
	headCommit, err := resolve(ctx, root, head, "commit")
	if err != nil {
		return nil, err
	}
	headTree, err := resolve(ctx, root, head, "tree")
	if err != nil {
		return nil, err
	}
	if out, err := resolve(ctx, root, "HEAD", "tree"); err != nil {
		return nil, err
	} else if out != headTree {
		return nil, fmt.Errorf("%w: head %s is not the commit checked out", ErrChange, head)
	}
	var paths []string
	for _, args := range [][]string{
		{"diff", "--name-only", "--no-renames", "-z", baseCommit, headCommit, "--"},
		{"diff", "--name-only", "--no-renames", "-z", "HEAD", "--"},
		{"ls-files", "--others", "--exclude-standard", "-z"},
	} {
		out, err := git(ctx, root, args...)
		if err != nil {
			return nil, err
		}
		for p := range strings.SplitSeq(out, "\x00") {
			if p != "" {
				paths = append(paths, p)
			}
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

// resolve answers the object name of rev's commit or tree. A revision
// that starts with a dash would be read as an option.
func resolve(ctx context.Context, root, rev, kind string) (string, error) {
	if rev == "" || strings.HasPrefix(rev, "-") {
		return "", fmt.Errorf("%w: %q is not a revision", ErrChange, rev)
	}
	out, err := git(ctx, root, "rev-parse", "--verify", "--quiet", rev+"^{"+kind+"}")
	if err != nil {
		return "", fmt.Errorf("%w: revision %s does not resolve here", err, rev)
	}
	return strings.TrimSpace(out), nil
}

func git(ctx context.Context, root string, args ...string) (string, error) {
	// The arguments are fixed but for revisions, which resolve refuses
	// when they could be read as options.
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // see above
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%w: git %s: %w: %s", ErrChange, args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
