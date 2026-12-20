package revision

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
)

// ErrRevision is returned for a tested revision that cannot be named or
// written.
var ErrRevision = errors.New("tested revision")

// File is the name of the tested revision's file in a job's validation
// directory, which the job uploads as its validation- artifact.
const File = "revision.json"

// Source is the tested source and run.
type Source struct {
	// Head and Base are the pull request's head and base commits; a run
	// of no pull request names its own commit as head and no base.
	Head string `json:"head"`
	Base string `json:"base"`
	// Checkout and Tree are the checked-out commit and its tree.
	Checkout string `json:"checkout"`
	Tree     string `json:"tree"`
	// Run and Attempt are the workflow run's ID and attempt.
	Run     string `json:"run"`
	Attempt int    `json:"attempt"`
}

// Identity returns the tested source and run: PR_HEAD, PR_BASE,
// GITHUB_RUN_ID and GITHUB_RUN_ATTEMPT from getenv, and the commit and
// tree git rev-parse names for HEAD. A run without a head, a run ID or a
// positive attempt is refused, since its record would name no run.
func Identity(getenv func(string) string, git func(args ...string) (string, error)) (Source, error) {
	s := Source{Head: getenv("PR_HEAD"), Base: getenv("PR_BASE"), Run: getenv("GITHUB_RUN_ID")}
	if s.Head == "" || s.Run == "" {
		return Source{}, fmt.Errorf("%w: PR_HEAD and GITHUB_RUN_ID name the tested source and run, and one is unset", ErrRevision)
	}
	n, err := strconv.Atoi(getenv("GITHUB_RUN_ATTEMPT"))
	if err != nil || n < 1 {
		return Source{}, fmt.Errorf("%w: GITHUB_RUN_ATTEMPT is no run attempt", ErrRevision)
	}
	s.Attempt = n
	for _, f := range []struct {
		to  *string
		rev string
	}{{&s.Checkout, "HEAD"}, {&s.Tree, "HEAD^{tree}"}} {
		out, err := git("rev-parse", f.rev)
		if err != nil {
			return Source{}, fmt.Errorf("%w: git rev-parse %s: %w", ErrRevision, f.rev, err)
		}
		*f.to = strings.TrimSpace(out)
	}
	return s, nil
}

// Write writes s as File into directory, creating the directory, readable
// by its owner alone.
func Write(directory string, s Source) error {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("%w: %w", ErrRevision, err)
	}
	raw, err := evidence.MarshalJSON(s)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRevision, err)
	}
	if err := evidence.WritePrivate(filepath.Join(directory, File), raw); err != nil {
		return fmt.Errorf("%w: %w", ErrRevision, err)
	}
	return nil
}
