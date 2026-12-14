package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/image/runnerimage"
)

// runPrinting is runIn with the tools printing to the command's standard
// output, as the tools of infraweave-image do.
func runPrinting(t *testing.T, root string, r *recorder, args ...string) (string, error) {
	t.Helper()
	cmd := newRoot(func(cmd *cobra.Command) (image.Tools, error) {
		return image.Tools{Root: root, Runner: r, Git: "git", GH: "gh", Docker: "docker", Stdout: cmd.OutOrStdout(), Stderr: cmd.ErrOrStderr()}, nil
	})
	var stdout bytes.Buffer
	cmd.SetArgs(args)
	cmd.SetOut(&stdout)
	cmd.SetErr(&bytes.Buffer{})
	err := cmd.ExecuteContext(t.Context())
	return stdout.String(), err
}

func TestUnitRefreshModesAreMutuallyExclusive(t *testing.T) {
	r := &recorder{}
	_, err := runIn(t, t.TempDir(), r, "runner", "refresh", "--rebuild", "--verify-upstreams")
	if err == nil || !strings.Contains(err.Error(), "none of the others can be") {
		t.Errorf("--rebuild with --verify-upstreams: %v; want a refusal", err)
	}
	if len(r.calls) != 0 {
		t.Errorf("ran %v", r.calls)
	}
}

func TestUnitRefreshWaitsForAPendingPublicationAndVerifyReadsTheInputs(t *testing.T) {
	root := runnerRoot(t)
	contract := filepath.Join(root, filepath.FromSlash(runnerimage.Directory), "tests", "contract.sh")
	f, err := os.OpenFile(contract, os.O_APPEND|os.O_WRONLY, 0)
	if err == nil {
		_, err = f.WriteString("# a recipe images.lock.json does not record\n")
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"runner", "refresh"}, {"runner", "refresh", "--rebuild"}} {
		out, err := runPrinting(t, root, &recorder{}, args...)
		if err != nil || !strings.HasPrefix(out, "Previous recipe is awaiting successful publication") {
			t.Errorf("%v: printed %q, %v", args, out, err)
		}
	}
	if _, err := runIn(t, t.TempDir(), &recorder{}, "runner", "refresh", "--verify-upstreams"); !errors.Is(err, runnerimage.ErrRunnerImage) {
		t.Errorf("--verify-upstreams without inputs: %v", err)
	}
}

func TestUnitPullRequestNeedsABranchATitleABodyAndAPath(t *testing.T) {
	r := &recorder{}
	if _, err := runIn(t, t.TempDir(), r, "pull-request", "deps/x", "title", "body.md"); err == nil || len(r.calls) != 0 {
		t.Errorf("three arguments: %v, ran %v", err, r.calls)
	}
	_, err := runIn(t, t.TempDir(), r, "pull-request", "deps/x", "title", "body.md", "deploy/images", "internal/x.go")
	if !errors.Is(err, errStopped) || len(r.calls) != 1 ||
		strings.Join(r.calls[0].Args, " ") != "diff --quiet -- deploy/images internal/x.go" {
		t.Errorf("four arguments: %v, ran %v; want git diff of the paths first", err, r.calls)
	}
}
