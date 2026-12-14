package image

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

const (
	inputsBranch = "deps/runner-image-inputs"
	inputsTitle  = "chore(images): update"
)

// gitHost runs git for real through command.Exec and answers gh as
// GitHub would for one branch: pr list prints the open pull request's
// number, and pr create opens one.
type gitHost struct {
	mu sync.Mutex
	// open is the open pull request's number, or empty.
	open    string
	creates int
	lines   []string
	// fail names the start of a command line that exits 128.
	fail string
	// beforePush runs before git push does.
	beforePush func()
}

func (h *gitHost) Start(s command.Spec) (command.Process, error) {
	line := strings.Join(append([]string{filepath.Base(s.Path)}, s.Args...), " ")
	h.mu.Lock()
	h.lines = append(h.lines, line)
	fail, beforePush := h.fail, h.beforePush
	h.mu.Unlock()
	if fail != "" && strings.HasPrefix(line, fail) {
		_, _ = fmt.Fprintln(writer(s.Stderr), "fatal: the fake failed")
		return done(&command.ExitError{Code: 128}), nil
	}
	if filepath.Base(s.Path) != "gh" {
		if beforePush != nil && len(s.Args) > 0 && s.Args[0] == "push" {
			beforePush()
		}
		return command.Exec{}.Start(s) //nolint:wrapcheck // the real git's start
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	switch strings.Join(s.Args[:2], " ") {
	case "pr list":
		_, _ = fmt.Fprintln(writer(s.Stdout), h.open)
	case "pr create":
		h.creates++
		h.open = "123"
	default:
		return done(&command.ExitError{Code: 2}), nil
	}
	return done(nil), nil
}

// ran are the command lines that start with prefix.
func (h *gitHost) ran(prefix string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	found := make([]string, 0, len(h.lines))
	for _, l := range h.lines {
		if strings.HasPrefix(l, prefix) {
			found = append(found, l)
		}
	}
	return found
}

// gitCheckout is a checkout of a bare remote below a temporary directory,
// with git isolated from the machine's configuration.
type gitCheckout struct {
	t                  *testing.T
	dir, remote, local string
}

func newCheckout(t *testing.T) *gitCheckout {
	t.Helper()
	dir := t.TempDir()
	global := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(global, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	r := &gitCheckout{t: t, dir: dir, remote: filepath.Join(dir, "remote.git"), local: filepath.Join(dir, "checkout")}
	r.git(dir, "init", "--bare", "-b", "main", r.remote)
	r.git(dir, "init", "-b", "main", r.local)
	r.run("config", "user.name", "Image updater test")
	r.run("config", "user.email", "test@example.invalid")
	r.write(`{"revision":1}`)
	r.run("add", "versions.json")
	r.run("commit", "-m", "test: initial inputs")
	r.run("remote", "add", "origin", r.remote)
	r.run("push", "origin", "main")
	return r
}

// git runs git with args in dir and returns its standard output, trimmed.
func (r *gitCheckout) git(dir string, args ...string) string {
	r.t.Helper()
	var stdout, stderr bytes.Buffer
	if err := command.Run(r.t.Context(), command.Exec{}, command.Spec{
		Path: "git", Args: args, Dir: dir, Stdout: &stdout, Stderr: &stderr,
	}); err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

// run runs git with args in the checkout.
func (r *gitCheckout) run(args ...string) string {
	r.t.Helper()
	return r.git(r.local, args...)
}

// write writes revision's document to the checkout's versions.json.
func (r *gitCheckout) write(content string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.local, "versions.json"), []byte(content+"\n"), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// pushBranch pushes a commit of content on the inputs branch and returns
// it, leaving main checked out.
func (r *gitCheckout) pushBranch(content string) string {
	r.t.Helper()
	r.run("switch", "-c", inputsBranch)
	r.write(content)
	r.run("commit", "-am", "test: pending image update")
	r.run("push", "origin", inputsBranch)
	commit := r.run("rev-parse", "HEAD")
	r.run("switch", "main")
	return commit
}

// remoteBranch is the inputs branch's commit on the remote, or empty.
func (r *gitCheckout) remoteBranch() string {
	r.t.Helper()
	fields := strings.Fields(r.run("ls-remote", "origin", "refs/heads/"+inputsBranch))
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// pullRequest runs PullRequest on the checkout's versions.json through h
// and returns what it printed.
func (r *gitCheckout) pullRequest(h *gitHost, paths ...string) (string, error) {
	r.t.Helper()
	if len(paths) == 0 {
		paths = []string{"versions.json"}
	}
	var stdout bytes.Buffer
	err := PullRequest(r.t.Context(), Tools{Root: r.local, Runner: h, Git: "git", GH: "gh", Stdout: &stdout, Stderr: io.Discard},
		PullRequestSettings{Branch: inputsBranch, Title: inputsTitle, BodyFile: filepath.Join(r.dir, "unused-body.md"), Paths: paths})
	return stdout.String(), err
}

// leavesThePendingBranch runs PullRequest twice on a working tree that
// holds what the pushed inputs branch holds, with an open pull request
// when pending, and checks that neither run commits, pushes or switches
// branches. It returns the host and what each run printed.
func leavesThePendingBranch(t *testing.T, pending bool) (*gitHost, []string) {
	t.Helper()
	r := newCheckout(t)
	expected := r.pushBranch(`{"revision":2}`)
	head := r.run("rev-parse", "HEAD")
	r.write(`{"revision":2}`)
	h := &gitHost{}
	if pending {
		h.open = "123"
	}
	printed := make([]string, 0, 2)
	for range 2 {
		out, err := r.pullRequest(h)
		if err != nil {
			t.Fatal(err)
		}
		printed = append(printed, out)
		if got := r.run("rev-parse", "HEAD"); got != head {
			t.Errorf("HEAD moved to %s from %s", got, head)
		}
		if got := r.run("branch", "--show-current"); got != "main" {
			t.Errorf("the checkout switched to %s", got)
		}
		if got := r.remoteBranch(); got != expected {
			t.Errorf("the remote branch moved to %s from %s", got, expected)
		}
		r.run("reset", "--", "versions.json")
	}
	if pushes := h.ran("git push"); len(pushes) != 0 {
		t.Errorf("pushed %v", pushes)
	}
	return h, printed
}

func TestUnitPullRequestLeavesAnIdenticalPendingUpdateAlone(t *testing.T) {
	h, printed := leavesThePendingBranch(t, true)
	for i, out := range printed {
		if !strings.Contains(out, "pending PR already has these exact updates") {
			t.Errorf("run %d printed %q", i+1, out)
		}
	}
	if h.creates != 0 || len(h.ran("gh pr create")) != 0 {
		t.Errorf("created %d pull requests", h.creates)
	}
}

func TestUnitPullRequestRestoresAMissingPullRequestWithoutACommit(t *testing.T) {
	h, printed := leavesThePendingBranch(t, false)
	if !strings.Contains(printed[0], "Restored the missing PR") {
		t.Errorf("the first run printed %q", printed[0])
	}
	if !strings.Contains(printed[1], "pending PR already has these exact updates") {
		t.Errorf("the second run printed %q", printed[1])
	}
	if h.creates != 1 {
		t.Errorf("created %d pull requests; want 1", h.creates)
	}
	want := "gh pr create --head " + inputsBranch + " --base main --title " + inputsTitle + " --body-file "
	if creates := h.ran("gh pr create"); len(creates) != 1 || !strings.HasPrefix(creates[0], want) ||
		!strings.HasSuffix(creates[0], "unused-body.md") {
		t.Errorf("ran %v; want %s<body>", creates, want)
	}
}

func TestUnitPullRequestDoesNothingWithoutAChange(t *testing.T) {
	r := newCheckout(t)
	h := &gitHost{}
	out, err := r.pullRequest(h)
	if err != nil {
		t.Fatal(err)
	}
	if out != "No change; no duplicate PR.\n" {
		t.Errorf("printed %q", out)
	}
	want := []string{
		"git diff --quiet -- versions.json",
		"git ls-files --others --exclude-standard -- versions.json",
	}
	if !slices.Equal(h.lines, want) {
		t.Errorf("ran %v; want %v", h.lines, want)
	}
	if err := os.WriteFile(filepath.Join(r.local, "new.lock"), []byte("pin\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h = &gitHost{}
	if _, err := r.pullRequest(h, "new.lock"); err != nil {
		t.Fatal(err)
	}
	if r.remoteBranch() == "" || h.creates != 1 {
		t.Errorf("an untracked file below the paths is no change: ran %v", h.lines)
	}
}

func TestUnitPullRequestCommitsAsTheAppAndPushesWithALease(t *testing.T) {
	r := newCheckout(t)
	mainHead := r.run("rev-parse", "HEAD")
	stale := r.pushBranch(`{"revision":2}`)
	r.write(`{"revision":3}`)
	h := &gitHost{open: "123"}
	if _, err := r.pullRequest(h); err != nil {
		t.Fatal(err)
	}
	pushed := r.remoteBranch()
	if pushed == stale || pushed != r.run("rev-parse", "HEAD") {
		t.Errorf("the remote branch is %s; want the new commit", pushed)
	}
	if got := r.run("log", "-1", "--format=%an <%ae>|%cn <%ce>|%s|%P", pushed); got !=
		appName+" <"+appEmail+">|"+appName+" <"+appEmail+">|"+inputsTitle+"|"+mainHead {
		t.Errorf("the commit is %s", got)
	}
	if got := r.run("show", pushed+":versions.json"); got != `{"revision":3}` {
		t.Errorf("the commit holds %s", got)
	}
	if got := r.run("branch", "--show-current"); got != inputsBranch {
		t.Errorf("the checkout is on %s; want the branch it committed", got)
	}
	lease := "git push origin HEAD:refs/heads/" + inputsBranch + " --force-with-lease=refs/heads/" + inputsBranch + ":" + stale
	if pushes := h.ran("git push"); !slices.Equal(pushes, []string{lease}) {
		t.Errorf("pushed %v; want %s", pushes, lease)
	}
	if h.creates != 0 {
		t.Error("created a second pull request beside the open one")
	}

	r = newCheckout(t)
	r.write(`{"revision":2}`)
	h = &gitHost{}
	if _, err := r.pullRequest(h); err != nil {
		t.Fatal(err)
	}
	if want := "git push origin HEAD:refs/heads/" + inputsBranch + " --force-with-lease=refs/heads/" + inputsBranch + ":"; !slices.Equal(h.ran("git push"), []string{want}) {
		t.Errorf("pushed %v; want %s, a lease on no branch", h.ran("git push"), want)
	}
	if h.creates != 1 || len(h.ran("git fetch")) != 0 {
		t.Errorf("a new branch: created %d pull requests and fetched %v", h.creates, h.ran("git fetch"))
	}

	r = newCheckout(t)
	stale = r.pushBranch(`{"revision":2}`)
	r.write(`{"revision":3}`)
	other := r.git(r.dir, "--git-dir", r.remote, "rev-parse", "main")
	h = &gitHost{beforePush: func() {
		r.git(r.dir, "--git-dir", r.remote, "update-ref", "refs/heads/"+inputsBranch, other, stale)
	}}
	if _, err := r.pullRequest(h); err == nil || !strings.Contains(err.Error(), "git push") {
		t.Errorf("a push over a branch that moved since it was read: %v", err)
	}
	if got := r.remoteBranch(); got != other {
		t.Errorf("the moved branch is %s; want the concurrent update %s kept", got, other)
	}
	if h.creates != 0 {
		t.Error("opened a pull request after a refused push")
	}
}

func TestUnitPullRequestFailsWhenGitDiffFails(t *testing.T) {
	for _, row := range []struct {
		fail string
		ran  int
	}{
		{"git diff --quiet", 1},
		{"git diff --cached", 5},
		{"git ls-remote", 2},
		{"gh pr list", 6},
	} {
		r := newCheckout(t)
		r.pushBranch(`{"revision":2}`)
		r.write(`{"revision":2}`)
		h := &gitHost{fail: row.fail}
		_, err := r.pullRequest(h)
		if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "exit status 128") || !strings.Contains(err.Error(), "the fake failed") {
			t.Errorf("%s exits 128: %v; want the failure", row.fail, err)
		}
		if len(h.lines) != row.ran {
			t.Errorf("%s exits 128: ran %v; want %d commands", row.fail, h.lines, row.ran)
		}
	}
}
