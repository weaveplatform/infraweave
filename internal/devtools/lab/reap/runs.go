package reap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// RunStatus is what GitHub says of the workflow run an infraweave-lab run was started
// in.
type RunStatus int

const (
	// RunActive is a workflow run that has not completed: queued, in
	// progress, waiting or anything else but completed.
	RunActive RunStatus = iota
	// RunEnded is a workflow run that has completed, whatever its
	// conclusion.
	RunEnded
	// RunMissing is a workflow run GitHub answers 404 for.
	RunMissing
)

func (s RunStatus) String() string {
	switch s {
	case RunActive:
		return "active"
	case RunEnded:
		return "ended"
	case RunMissing:
		return "missing"
	}
	return fmt.Sprintf("RunStatus(%d)", int(s))
}

// Runs reads the status of a workflow run by its ID.
type Runs interface {
	Status(ctx context.Context, id string) (RunStatus, error)
}

// ErrRuns is returned for a workflow run whose status could not be read.
var ErrRuns = errors.New("the workflow run's status could not be read")

// runsBound bounds each gh call.
const runsBound = 2 * time.Minute

// runID is the form of $GITHUB_RUN_ID; the workflow-run label holds it, or
// "local" for a run started outside a workflow.
var runID = regexp.MustCompile(`^[0-9]+$`)

// repository is the form of $GH_REPO, <owner>/<name>.
var repository = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)

// InWorkflow reports whether id names a workflow run: it is non-empty and
// all digits.
func InWorkflow(id string) bool { return runID.MatchString(id) }

// ghRuns reads a workflow run's status through gh api, in the repository
// $GH_REPO names, with the token gh reads from $GH_TOKEN.
type ghRuns struct {
	commands command.Runner
	gh       string
	getenv   func(string) string
}

// Status asks GitHub for the run's status: completed is RunEnded, any
// other status RunActive, and a 404 RunMissing. Every other failure,
// including an empty answer, is an error, never a guess.
func (g ghRuns) Status(ctx context.Context, id string) (RunStatus, error) {
	if !InWorkflow(id) {
		return RunActive, fmt.Errorf("%w: %q is not a workflow run ID", ErrRuns, id)
	}
	repo := g.getenv("GH_REPO")
	if !repository.MatchString(repo) {
		return RunActive, fmt.Errorf("%w: GH_REPO is not <owner>/<name>", ErrRuns)
	}
	var out, errOut bytes.Buffer
	err := command.Run(ctx, g.commands, command.Spec{
		Path: g.gh, Args: []string{"api", "repos/" + repo + "/actions/runs/" + id, "--jq", ".status"},
		Stdout: &out, Stderr: &errOut, Bound: runsBound, Label: "gh api",
	})
	switch {
	case err != nil && errors.Is(err, command.ErrExit) && strings.Contains(errOut.String(), "HTTP 404"):
		return RunMissing, nil
	case err != nil:
		return RunActive, fmt.Errorf("%w: run %s: %w: %s", ErrRuns, id, err, firstLine(errOut.String()))
	}
	switch status := strings.TrimSpace(out.String()); status {
	case "completed":
		return RunEnded, nil
	case "":
		return RunActive, fmt.Errorf("%w: run %s: gh printed no status", ErrRuns, id)
	default:
		return RunActive, nil
	}
}

// firstLine is the first line of s, at most 200 bytes: enough of gh's
// error to say why.
func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}
