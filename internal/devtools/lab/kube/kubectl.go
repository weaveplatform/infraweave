package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// Timeout bounds a kubectl command unless its caller gives another bound.
const Timeout = 60 * time.Second

// FieldManager owns the fields Apply sets.
const FieldManager = "infraweave-lab"

var (
	// ErrUnavailable is what an *UnavailableError is.
	ErrUnavailable = errors.New("kubectl is unavailable")
	// ErrApply is returned for a document kubectl refused to apply.
	ErrApply = errors.New("kubectl refused to apply")
)

// UnavailableError is a kubectl that could not answer: not installed, or
// not done within its bound. A cluster it could not read is unknown, never
// absent.
type UnavailableError struct{ Reason string }

func (e *UnavailableError) Error() string { return e.Reason }

// Is makes an UnavailableError ErrUnavailable.
func (e *UnavailableError) Is(target error) bool { return target == ErrUnavailable }

// Kubectl runs kubectl against one cluster through its kubeconfig.
type Kubectl struct {
	// Kubeconfig is the private kubeconfig every command names.
	Kubeconfig string
	// Path is the executable; empty is kubectl on PATH.
	Path string
	// Runner starts kubectl; nil is command.Exec.
	Runner command.Runner
	// Env is kubectl's environment; nil is the process's.
	Env []string
}

// Output is what a kubectl command printed and its exit status.
type Output struct {
	Stdout, Stderr string
	// Code is the exit status, -1 for a command a signal ended.
	Code int
}

// Failed reports whether the command exited with a status other than 0.
func (o *Output) Failed() bool { return o.Code != 0 }

// Run runs kubectl with args within Timeout.
func (k *Kubectl) Run(ctx context.Context, args ...string) (*Output, error) {
	return k.run(ctx, Timeout, nil, args)
}

// RunWithin runs kubectl with args within bound.
func (k *Kubectl) RunWithin(ctx context.Context, bound time.Duration, args ...string) (*Output, error) {
	return k.run(ctx, bound, nil, args)
}

// Apply applies document server-side as FieldManager. The document goes on
// standard input, so no Secret value reaches a command line, and a
// refusal's output is withheld, because it can quote the document; what
// names the document in the error.
func (k *Kubectl) Apply(ctx context.Context, document any, what string) error {
	raw, err := json.Marshal(document)
	if err != nil {
		return fmt.Errorf("apply %s: %w", what, err)
	}
	out, err := k.run(ctx, Timeout, raw, []string{
		"apply", "--server-side", "--field-manager=" + FieldManager, "-f", "-",
	})
	if err != nil {
		return err
	}
	if out.Failed() {
		return fmt.Errorf("%w %s", ErrApply, what)
	}
	return nil
}

// run returns an *Output for a command that exited, whatever its status,
// and an *UnavailableError for one that could not start or outlived bound.
func (k *Kubectl) run(ctx context.Context, bound time.Duration, document []byte, args []string) (*Output, error) {
	return k.runOutput(ctx, bound, document, args, nil)
}

// CopyOutput runs a kubectl command with a caller-supplied stdout writer and
// withholds stderr when a Kubernetes command fails.
func (k *Kubectl) CopyOutput(ctx context.Context, bound time.Duration, out io.Writer, args ...string) error {
	result, err := k.runOutput(ctx, bound, nil, args, out)
	if err != nil {
		return err
	}
	if result.Failed() {
		return fmt.Errorf("kubectl output command exited with status %d: %w", result.Code, command.ErrExit)
	}
	return nil
}

func (k *Kubectl) runOutput(ctx context.Context, bound time.Duration, document []byte, args []string, out io.Writer) (*Output, error) {
	path := k.Path
	if path == "" {
		path = "kubectl"
	}
	runner := k.Runner
	if runner == nil {
		runner = command.Exec{}
	}
	var stdout, stderr bytes.Buffer
	if out == nil {
		out = &stdout
	}
	spec := command.Spec{
		Path: path, Args: append([]string{"--kubeconfig", k.Kubeconfig}, args...), Env: k.Env,
		Stdout: out, Stderr: &stderr, Bound: bound, Label: "kubectl",
	}
	if document != nil {
		spec.Stdin = bytes.NewReader(document)
	}
	err := command.Run(ctx, runner, spec)
	var exit *command.ExitError
	switch {
	case err == nil:
		return &Output{Stdout: stdout.String(), Stderr: stderr.String()}, nil
	case errors.As(err, &exit):
		return &Output{Stdout: stdout.String(), Stderr: stderr.String(), Code: exit.Code}, nil
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist), errors.Is(err, fs.ErrPermission):
		return nil, &UnavailableError{Reason: "kubectl is not installed"}
	case errors.Is(err, command.ErrBound):
		return nil, &UnavailableError{Reason: "kubectl did not answer within " + seconds(bound)}
	default:
		return nil, fmt.Errorf("kubectl: %w", err)
	}
}

// seconds renders a bound as a whole number of seconds when it is one.
func seconds(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%d seconds", d/time.Second)
	}
	return fmt.Sprintf("%g seconds", d.Seconds())
}
