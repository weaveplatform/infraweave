package terraform_test

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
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
// returns its exit status, or -1 for a command that never ends. An init
// that passes records the local backend its -backend-config path names
// in the data directory, as Terraform does for a root that declares
// backend "local"; recorded, when set, is what it records instead, and
// "none" records nothing, as for a root that declares no backend.
type fake struct {
	mu       sync.Mutex
	calls    []call
	answer   func(args []string, stdout, stderr io.Writer) int
	recorded string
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
	if code == 0 && len(s.Args) > 1 && s.Args[1] == "init" {
		if err := f.record(s); err != nil {
			code = 9
		}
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

// record writes the backend an init of s records in its data directory.
func (f *fake) record(s command.Spec) error {
	var path string
	for _, a := range s.Args {
		if v, ok := strings.CutPrefix(a, "-backend-config=path="); ok {
			path = v
		}
	}
	if f.recorded == "none" || (path == "" && f.recorded == "") {
		return nil
	}
	body := f.recorded
	if body == "" {
		b, err := json.Marshal(map[string]any{"backend": map[string]any{"type": "local", "config": map[string]string{"path": path}}})
		if err != nil {
			return err
		}
		body = string(b)
	}
	var data string
	for _, kv := range s.Env {
		if v, ok := strings.CutPrefix(kv, "TF_DATA_DIR="); ok {
			data = v
		}
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(data, "terraform.tfstate"), []byte(body), 0o600)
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
