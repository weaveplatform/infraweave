package vcsplatformtest

import (
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// Runner implements command.Runner with a synchronous fixture callback.
type Runner func(command.Spec) error

func (r Runner) Start(spec command.Spec) (command.Process, error) {
	if err := r(spec); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	close(done)
	return process{done: done}, nil
}

type process struct{ done <-chan struct{} }

func (p process) Done() <-chan struct{}                      { return p.done }
func (process) Wait() error                                  { return nil }
func (process) Terminate(time.Duration, time.Duration) error { return nil }
