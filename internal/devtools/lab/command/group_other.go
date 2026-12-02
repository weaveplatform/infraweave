//go:build !unix

package command

import (
	"errors"
	"os"
	"os/exec"
	"time"
)

// ownGroup leaves cmd as it is: this system has no process groups to
// signal.
func ownGroup(*exec.Cmd) {}

// Terminate kills the command alone and waits up to grace and killGrace
// for it to be reaped and its output copied: this system has no process
// group to signal, and the processes the command started are not stopped.
func (p *process) Terminate(grace, killGrace time.Duration) error {
	if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return errors.Join(ErrNotTerminated, err)
	}
	return p.gone(grace + killGrace)
}
