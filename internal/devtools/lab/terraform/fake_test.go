package terraform_test

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// call is one command the fake ran.
type call struct {
	args []string
	env  []string
}

// verb is the Terraform command of a call, after -chdir: state list is
// two words.
func (c call) verb() string {
	if c.args[1] == "state" {
		return "state " + c.args[2]
	}
	return c.args[1]
}

// fake stands in for Terraform: answer writes a command's output and
// returns its exit status, or -1 for a command that never ends.
type fake struct {
	mu     sync.Mutex
	calls  []call
	answer func(args []string, stdout, stderr io.Writer) int
}

func (f *fake) Start(s command.Spec) (command.Process, error) {
	f.mu.Lock()
	f.calls = append(f.calls, call{args: s.Args, env: s.Env})
	f.mu.Unlock()
	p := &process{done: make(chan struct{})}
	code := 0
	if f.answer != nil {
		code = f.answer(s.Args, writer(s.Stdout), writer(s.Stderr))
	}
	if code < 0 {
		return p, nil
	}
	if code > 0 {
		p.err = &command.ExitError{Code: code}
	}
	close(p.done)
	return p, nil
}

func writer(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// verbs are the Terraform commands the fake ran, in order.
func (f *fake) verbs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = c.verb()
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

// flag returns the value of the argument -name=value in args.
func flag(args []string, name string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "-"+name+"="); ok {
			return v
		}
	}
	panic(fmt.Sprintf("no -%s in %v", name, args))
}
