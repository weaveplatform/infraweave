package image

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// pullRequestBound bounds each git and gh command of PullRequest: a fetch
// or a push of one branch, or one GitHub API call.
const pullRequestBound = 5 * time.Minute

// The App's commit identity. It is given as -c arguments, so the job's own
// git configuration is left as it is.
const (
	appName  = "weaveplatform-release-please[bot]"
	appEmail = "weaveplatform-release-please[bot]@users.noreply.github.com"
)

// PullRequestSettings name one automated pull request: its branch, its
// title, which is also the commit's subject, the file holding its body,
// and the paths, relative to the repository root, whose changes it
// carries.
type PullRequestSettings struct {
	Branch, Title, BodyFile string
	Paths                   []string
}

// PullRequest opens or updates the one pull request of s.Branch against
// main with the working tree's changes to s.Paths, run in t.Root. It
// commits and pushes only when the branch on origin does not already hold
// exactly those changes, so a repeated discovery neither adds a commit nor
// restarts the pull request's CI, and it opens the pull request when the
// branch exists without one. The push is leased on the branch's commit as
// read before, so a concurrent update of the branch fails the push rather
// than being overwritten.
func PullRequest(ctx context.Context, t Tools, s PullRequestSettings) error {
	paths := append([]string{"--"}, s.Paths...)
	same, err := t.quiet(ctx, append([]string{"diff", "--quiet"}, paths...)...)
	if err != nil {
		return err
	}
	if same {
		untracked, err := t.prOutput(ctx, t.Git, append([]string{"ls-files", "--others", "--exclude-standard"}, paths...)...)
		if err != nil {
			return err
		}
		if len(untracked) == 0 {
			return t.say("No change; no duplicate PR.")
		}
	}
	remote, err := t.prOutput(ctx, t.Git, "ls-remote", "origin", "refs/heads/"+s.Branch)
	if err != nil {
		return err
	}
	var expected string
	if fields := strings.Fields(remote); len(fields) > 0 {
		expected = fields[0]
	}
	if err := t.prRun(ctx, t.Git, append([]string{"add"}, paths...)...); err != nil {
		return err
	}
	if expected != "" {
		if err := t.prRun(ctx, t.Git, "fetch", "--no-tags", "origin", "refs/heads/"+s.Branch); err != nil {
			return err
		}
		pending, err := t.quiet(ctx, append([]string{"diff", "--cached", "--quiet", "FETCH_HEAD"}, paths...)...)
		if err != nil {
			return err
		}
		if pending {
			open, err := t.openPullRequest(ctx, s.Branch)
			if err != nil {
				return err
			}
			if open != "" {
				return t.say("The pending PR already has these exact updates; no new commit or CI restart.")
			}
			if err := t.createPullRequest(ctx, s); err != nil {
				return err
			}
			return t.say("Restored the missing PR from its existing branch without another commit or push.")
		}
	}
	steps := [][]string{
		{"switch", "-C", s.Branch},
		{"-c", "user.name=" + appName, "-c", "user.email=" + appEmail, "commit", "-m", s.Title},
		{"push", "origin", "HEAD:refs/heads/" + s.Branch, "--force-with-lease=refs/heads/" + s.Branch + ":" + expected},
	}
	for _, args := range steps {
		if err := t.prRun(ctx, t.Git, args...); err != nil {
			return err
		}
	}
	open, err := t.openPullRequest(ctx, s.Branch)
	if err != nil || open != "" {
		return err
	}
	return t.createPullRequest(ctx, s)
}

// openPullRequest is the number of branch's open pull request, or empty.
func (t Tools) openPullRequest(ctx context.Context, branch string) (string, error) {
	return t.prOutput(ctx, t.GH, "pr", "list", "--head", branch, "--state", "open",
		"--json", "number", "--jq", ".[0].number // empty")
}

func (t Tools) createPullRequest(ctx context.Context, s PullRequestSettings) error {
	return t.prRun(ctx, t.GH, "pr", "create", "--head", s.Branch, "--base", "main",
		"--title", s.Title, "--body-file", s.BodyFile)
}

// quiet runs a git diff --quiet and reports whether it found no
// difference: exit status 1 is a difference, and any other failure is
// returned.
func (t Tools) quiet(ctx context.Context, args ...string) (bool, error) {
	_, err := t.output(ctx, pullRequestBound, t.Git, nil, args...)
	if exit := (*command.ExitError)(nil); errors.As(err, &exit) && exit.Code == 1 {
		return false, nil
	}
	return err == nil, err
}

// prOutput runs path with args and returns its standard output, trimmed.
func (t Tools) prOutput(ctx context.Context, path string, args ...string) (string, error) {
	out, err := t.output(ctx, pullRequestBound, path, nil, args...)
	return strings.TrimSpace(string(out)), err
}

// prRun runs path with args, its output copied to t.Stdout and t.Stderr,
// as the job's log shows what was committed, pushed and opened.
func (t Tools) prRun(ctx context.Context, path string, args ...string) error {
	var stderr bytes.Buffer
	label := labelOf(path, args)
	err := command.Run(ctx, t.Runner, command.Spec{
		Path: path, Args: args, Dir: t.Root, Stdout: orDiscard(t.Stdout), Stderr: io.MultiWriter(orDiscard(t.Stderr), &stderr),
		Bound: pullRequestBound, Label: label, Progress: t.Progress, Where: t.Where,
	})
	if err != nil {
		return fmt.Errorf("%w: %s: %w%s", ErrImage, label, err, tail(stderr.String()))
	}
	return nil
}

// say prints line to t.Stdout.
func (t Tools) say(line string) error {
	if _, err := fmt.Fprintln(orDiscard(t.Stdout), line); err != nil {
		return fmt.Errorf("%w: %w", ErrImage, err)
	}
	return nil
}

func orDiscard(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}
