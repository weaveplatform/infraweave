package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
)

// The defaults of a Spec's waits.
const (
	HeartbeatInterval = 5 * time.Minute
	Grace             = 30 * time.Second
	KillGrace         = 10 * time.Second
)

var (
	// ErrBound is returned for a command that outlived its bound; the
	// error names the command and the bound.
	ErrBound = errors.New("the command outlived its bound")
	// ErrExit is what an ExitError is.
	ErrExit = errors.New("the command failed")
	// ErrNotTerminated is returned when a command's process group survives
	// SIGTERM, its grace, SIGKILL and the kill grace.
	ErrNotTerminated = errors.New("the owned command process group did not terminate")
	// ErrInterrupted is returned by Processes for a command asked to start
	// after the capability profile run was interrupted.
	ErrInterrupted = errors.New("the run was interrupted before this Terraform command started")
)

// ExitError is a command that exited with a status other than 0. Code is
// -1 for a command a signal ended.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// Is makes an ExitError ErrExit.
func (e *ExitError) Is(target error) bool { return target == ErrExit }

// Spec is one command to run.
type Spec struct {
	// Path is the executable; Args its arguments, without Path.
	Path string
	Args []string
	// Dir is the working directory; empty is the caller's.
	Dir string
	// Env is the environment; nil is the caller's.
	Env []string
	// Stdin is the command's standard input; nil is the null device.
	Stdin io.Reader
	// Stdout and Stderr receive the command's output; nil discards it.
	// One writer given as both receives the two streams interleaved, in
	// the order the command writes them.
	Stdout, Stderr io.Writer
	// Bound is how long the command may run; zero is unbounded.
	Bound time.Duration
	// Grace and KillGrace bound the waits after SIGTERM and SIGKILL;
	// zero is Grace and KillGrace.
	Grace, KillGrace time.Duration
	// Label names the command in its errors and heartbeat lines, such as
	// "cluster apply"; empty is Path's base name.
	Label string
	// Progress, when set, receives a heartbeat line every Heartbeat,
	// prefixed with Where.
	Progress *evidence.Progress
	Where    string
	// Heartbeat is the interval between heartbeat lines; zero is
	// HeartbeatInterval.
	Heartbeat time.Duration
	// ActivityLog is the log whose last activity a heartbeat line names.
	ActivityLog string
}

func (s Spec) label() string {
	if s.Label != "" {
		return s.Label
	}
	return filepath.Base(s.Path)
}

func (s Spec) graces() (time.Duration, time.Duration) {
	grace, kill := s.Grace, s.KillGrace
	if grace <= 0 {
		grace = Grace
	}
	if kill <= 0 {
		kill = KillGrace
	}
	return grace, kill
}

// Runner starts commands. Exec starts real processes; tests substitute a
// fake.
type Runner interface {
	Start(s Spec) (Process, error)
}

// Process is a started command.
type Process interface {
	// Done is closed once the command has exited and its output is
	// written, or as soon as its output cannot be written.
	Done() <-chan struct{}
	// Wait returns, once Done is closed, nil for a command that exited 0,
	// an *ExitError for one that did not, or the error that stopped its
	// output.
	Wait() error
	// Terminate stops the command and every process of its group: SIGTERM,
	// up to grace for the group to go, then SIGKILL and up to killGrace.
	Terminate(grace, killGrace time.Duration) error
}

// Run starts s through r and waits for it. It returns nil for a command
// that exited 0, an *ExitError for one that did not, and otherwise
// terminates the command's group and returns why: ErrBound once s.Bound
// passes, the context's cause once ctx is done, or the error that stopped
// its output.
func Run(ctx context.Context, r Runner, s Spec) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("%s: %w", s.label(), context.Cause(ctx))
	}
	p, err := r.Start(s)
	if err != nil {
		return fmt.Errorf("start %s: %w", s.label(), err)
	}
	started := time.Now()
	grace, kill := s.graces()
	var bound <-chan time.Time
	if s.Bound > 0 {
		timer := time.NewTimer(s.Bound)
		defer timer.Stop()
		bound = timer.C
	}
	var beat <-chan time.Time
	if s.Progress != nil {
		interval := s.Heartbeat
		if interval <= 0 {
			interval = HeartbeatInterval
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		beat = ticker.C
	}
	for {
		select {
		case <-p.Done():
			err := p.Wait()
			if err == nil || errors.Is(err, ErrExit) {
				return err //nolint:wrapcheck // callers match the *ExitError as it is
			}
			return errors.Join(fmt.Errorf("%s output: %w", s.label(), err), p.Terminate(grace, kill))
		case <-ctx.Done():
			return errors.Join(fmt.Errorf("%s: %w", s.label(), context.Cause(ctx)), p.Terminate(grace, kill))
		case <-bound:
			return errors.Join(fmt.Errorf("%w: %s timed out after %s", ErrBound, s.label(), seconds(s.Bound)),
				p.Terminate(grace, kill))
		case <-beat:
			s.Progress.Line(s.Where, s.label()+" still running after "+evidence.Duration(time.Since(started))+
				LastActivity(s.ActivityLog))
		}
	}
}

// Output runs s as Run does and returns its standard output. The error of
// a command that failed ends with what it wrote to standard error, which
// is where it says why; errors.As still finds the *ExitError.
func Output(ctx context.Context, r Runner, s Spec) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	s.Stdout, s.Stderr = &stdout, &stderr
	err := Run(ctx, r, s)
	if message := bytes.TrimSpace(stderr.Bytes()); err != nil && len(message) > 0 {
		err = fmt.Errorf("%w: %s", err, message)
	}
	return stdout.Bytes(), err
}

// seconds renders a bound in seconds: 600 seconds, or 0.5 seconds.
func seconds(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%d seconds", d/time.Second)
	}
	return fmt.Sprintf("%g seconds", d.Seconds())
}
