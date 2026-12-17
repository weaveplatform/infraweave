package command

import (
	"errors"
	"sync"
)

// Processes is the set of commands a capability profile run owns: a Runner that tracks
// each command it starts until it is done, so an interruption terminates
// them together before cleanup runs destroy against the same state.
type Processes struct {
	runner    Runner
	mu        sync.Mutex
	active    map[*owned]struct{}
	cancelled bool
}

// NewProcesses tracks the commands r starts.
func NewProcesses(r Runner) *Processes {
	return &Processes{runner: r, active: map[*owned]struct{}{}}
}

// owned is a started command and the graces its Spec gives.
type owned struct {
	Process
	spec Spec
}

// Start starts s through the runner, or returns ErrInterrupted once
// Cancel has run.
func (ps *Processes) Start(s Spec) (Process, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.cancelled {
		return nil, ErrInterrupted
	}
	p, err := ps.runner.Start(s)
	if err != nil {
		return nil, err //nolint:wrapcheck // Run names the command
	}
	o := &owned{Process: p, spec: s}
	ps.active[o] = struct{}{}
	go func() {
		<-p.Done()
		ps.mu.Lock()
		delete(ps.active, o)
		ps.mu.Unlock()
	}()
	return o, nil
}

// Cancel refuses every later Start and terminates every command still
// running, each with its Spec's graces, and returns their errors.
func (ps *Processes) Cancel() error {
	ps.mu.Lock()
	ps.cancelled = true
	running := make([]*owned, 0, len(ps.active))
	for o := range ps.active {
		running = append(running, o)
	}
	ps.mu.Unlock()
	errs := make([]error, len(running))
	var wg sync.WaitGroup
	for i, o := range running {
		wg.Go(func() {
			grace, kill := o.spec.graces()
			errs[i] = o.Terminate(grace, kill)
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}
