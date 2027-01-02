//go:build unix

package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// pidEnv names the file a helper writes its child's process ID to.
const pidEnv = "INFRAWEAVE_LAB_COMMAND_PID"

func init() {
	// stubborn ignores SIGTERM, as a provider in the middle of a call can.
	helpers["stubborn"] = func() {
		signal.Ignore(syscall.SIGTERM)
		_, _ = fmt.Fprintln(os.Stdout, "ready")
		<-time.After(time.Minute)
		os.Exit(0)
	}
	// provider starts a child, as Terraform starts a provider, and on
	// SIGTERM waits for the child before it exits 0.
	helpers["provider"] = func() {
		child := exec.Command(os.Args[0], os.Args[1:]...) //nolint:gosec,noctx // the test binary again
		child.Env = append(os.Environ(), helperEnv+"=sleep")
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		terms := make(chan os.Signal, 1)
		signal.Notify(terms, syscall.SIGTERM)
		if err := os.WriteFile(os.Getenv(pidEnv), []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
			os.Exit(2)
		}
		_, _ = fmt.Fprintln(os.Stdout, "ready")
		<-terms
		_ = child.Wait()
		os.Exit(0)
	}
	// daemon starts a child in a session of its own that keeps the
	// output open, then exits.
	helpers["daemon"] = func() {
		child := exec.Command(os.Args[0], os.Args[1:]...) //nolint:gosec,noctx // the test binary again
		child.Env = append(os.Environ(), helperEnv+"=sleep")
		child.Stdout = os.Stdout
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		if err := os.WriteFile(os.Getenv(pidEnv), []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
}

// gone reports whether no process has the ID, or leads the group, pid.
func gone(pid int, group bool) bool {
	if group {
		pid = -pid
	}
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// start starts s through Exec and waits for its first line.
func start(t *testing.T, s Spec) *process {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	s.Stdout = w
	p, err := Exec{}.Start(s)
	_ = w.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-p.(*process).cmd.Process.Pid, syscall.SIGKILL)
		_ = r.Close()
	})
	ready(t, r)
	return p.(*process)
}

func TestUnitProcessGroupEscalatesAndJoinsATermResistantChild(t *testing.T) {
	p := start(t, helper(t, "stubborn"))
	if err := p.Terminate(100*time.Millisecond, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	var exit *ExitError
	if err := p.Wait(); !errors.As(err, &exit) || exit.Code != -1 {
		t.Errorf("Wait = %v, want the kill", err)
	}
	if ws := p.cmd.ProcessState.Sys().(syscall.WaitStatus); ws.Signal() != syscall.SIGKILL {
		t.Errorf("ended by %v, want SIGKILL", ws.Signal())
	}
	if !gone(p.cmd.Process.Pid, true) {
		t.Error("the process group survived")
	}
}

func TestUnitTimeoutAndCancellationJoinAProviderDescendant(t *testing.T) {
	for _, cancellation := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancellation=%t", cancellation), func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "provider.pid")
			s := helper(t, "provider")
			s.Env = append(s.Env, pidEnv+"="+pidFile)
			s.Label = "apply"
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = r.Close() }()
			s.Stdout = w
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if !cancellation {
				s.Bound = time.Second
			}
			var leader *process
			starter := runnerFunc(func(s Spec) (Process, error) {
				p, err := Exec{}.Start(s)
				if err == nil {
					leader = p.(*process)
				}
				_ = w.Close()
				return p, err
			})
			done := make(chan error, 1)
			go func() { done <- Run(ctx, starter, s) }()
			ready(t, r)
			if cancellation {
				cancel()
			}
			err = <-done
			want := ErrBound
			if cancellation {
				want = context.Canceled
			}
			if !errors.Is(err, want) {
				t.Fatalf("Run = %v, want %v", err, want)
			}
			if code := leader.cmd.ProcessState.ExitCode(); code != 0 {
				t.Errorf("the command exited %d, want 0 after joining its child", code)
			}
			raw, err := repofiles.Read(t, pidFile)
			if err != nil {
				t.Fatal(err)
			}
			child, _ := strconv.Atoi(string(raw))
			if !gone(child, false) || !gone(leader.cmd.Process.Pid, true) {
				t.Error("the provider or the process group survived")
			}
		})
	}
}

// runnerFunc is a Runner from a function.
type runnerFunc func(Spec) (Process, error)

func (f runnerFunc) Start(s Spec) (Process, error) { return f(s) }

func TestUnitTerminateReportsAGroupThatSurvives(t *testing.T) {
	p := start(t, helper(t, "stubborn"))
	if err := p.Terminate(0, 0); !errors.Is(err, ErrNotTerminated) ||
		err.Error() != "the owned command process group did not terminate" {
		t.Errorf("Terminate without a grace = %v", err)
	}

	pidFile := filepath.Join(t.TempDir(), "daemon.pid")
	s := helper(t, "daemon")
	s.Env = append(s.Env, pidEnv+"="+pidFile)
	var sink strings.Builder
	s.Stdout = &sink
	d, err := Exec{}.Start(s)
	if err != nil {
		t.Fatal(err)
	}
	<-d.(*process).exited
	raw, err := repofiles.Read(t, pidFile)
	if err != nil {
		t.Fatal(err)
	}
	child, _ := strconv.Atoi(string(raw))
	defer func() { _ = syscall.Kill(child, syscall.SIGKILL) }()
	if err := d.Terminate(time.Second, 200*time.Millisecond); !errors.Is(err, ErrNotTerminated) {
		t.Errorf("Terminate with the output held open elsewhere = %v", err)
	}
}

func TestUnitInterruptionStopsAnOwnedCommand(t *testing.T) {
	ps := NewProcesses(Exec{})
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	s := helper(t, "sleep")
	s.Stdout = w
	p, err := ps.Start(s)
	_ = w.Close()
	if err != nil {
		t.Fatal(err)
	}
	ready(t, r)
	if err := ps.Cancel(); err != nil {
		t.Fatal(err)
	}
	leader := p.(*owned).Process.(*process)
	if ws := leader.cmd.ProcessState.Sys().(syscall.WaitStatus); ws.Signal() != syscall.SIGTERM {
		t.Errorf("ended by %v, want SIGTERM", ws.Signal())
	}
	if _, err := ps.Start(s); !errors.Is(err, ErrInterrupted) {
		t.Errorf("Start after Cancel = %v", err)
	}
}
