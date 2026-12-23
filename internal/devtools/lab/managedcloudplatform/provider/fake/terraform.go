package fake

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// TerraformVersion is the version the fake reports: a stable release, as
// terraform.Version requires.
const TerraformVersion = "1.14.0"

// The files the fake keeps: the stage's state, at the path init's
// -backend-config names, and the backend record init leaves in the data
// directory, which terraform.Stage reads back.
const (
	stateFile   = "terraform.tfstate"
	backendFile = "terraform.tfstate"
)

// Terraform is a command.Runner that stands in for Terraform on the
// fixture roots: it answers version, init, plan, apply, output, state
// list, show and destroy as terraform.Stage issues them, writing and
// removing the root's resource in Cloud and keeping a state file in the
// stage's directory whose show answer names the owner the variables
// file gives. As Terraform does, state list fails on a remote backend
// that holds no state. Faults are programmed by FailApply, FailDestroy,
// BlockApply and LeaveBehind, and a root's backend block by
// DeclareBackend.
type Terraform struct {
	Cloud *Cloud

	mu       sync.Mutex
	fail     map[string]bool
	failing  map[string][]string
	failGone map[string]bool
	blocked  map[string]chan struct{}
	leave    map[string]bool
	backends map[string]string
	ran      []string
}

// state is the fake's state file.
type state struct {
	Root      string          `json:"root"`
	Variables json.RawMessage `json:"variables"`
	Address   string          `json:"address,omitempty"`
	Record    *Record         `json:"record,omitempty"`
	Outputs   map[string]any  `json:"outputs"`
}

// plan is the fake's saved plan file.
type plan struct {
	Root      string          `json:"root"`
	Variables json.RawMessage `json:"variables"`
}

// FailApply makes every apply of the root kind fail after it creates its
// resource, as the fixture roots' fail variable does.
func (t *Terraform) FailApply(rootKind string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.fail == nil {
		t.fail = map[string]bool{}
	}
	t.fail[rootKind] = true
}

// FailNextApplies makes the next applies of the root kind, one for each of
// outputs, print it as Terraform's output and fail after they create
// their resource.
func (t *Terraform) FailNextApplies(rootKind string, outputs ...string) {
	t.failNext("apply "+rootKind, outputs)
}

// FailNextDestroys makes the next destroys of the root kind, one for each
// of outputs, print it and fail before they remove anything.
func (t *Terraform) FailNextDestroys(rootKind string, outputs ...string) {
	t.failNext("destroy "+rootKind, outputs)
}

func (t *Terraform) failNext(verb string, outputs []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.failing == nil {
		t.failing = map[string][]string{}
	}
	t.failing[verb] = append(t.failing[verb], outputs...)
}

// nextFailure is the failure verb's next run was given, nil for none.
func (t *Terraform) nextFailure(c call, verb string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	next := t.failing[verb]
	if len(next) == 0 {
		return nil
	}
	t.failing[verb] = next[1:]
	_, _ = fmt.Fprintln(c.stderr, next[0])
	return &command.ExitError{Code: 1}
}

// FailDestroy makes every destroy of the root kind fail before it removes
// anything, leaving the state as it was.
func (t *Terraform) FailDestroy(rootKind string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.failGone == nil {
		t.failGone = map[string]bool{}
	}
	t.failGone[rootKind] = true
}

// BlockApply makes every apply of the root kind wait, before it creates
// anything, until release is called or the command is terminated.
func (t *Terraform) BlockApply(rootKind string) (release func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.blocked == nil {
		t.blocked = map[string]chan struct{}{}
	}
	ch := make(chan struct{})
	t.blocked[rootKind] = ch
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			delete(t.blocked, rootKind)
			t.mu.Unlock()
			close(ch)
		})
	}
}

// DeclareBackend makes the root kind declare a backend block of type
// backend in place of the fixture roots' backend "local"; empty declares
// none.
func (t *Terraform) DeclareBackend(rootKind, backend string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.backends == nil {
		t.backends = map[string]string{}
	}
	t.backends[rootKind] = backend
}

// LeaveBehind makes a destroy succeed while the resource of kind stays.
func (t *Terraform) LeaveBehind(kind string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.leave == nil {
		t.leave = map[string]bool{}
	}
	t.leave[kind] = true
}

// Ran is every command the fake answered, as "<root kind> <verb>", or
// "version".
func (t *Terraform) Ran() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.ran...)
}

// call is one command, parsed.
type call struct {
	root, kind, verb string
	args             []string
	stage, dataDir   string
	// organization is TF_VAR_organization, which the run-sources root
	// reads.
	organization   string
	stdout, stderr io.Writer
}

// Start answers s. An apply BlockApply holds returns at once with a
// process that ends when it is released or terminated.
func (t *Terraform) Start(s command.Spec) (command.Process, error) {
	c := call{args: s.Args, stdout: writer(s.Stdout), stderr: writer(s.Stderr)}
	args := s.Args
	if len(args) > 0 && strings.HasPrefix(args[0], "-chdir=") {
		c.root = strings.TrimPrefix(args[0], "-chdir=")
		c.kind = filepath.Base(c.root)
		args = args[1:]
	}
	if len(args) == 0 {
		return finished(c.fail("no Terraform command")), nil
	}
	c.verb = args[0]
	if c.verb == "state" && len(args) > 1 {
		c.verb = "state " + args[1]
	}
	c.args = args
	for _, kv := range s.Env {
		if v, ok := strings.CutPrefix(kv, "TF_DATA_DIR="); ok {
			c.dataDir, c.stage = v, filepath.Dir(v)
		}
		if v, ok := strings.CutPrefix(kv, "TF_VAR_organization="); ok {
			c.organization = v
		}
	}
	t.mu.Lock()
	if c.verb == "version" {
		t.ran = append(t.ran, "version")
	} else {
		t.ran = append(t.ran, c.kind+" "+c.verb)
	}
	block := t.blocked[c.kind]
	t.mu.Unlock()
	if c.verb == "apply" && block != nil {
		p := &process{done: make(chan struct{}), stop: make(chan struct{})}
		go func() {
			select {
			case <-block:
				p.err = t.answer(c)
			case <-p.stop:
				p.err = &command.ExitError{Code: -1}
			}
			close(p.done)
		}()
		return p, nil
	}
	return finished(t.answer(c)), nil
}

func (t *Terraform) answer(c call) error {
	if c.verb == "version" {
		_, _ = fmt.Fprintf(c.stdout, `{"terraform_version":%q,"platform":"fake"}`+"\n", TerraformVersion)
		return nil
	}
	if _, ok := required[c.kind]; !ok {
		return c.fail(fmt.Sprintf("%q is not a fixture root", c.kind))
	}
	if c.stage == "" {
		return c.fail("no TF_DATA_DIR names the stage's data directory")
	}
	switch c.verb {
	case "init":
		return t.init(c)
	case "plan":
		return t.plan(c)
	case "apply":
		return t.apply(c)
	case "output":
		return t.output(c)
	case "state list":
		return t.stateList(c)
	case "show":
		return t.show(c)
	case "destroy":
		return t.destroy(c)
	}
	return c.fail(fmt.Sprintf("the fake does not answer %q", c.verb))
}

// init records the backend the root declares, as Terraform does: the
// local backend at the path -backend-config names, or a backend of the
// type DeclareBackend gives. A root that declares none records nothing.
func (t *Terraform) init(c call) error {
	t.mu.Lock()
	declared, ok := t.backends[c.kind]
	t.mu.Unlock()
	if !ok {
		declared = "local"
	}
	config := map[string]string{}
	switch declared {
	case "":
		return nil
	case "local":
		statePath := c.flag("backend-config=path")
		if statePath == "" {
			return nil
		}
		config["path"] = statePath
	}
	record := map[string]any{"backend": map[string]any{"type": declared, "config": config}}
	if err := writeJSON(filepath.Join(c.dataDir, backendFile), record); err != nil {
		return c.fail(err.Error())
	}
	_, _ = fmt.Fprintln(c.stdout, "Terraform has been successfully initialized!")
	return nil
}

func (t *Terraform) plan(c call) error {
	var raw []byte
	if file := c.flag("var-file"); file != "" {
		b, err := os.ReadFile(file) //nolint:gosec // the stage's own variables file
		if err != nil {
			return c.fail(err.Error())
		}
		raw = b
	}
	_, missing, err := parseVariables(c.kind, raw)
	if err != nil {
		return c.fail(err.Error())
	}
	if len(missing) > 0 {
		return c.fail("No value for required variable: " + strings.Join(missing, ", "))
	}
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	if err := writeJSON(c.flag("out"), plan{Root: c.kind, Variables: raw}); err != nil {
		return c.fail(err.Error())
	}
	_, _ = fmt.Fprintln(c.stdout, "Plan: 1 to add, 0 to change, 0 to destroy.")
	return nil
}

func (t *Terraform) apply(c call) error {
	var p plan
	raw, err := os.ReadFile(c.args[len(c.args)-1]) //nolint:gosec // the stage's own plan
	if err == nil {
		err = json.Unmarshal(raw, &p)
	}
	if err != nil || p.Root != c.kind {
		return c.fail("the saved plan is not this root's")
	}
	v, _, err := parseVariables(c.kind, p.Variables)
	if err != nil {
		return c.fail(err.Error())
	}
	v.Organization = c.organization
	a, err := apply(c.kind, v)
	if err != nil {
		return c.fail(err.Error())
	}
	if err := t.Cloud.Put(a.Record); err != nil {
		return c.fail(err.Error())
	}
	st := state{Root: c.kind, Variables: p.Variables, Address: a.Address, Record: &a.Record, Outputs: a.Outputs}
	if err := writeJSON(filepath.Join(c.stage, stateFile), st); err != nil {
		return c.fail(err.Error())
	}
	t.mu.Lock()
	fail := t.fail[c.kind]
	t.mu.Unlock()
	if err := t.nextFailure(c, "apply "+c.kind); err != nil {
		return err
	}
	if fail || v.Fail {
		return c.fail("local-exec provisioner error: Error running command 'exit 1': exit status 1.")
	}
	_, _ = fmt.Fprintln(c.stdout, "Apply complete! Resources: 1 added, 0 changed, 0 destroyed.")
	return nil
}

// readState returns the stage's state; a stage never applied has none.
// remote reports whether init recorded a backend other than local.
func (c call) remote() bool {
	raw, err := os.ReadFile(filepath.Join(c.dataDir, backendFile)) //nolint:gosec // the stage's own backend record
	if err != nil {
		return false
	}
	var record struct {
		Backend struct {
			Type string `json:"type"`
		} `json:"backend"`
	}
	return json.Unmarshal(raw, &record) == nil && record.Backend.Type != "local"
}

func (c call) readState() (state, bool, error) {
	raw, err := os.ReadFile(filepath.Join(c.stage, stateFile)) //nolint:gosec // the stage's own state
	if errors.Is(err, fs.ErrNotExist) {
		return state{}, false, nil
	}
	if err != nil {
		return state{}, false, err //nolint:wrapcheck // printed as the command's failure
	}
	var st state
	if err := json.Unmarshal(raw, &st); err != nil {
		return state{}, false, err //nolint:wrapcheck // printed as the command's failure
	}
	return st, true, nil
}

// output prints one output's value, or every output with its value, as
// terraform output -json does.
func (t *Terraform) output(c call) error {
	st, _, err := c.readState()
	if err != nil {
		return c.fail(err.Error())
	}
	name := ""
	if last := c.args[len(c.args)-1]; !strings.HasPrefix(last, "-") && last != "output" {
		name = last
	}
	var v any
	if name == "" {
		all := map[string]any{}
		for k, value := range st.Outputs {
			all[k] = map[string]any{"sensitive": false, "value": value}
		}
		v = all
	} else {
		value, ok := st.Outputs[name]
		if !ok {
			return c.fail(fmt.Sprintf("Output %q not found", name))
		}
		v = value
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return c.fail(err.Error())
	}
	_, _ = c.stdout.Write(append(raw, '\n'))
	return nil
}

// noStateFile is what Terraform's state list writes, in colour and with
// no "Error:" prefix, for a remote backend that holds no state object.
const noStateFile = "\x1b[31mNo state file was found!\n\n" +
	"State management commands require a state file. Run this command\n" +
	"in a directory where Terraform has been run or use the -state flag\n" +
	"to point the command to a specific state location.\x1b[0m\x1b[0m\n"

func (t *Terraform) stateList(c call) error {
	st, found, err := c.readState()
	if err != nil {
		return c.fail(err.Error())
	}
	if !found && c.remote() {
		_, _ = fmt.Fprint(c.stderr, noStateFile)
		return &command.ExitError{Code: 1}
	}
	if st.Record != nil {
		_, _ = fmt.Fprintln(c.stdout, st.Address)
	}
	return nil
}

// show prints the state's one resource with its labels, where
// terraform.Stage.VerifyStateOwner finds the owner.
func (t *Terraform) show(c call) error {
	st, _, err := c.readState()
	if err != nil {
		return c.fail(err.Error())
	}
	resources := []any{}
	if st.Record != nil {
		name := strings.TrimPrefix(st.Address, "terraform_data.")
		resources = append(resources, map[string]any{
			"address": st.Address, "mode": "managed", "type": "terraform_data", "name": name,
			"values": map[string]any{"input": map[string]any{"labels": st.Record.Labels}},
		})
	}
	raw, err := json.Marshal(map[string]any{"values": map[string]any{"root_module": map[string]any{"resources": resources}}})
	if err != nil {
		return c.fail(err.Error())
	}
	_, _ = c.stdout.Write(append(raw, '\n'))
	return nil
}

func (t *Terraform) destroy(c call) error {
	st, ok, err := c.readState()
	if err != nil {
		return c.fail(err.Error())
	}
	if !ok || st.Record == nil {
		_, _ = fmt.Fprintln(c.stdout, "No changes. No objects need to be destroyed.")
		return nil
	}
	t.mu.Lock()
	leave, refuse := t.leave[st.Record.Kind], t.failGone[c.kind]
	t.mu.Unlock()
	if err := t.nextFailure(c, "destroy "+c.kind); err != nil {
		return err
	}
	if refuse {
		return c.fail("deleting " + st.Address + ": the fixture root refuses the destroy")
	}
	if !leave {
		if err := t.Cloud.Remove(st.Record.Kind, st.Record.ID); err != nil {
			return c.fail(err.Error())
		}
	}
	st.Record, st.Address, st.Outputs = nil, "", map[string]any{}
	if err := writeJSON(filepath.Join(c.stage, stateFile), st); err != nil {
		return c.fail(err.Error())
	}
	_, _ = fmt.Fprintln(c.stdout, "Destroy complete! Resources: 1 destroyed.")
	return nil
}

// flag returns the value of -name=value in the call's arguments.
func (c call) flag(name string) string {
	for _, a := range c.args {
		if v, ok := strings.CutPrefix(a, "-"+name+"="); ok {
			return v
		}
	}
	return ""
}

// fail prints message as Terraform prints an error and exits 1.
func (c call) fail(message string) error {
	_, _ = fmt.Fprintf(c.stderr, "\nError: %s\n\n", message)
	return &command.ExitError{Code: 1}
}

func writer(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

// process is a fake command: done once it has answered.
type process struct {
	done, stop chan struct{}
	err        error
	once       sync.Once
}

func finished(err error) *process {
	p := &process{done: make(chan struct{}), err: err}
	close(p.done)
	return p
}

func (p *process) Done() <-chan struct{} { return p.done }

func (p *process) Wait() error {
	<-p.done
	return p.err
}

// Terminate stops a blocked apply before it creates anything.
func (p *process) Terminate(time.Duration, time.Duration) error {
	p.once.Do(func() {
		if p.stop != nil {
			close(p.stop)
		}
	})
	<-p.done
	return nil
}
