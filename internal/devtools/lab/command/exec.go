package command

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Exec starts real processes, each leading a process group of its own.
type Exec struct{}

// Start starts s. The command writes to a pipe for each writer that is not
// a file, which a goroutine copies out, so a writer that fails is noticed
// while the command still runs.
func (Exec) Start(s Spec) (Process, error) {
	cmd := exec.Command(s.Path, s.Args...) //nolint:gosec,noctx // infraweave-lab runs the commands its caller names; Run owns cancellation
	cmd.Dir, cmd.Env, cmd.Stdin = s.Dir, s.Env, s.Stdin
	ownGroup(cmd)
	p := &process{cmd: cmd, exited: make(chan struct{}), drained: make(chan struct{}), done: make(chan struct{})}
	var ends []*os.File
	var copies []func()
	attach := func(w io.Writer) (io.Writer, error) {
		if f, ok := w.(*os.File); ok {
			return f, nil
		}
		r, pw, err := os.Pipe()
		if err != nil {
			return nil, fmt.Errorf("output pipe: %w", err)
		}
		ends = append(ends, r, pw)
		copies = append(copies, func() {
			if _, err := io.Copy(w, r); err != nil {
				p.fail(err)
			}
			_ = r.Close()
		})
		return pw, nil
	}
	closeAll := func() {
		for _, f := range ends {
			_ = f.Close()
		}
	}
	var err error
	if s.Stdout != nil {
		if cmd.Stdout, err = attach(s.Stdout); err != nil {
			closeAll()
			return nil, err
		}
	}
	if same(s.Stdout, s.Stderr) {
		cmd.Stderr = cmd.Stdout
	} else if s.Stderr != nil {
		if cmd.Stderr, err = attach(s.Stderr); err != nil {
			closeAll()
			return nil, err
		}
	}
	if err := cmd.Start(); err != nil {
		closeAll()
		return nil, fmt.Errorf("%w", err)
	}
	// The parent's write ends close now, so each copy ends when the last
	// process of the group holding one exits.
	for i := 1; i < len(ends); i += 2 {
		_ = ends[i].Close()
	}
	var copying sync.WaitGroup
	for _, c := range copies {
		copying.Go(c)
	}
	go func() {
		err := cmd.Wait()
		p.mu.Lock()
		p.waitErr = err
		p.mu.Unlock()
		close(p.exited)
	}()
	go func() {
		copying.Wait()
		close(p.drained)
		<-p.exited
		p.finish()
	}()
	return p, nil
}

// same reports whether a and b are one writer, as os/exec compares a
// command's Stdout and Stderr: a writer whose type cannot be compared is
// never the same as another.
func same(a, b io.Writer) (equal bool) {
	if a == nil || b == nil {
		return false
	}
	defer func() {
		if recover() != nil {
			equal = false
		}
	}()
	return a == b
}

// process is a command Exec started.
type process struct {
	cmd *exec.Cmd
	// exited is closed once the command is reaped, drained once its output
	// is copied, and done once both are or its output failed.
	exited, drained, done chan struct{}
	once                  sync.Once

	mu      sync.Mutex
	outErr  error
	waitErr error
}

func (p *process) fail(err error) {
	p.mu.Lock()
	if p.outErr == nil {
		p.outErr = err
	}
	p.mu.Unlock()
	p.finish()
}

func (p *process) finish() { p.once.Do(func() { close(p.done) }) }

func (p *process) Done() <-chan struct{} { return p.done }

func (p *process) Wait() error {
	<-p.done
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.outErr != nil {
		return p.outErr
	}
	var exit *exec.ExitError
	if errors.As(p.waitErr, &exit) {
		return &ExitError{Code: exit.ExitCode()}
	}
	return p.waitErr
}

// gone waits up to budget for the command to be reaped and its output
// copied, once its group is gone.
func (p *process) gone(budget time.Duration) error {
	timer := time.NewTimer(budget)
	defer timer.Stop()
	for _, c := range []<-chan struct{}{p.exited, p.drained} {
		select {
		case <-c:
		case <-timer.C:
			return ErrNotTerminated
		}
	}
	return nil
}
