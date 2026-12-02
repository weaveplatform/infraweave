//go:build unix

package command

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// groupPoll is how often Terminate probes whether a group has gone.
const groupPoll = 50 * time.Millisecond

// ownGroup starts cmd leading a process group of its own, which the
// processes it starts join, so a provider that outlives Terraform is
// terminated with it.
func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// Terminate signals the group SIGTERM and waits up to grace for it to go,
// then SIGKILL and up to killGrace, so no process of the command still
// runs when a caller starts destroy against the same state.
func (p *process) Terminate(grace, killGrace time.Duration) error {
	pid := p.cmd.Process.Pid
	for _, step := range []struct {
		signal syscall.Signal
		budget time.Duration
	}{{syscall.SIGTERM, grace}, {syscall.SIGKILL, killGrace}} {
		if err := syscall.Kill(-pid, step.signal); errors.Is(err, syscall.ESRCH) {
			return p.gone(killGrace)
		}
		deadline := time.Now().Add(step.budget)
		for time.Now().Before(deadline) {
			// Darwin can answer EPERM while the group's leader exits; only
			// ESRCH shows that the group is gone.
			if err := syscall.Kill(-pid, 0); errors.Is(err, syscall.ESRCH) {
				return p.gone(killGrace)
			}
			time.Sleep(groupPoll)
		}
	}
	return ErrNotTerminated
}
