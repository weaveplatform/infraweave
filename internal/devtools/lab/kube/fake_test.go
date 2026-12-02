package kube_test

import (
	"io"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// call is one command the fake ran: its executable, its arguments after
// kubectl's --kubeconfig, and its standard input.
type call struct {
	path, kubeconfig string
	args             []string
	stdin            string
}

func (c call) String() string { return strings.Join(c.args, " ") }

// reply is how the fake answers a call: its output and exit status, an
// error from Start, or a command that never ends.
type reply struct {
	stdout, stderr string
	code           int
	start          error
	hang           bool
}

// fake stands in for kubectl and docker.
type fake struct {
	mu     sync.Mutex
	calls  []call
	answer func(call) reply
}

func (f *fake) Start(s command.Spec) (command.Process, error) {
	c := call{path: s.Path, args: s.Args}
	if len(c.args) >= 2 && c.args[0] == "--kubeconfig" {
		c.kubeconfig, c.args = c.args[1], c.args[2:]
	}
	if s.Stdin != nil {
		raw, _ := io.ReadAll(s.Stdin)
		c.stdin = string(raw)
	}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
	r := reply{}
	if f.answer != nil {
		r = f.answer(c)
	}
	if r.start != nil {
		return nil, r.start
	}
	p := &process{done: make(chan struct{})}
	if r.hang {
		return p, nil
	}
	if s.Stdout != nil {
		_, _ = io.WriteString(s.Stdout, r.stdout)
	}
	if s.Stderr != nil {
		_, _ = io.WriteString(s.Stderr, r.stderr)
	}
	if r.code != 0 {
		p.err = &command.ExitError{Code: r.code}
	}
	close(p.done)
	return p, nil
}

// lines are the calls the fake ran, each as its joined arguments.
func (f *fake) lines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = c.String()
	}
	return out
}

type process struct {
	done chan struct{}
	err  error
	once sync.Once
}

func (p *process) Done() <-chan struct{} { return p.done }
func (p *process) Wait() error           { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error {
	p.once.Do(func() {
		select {
		case <-p.done:
		default:
			close(p.done)
		}
	})
	return nil
}
