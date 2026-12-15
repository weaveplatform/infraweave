package image

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
)

// Tools are the executables the image tooling starts and where.
type Tools struct {
	// Root is the repository root; every command's working directory.
	Root string
	// Runner starts the commands: command.Exec{} outside tests.
	Runner command.Runner
	// Docker, Go, Git, Helm, GH and Cosign are the executables: "docker",
	// "go", "git", "helm", "gh" and "cosign" on PATH.
	Docker, Go, Git, Helm, GH, Cosign string
	// Environ is the environment the commands inherit: os.Environ.
	Environ func() []string
	// Stdout and Stderr receive what the tool prints and the build's
	// progress.
	Stdout, Stderr io.Writer
	// Progress, when set, receives a heartbeat line for a long command,
	// prefixed with Where, as command.Spec takes them.
	Progress *evidence.Progress
	Where    string
}

// DefaultTools are the executables on PATH, run in root.
func DefaultTools(root string) Tools {
	return Tools{
		Root: root, Runner: command.Exec{},
		Docker: "docker", Go: "go", Git: "git", Helm: "helm", GH: "gh", Cosign: "cosign",
		Environ: os.Environ, Stdout: os.Stdout, Stderr: os.Stderr,
	}
}

// keep is how much of a failed command's standard error an error carries:
// the end, which names the failure.
const keep = 4 << 10

// output runs path with args in t.Root within bound and returns its
// standard output. env nil is the caller's environment. A failure names
// the command and carries the end of its standard error.
func (t Tools) output(ctx context.Context, bound time.Duration, path string, env []string, args ...string) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	label := labelOf(path, args)
	err := command.Run(ctx, t.Runner, command.Spec{
		Path: path, Args: args, Dir: t.Root, Env: env, Stdout: &stdout, Stderr: &stderr,
		Bound: bound, Label: label, Progress: t.Progress, Where: t.Where,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w%s", ErrImage, label, err, tail(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// labelOf names a command by its executable and its arguments up to the
// first flag: docker buildx bake, git rev-parse.
func labelOf(path string, args []string) string {
	words := []string{path}
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			break
		}
		words = append(words, a)
	}
	return strings.Join(words, " ")
}

// tail is the end of a command's output, on a line of its own, or nothing
// for no output.
func tail(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) > keep {
		s = "..." + s[len(s)-keep:]
	}
	return "\n" + s
}

// GitOutput runs git with args in t.Root and returns its standard output.
// A failure names the command and carries the end of its standard error.
func (t Tools) GitOutput(ctx context.Context, args ...string) ([]byte, error) {
	return t.output(ctx, queryBound, t.Git, nil, args...)
}

// DockerOutput runs docker with args in t.Root and returns its standard
// output. A failure names the command and carries the end of its
// standard error.
func (t Tools) DockerOutput(ctx context.Context, args ...string) ([]byte, error) {
	return t.output(ctx, queryBound, t.Docker, nil, args...)
}
