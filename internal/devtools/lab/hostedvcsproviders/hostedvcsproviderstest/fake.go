package hostedvcsproviderstest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/deps"
)

// API is a fake of a provider's API, which the contract drives. Its
// handler answers the calls the provider makes: listing, reading and
// deleting repositories, and the readiness a container answers on.
type API interface {
	http.Handler
	// Create makes a repository called name exist, as the provider's
	// root or an earlier run makes one.
	Create(name string)
	// Destroy deletes the repository called name as the root's destroy
	// does: a provider that keeps deleted repositories keeps it.
	Destroy(name string)
	// Exists reports whether anything of the repository called name is
	// left, wherever the provider keeps it.
	Exists(name string) bool
	// Linger makes the repository called name, once deleted, still
	// answer the provider's next reads reads of it, as a provider that
	// deletes asynchronously does.
	Linger(name string, reads int)
}

// Hooks is an API whose provider keeps hooks apart from repositories,
// which a readback finds by the URL they deliver to.
type Hooks interface {
	// Hook makes a hook that delivers to url exist.
	Hook(url string)
	// Hooked reports how many hooks deliver to url.
	Hooked(url string) int
}

// faults answers the next calls with a server error before they reach
// the fake: the transient answers a provider's service gives.
type faults struct {
	mu     sync.Mutex
	next   []int
	served []string
	h      http.Handler
	// refuseAt is the request, counted from refuse, answered 403.
	refuseAt, counted int
	refusedOne        bool
	// unreachable, when set, reports whether the API's server is gone:
	// each request then has its connection closed unanswered, as a
	// container that no longer runs refuses it.
	unreachable func() bool
}

// refuse answers the nth request from now 403.
func (f *faults) refuse(n int) {
	f.mu.Lock()
	f.refuseAt, f.counted, f.refusedOne = n, 0, false
	f.mu.Unlock()
}

// refused reports whether a request was refused.
func (f *faults) refused() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.refusedOne
}

func (f *faults) fail(statuses ...int) {
	f.mu.Lock()
	f.next = append(f.next, statuses...)
	f.mu.Unlock()
}

func (f *faults) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	gone := f.unreachable
	f.mu.Unlock()
	if gone != nil && gone() {
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			_ = conn.Close()
		}
		return
	}
	f.mu.Lock()
	f.served = append(f.served, r.Method+" "+r.URL.Path)
	status := 0
	if len(f.next) > 0 {
		status, f.next = f.next[0], f.next[1:]
	}
	if f.refuseAt > 0 {
		f.counted++
		if f.counted == f.refuseAt {
			status, f.refusedOne = http.StatusForbidden, true
		}
	}
	f.mu.Unlock()
	if status != 0 {
		http.Error(w, "fault", status)
		return
	}
	f.h.ServeHTTP(w, r)
}

// Events records what a run did, in order, across the fakes: "docker run",
// "terraform apply", "go test ...", "tunnel open" and the like.
type Events struct {
	mu   sync.Mutex
	list []string
}

// Add records event.
func (e *Events) Add(event string) {
	e.mu.Lock()
	e.list = append(e.list, event)
	e.mu.Unlock()
}

// All are the events recorded, in order.
func (e *Events) All() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.list)
}

// Commands stands in for docker, terraform, go and git: a run's
// containers, its Terraform state and its source contract. An apply
// creates the run's repositories on the API and a destroy destroys them.
// An init keeps a stage's state where Terraform keeps it: at the
// -backend-config path, recorded in the data directory, for a root that
// declares backend "local", and beside the root for one that declares no
// backend, which ignores that path.
type Commands struct {
	tb  testing.TB
	api API
	// Events records each command.
	Events *Events
	// Hooks has the first apply leave a hook in the state, as a failed
	// gherkin feature scenario leaves one on a root with repository hooks.
	Hooks bool
	// FailApply holds the Terraform failures the next applies print.
	FailApply []string
	// LoseOnFailure has a failing apply write the state and still create
	// the run's second repository, as a create whose read straight after
	// it found nothing leaves it on the service and out of the state.
	LoseOnFailure bool
	// Planned holds the variables of each plan, in order.
	Planned []map[string]any
	// Fail is the exit code of each command, by its program and first
	// argument ("docker run", "terraform destroy", "go test"), that fails.
	Fail map[string]int
	// Gateway is what docker inspect prints.
	Gateway string

	mu         sync.Mutex
	containers map[string]bool
	stages     map[string]*stage
	specs      []command.Spec
}

// stage is the fake Terraform state of one stage directory.
type stage struct {
	// state is the file the stage's applies write.
	state     string
	variables map[string]any
	applied   bool
	// applies counts the applies that passed: the first applies the
	// root, and the fake then holds a hook a failed gherkin feature scenario left, which
	// the next apply, the detach, removes.
	applies int
}

// variable is the string variable called name of the stage's last plan.
func (st *stage) variable(name string) string {
	s, _ := st.variables[name].(string)
	return s
}

// NewCommands returns the fake commands of a run against api, recording
// into e.
func NewCommands(tb testing.TB, api API, e *Events, hooks bool) *Commands {
	return &Commands{tb: tb, api: api, Events: e, Hooks: hooks, Fail: map[string]int{}, Gateway: "172.17.0.1", containers: map[string]bool{}, stages: map[string]*stage{}}
}

func (c *Commands) Start(s command.Spec) (command.Process, error) {
	c.mu.Lock()
	c.specs = append(c.specs, s)
	c.mu.Unlock()
	out, errOut := writer(s.Stdout), writer(s.Stderr)
	if code := c.failing(s); code != 0 {
		_, _ = fmt.Fprintln(out, "Error: the fake fails this command")
		p := &process{done: make(chan struct{}), err: &command.ExitError{Code: code}}
		close(p.done)
		return p, nil
	}
	var code int
	switch filepath.Base(s.Path) {
	case "docker":
		code = c.docker(s.Args, out)
	case "terraform":
		code = c.terraform(s, out)
	case "go":
		c.Events.Add("go " + strings.Join(s.Args[:min(5, len(s.Args))], " "))
		_, _ = fmt.Fprintln(out, "--- PASS")
	case "git":
		if slices.Contains(s.Args, "rev-parse") {
			_, _ = fmt.Fprintln(out, strings.Repeat("a", 40))
		}
	default:
		_, _ = fmt.Fprintf(errOut, "unknown command %s\n", s.Path)
		code = 127
	}
	p := &process{done: make(chan struct{})}
	if code != 0 {
		p.err = &command.ExitError{Code: code}
	}
	close(p.done)
	return p, nil
}

// failing returns the exit code Fail sets for s's command, or 0.
func (c *Commands) failing(s command.Spec) int {
	key := filepath.Base(s.Path)
	if len(s.Args) > 0 {
		verb := s.Args[0]
		if key == "terraform" && strings.HasPrefix(verb, "-") && len(s.Args) > 1 {
			verb = s.Args[1]
		}
		key += " " + verb
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Fail[key]
}

func writer(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}
	return w
}

func (c *Commands) docker(args []string, out io.Writer) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch args[0] {
	case "version":
		_, _ = fmt.Fprintln(out, "29.0.0")
	case "run":
		name := args[slices.Index(args, "--name")+1]
		c.containers[name] = true
		c.Events.Add("docker run")
		_, _ = fmt.Fprintln(out, strings.Repeat("c", 64))
	case "ps":
		name := strings.TrimSuffix(strings.TrimPrefix(args[len(args)-1], "name=^"), "$")
		if c.containers[name] {
			_, _ = fmt.Fprintln(out, strings.Repeat("c", 12))
		}
	case "rm":
		delete(c.containers, args[len(args)-1])
		c.Events.Add("docker rm")
	case "inspect":
		_, _ = fmt.Fprintln(out, c.Gateway)
	}
	return 0
}

func flagValue(args []string, name string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "-"+name+"="); ok {
			return v
		}
	}
	return ""
}

func (c *Commands) terraform(s command.Spec, out io.Writer) int {
	if s.Args[0] == "version" {
		_, _ = fmt.Fprintf(out, `{"terraform_version":%q}`+"\n", deps.Terraform.Version)
		return 0
	}
	dir := ""
	for _, kv := range s.Env {
		if v, ok := strings.CutPrefix(kv, "TF_DATA_DIR="); ok {
			dir = filepath.Dir(v)
		}
	}
	c.mu.Lock()
	st := c.stages[dir]
	if st == nil {
		st = &stage{}
		c.stages[dir] = st
	}
	c.mu.Unlock()
	verb := s.Args[1]
	c.Events.Add("terraform " + verb)
	switch verb {
	case "init":
		state, err := initialize(c.tb, s, dir)
		if err != nil {
			_, _ = fmt.Fprintf(out, "Error: %v\n", err)
			return 1
		}
		st.state = state
	case "plan":
		st.variables = nil
		if err := journal.ReadJSON(flagValue(s.Args, "var-file"), &st.variables); err != nil {
			_, _ = fmt.Fprintf(out, "Error: %v\n", err)
			return 1
		}
		c.mu.Lock()
		c.Planned = append(c.Planned, st.variables)
		c.mu.Unlock()
		if err := os.WriteFile(flagValue(s.Args, "out"), []byte("plan"), 0o600); err != nil {
			return 1
		}
	case "apply":
		c.mu.Lock()
		var failure string
		if len(c.FailApply) > 0 {
			failure, c.FailApply = c.FailApply[0], c.FailApply[1:]
		}
		c.mu.Unlock()
		if failure != "" {
			if c.LoseOnFailure {
				c.api.Create(hostedvcsproviders.Names(st.variable("suffix"))[1])
				st.applied = true
				_ = os.WriteFile(st.state, []byte("{}"), 0o600)
			}
			_, _ = fmt.Fprintln(out, failure)
			return 1
		}
		for _, name := range hostedvcsproviders.Names(st.variable("suffix")) {
			c.api.Create(name)
		}
		st.applied = true
		st.applies++
		if err := os.WriteFile(st.state, []byte("{}"), 0o600); err != nil {
			_, _ = fmt.Fprintf(out, "Error: %v\n", err)
			return 1
		}
	case "output":
		names := hostedvcsproviders.Names(st.variable("suffix"))
		values := map[string]map[string]string{}
		for k, v := range map[string]string{
			"namespace": "tests", "repository": names[0], "other": names[1], "host": "https://localhost", "user": "x-token-auth", "token": "integration-token",
		} {
			values[k] = map[string]string{"value": v}
		}
		_ = json.NewEncoder(out).Encode(values)
	case "state":
		if st.applied {
			_, _ = fmt.Fprintln(out, "terraform_data.owner")
			if c.Hooks && st.applies == 1 {
				_, _ = fmt.Fprintln(out, "fake_hook.run[0]")
			}
		}
	case "show":
		_, _ = fmt.Fprintf(out, `{"values":{"root_module":{"resources":[{"mode":"managed","type":"terraform_data","values":{"input":{%q:%q}}}]}}}`+"\n",
			journal.OwnerLabel, st.variable("owner"))
	case "destroy":
		for _, name := range hostedvcsproviders.Names(st.variable("suffix")) {
			c.api.Destroy(name)
		}
		st.applied = false
	}
	return 0
}

// localBackend matches a root's backend "local" block.
var localBackend = regexp.MustCompile(`(?m)^\s*backend\s+"local"\s*\{`)

// initialize initializes the root s names for the stage in dir and
// returns the file its state is kept in.
func initialize(tb testing.TB, s command.Spec, dir string) (string, error) {
	tb.Helper()
	root := flagValue(s.Args, "chdir")
	files, err := filepath.Glob(filepath.Join(root, "*.tf"))
	if err != nil {
		return "", fmt.Errorf("read the root %s: %w", root, err)
	}
	declared := false
	for _, f := range files {
		b, err := repofiles.Read(tb, f)
		if err != nil {
			return "", fmt.Errorf("read the root %s: %w", root, err)
		}
		declared = declared || localBackend.Match(b)
	}
	path := flagValue(s.Args, "backend-config=path")
	if !declared || path == "" {
		return filepath.Join(root, terraform.StateFile), nil
	}
	data := filepath.Join(dir, terraform.DataDirectory)
	if err := os.MkdirAll(data, 0o700); err != nil {
		return "", fmt.Errorf("the data directory: %w", err)
	}
	recorded := map[string]any{"backend": map[string]any{"type": "local", "config": map[string]string{"path": path}}}
	if err := journal.WriteJSON(filepath.Join(data, terraform.BackendFile), recorded); err != nil {
		return "", fmt.Errorf("record the backend: %w", err)
	}
	return path, nil
}

// Ran returns the specs of the commands the fake ran whose path's base
// name is base.
func (c *Commands) Ran(base string) []command.Spec {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []command.Spec
	for _, s := range c.specs {
		if filepath.Base(s.Path) == base {
			out = append(out, s)
		}
	}
	return out
}

// Running are the containers the fake runs.
func (c *Commands) Running() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for name, up := range c.containers {
		if up {
			out = append(out, name)
		}
	}
	return out
}

type process struct {
	done chan struct{}
	err  error
}

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

// Tunnels stands in for the quick tunnel.
type Tunnels struct {
	// Events records each open and stop.
	Events *Events
	// Public is the URL an open tunnel has.
	Public string
	// Fail fails Open.
	Fail error
	// Log is the cloudflared log a failed Open leaves in its session;
	// empty leaves none, as a session that never started does.
	Log string

	mu   sync.Mutex
	open map[string]bool
}

// Open opens a tunnel with its session in dir.
func (t *Tunnels) Open(_ context.Context, dir, _ string) (string, func(context.Context) error, error) {
	if t.Fail != nil {
		if t.Log != "" {
			if err := os.WriteFile(filepath.Join(dir, tunnel.LogFile), []byte(t.Log), 0o600); err != nil {
				return "", nil, fmt.Errorf("log: %w", err)
			}
		}
		return "", nil, t.Fail
	}
	t.mu.Lock()
	if t.open == nil {
		t.open = map[string]bool{}
	}
	t.open[dir] = true
	t.mu.Unlock()
	t.Events.Add("tunnel open")
	if err := os.WriteFile(filepath.Join(dir, "session.json"), []byte("{}"), 0o600); err != nil {
		return "", nil, fmt.Errorf("session: %w", err)
	}
	return t.Public, func(ctx context.Context) error { return t.Stop(ctx, dir) }, nil
}

// Stop stops the tunnel whose session is in dir.
func (t *Tunnels) Stop(_ context.Context, dir string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.open[dir] {
		t.Events.Add("tunnel stop")
	}
	delete(t.open, dir)
	return nil
}

// Opened is how many tunnels are open.
func (t *Tunnels) Opened() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.open)
}

// Store is the repositories of a fake API, which a provider's fake
// serves. With Bin set, a deleted repository waits in a recycle bin until
// it is purged, as Azure DevOps keeps one.
type Store struct {
	Bin bool

	mu     sync.Mutex
	repos  []string
	binned []string
	hooks  []string
	linger map[string]int
}

// Create makes a repository called name exist.
func (s *Store) Create(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(s.repos, name) {
		s.repos = append(s.repos, name)
	}
}

// Destroy deletes the repository called name.
func (s *Store) Destroy(name string) { s.Delete(name) }

// Delete deletes the repository called name, into the bin with Bin set,
// and reports whether it existed.
func (s *Store) Delete(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.Index(s.repos, name)
	if i < 0 {
		return false
	}
	s.repos = slices.Delete(s.repos, i, i+1)
	if s.Bin {
		s.binned = append(s.binned, name)
	}
	return true
}

// Purge deletes the binned repository called name for good, and reports
// whether it was binned.
func (s *Store) Purge(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.Index(s.binned, name)
	if i < 0 {
		return false
	}
	s.binned = slices.Delete(s.binned, i, i+1)
	return true
}

// Exists reports whether the repository called name exists or is binned.
func (s *Store) Exists(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.repos, name) || slices.Contains(s.binned, name)
}

// Has reports whether the repository called name exists outside the bin,
// as the provider's API answers a read of it: a deleted repository that
// lingers still answers.
func (s *Store) Has(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Contains(s.repos, name) {
		return true
	}
	if s.linger[name] > 0 {
		s.linger[name]--
		return true
	}
	return false
}

// Linger makes the repository called name, once deleted, still answer the
// next reads calls of Has.
func (s *Store) Linger(name string, reads int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.linger == nil {
		s.linger = map[string]int{}
	}
	s.linger[name] = reads
}

// Repositories are the repositories outside the bin, in creation order.
func (s *Store) Repositories() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.repos)
}

// Binned are the repositories in the bin.
func (s *Store) Binned() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.binned)
}

// AddHook makes a hook that delivers to url exist.
func (s *Store) AddHook(url string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hooks = append(s.hooks, url)
}

// HookCount reports how many hooks deliver to url.
func (s *Store) HookCount(url string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, h := range s.hooks {
		if h == url {
			n++
		}
	}
	return n
}

// HookList are the hooks' URLs, by index.
func (s *Store) HookList() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.hooks)
}

// Unhook deletes the hook at index i and reports whether there was one.
func (s *Store) Unhook(i int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i < 0 || i >= len(s.hooks) || s.hooks[i] == "" {
		return false
	}
	s.hooks[i] = ""
	return true
}

// Page returns the page of items of the given size, counted from 1.
func Page[T any](items []T, page, size int) []T {
	start := (page - 1) * size
	if page < 1 || size < 1 || start >= len(items) {
		return []T{}
	}
	return items[start:min(len(items), start+size)]
}
