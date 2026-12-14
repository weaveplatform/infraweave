package stages

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

const owner = "iw-lab-0123456789abcdef0123456789abcdef"

// wait bounds every wait of a test for something the code under test does
// in another goroutine; a test that waits this long has failed.
const wait = 10 * time.Second

// changes broadcasts every change of a value tests wait on: each change
// closes the channel waiters hold and hands out a new one.
type changes struct {
	ch chan struct{}
}

// changed returns the channel the next change closes; the caller holds
// the lock of the value it watches.
func (c *changes) changed() <-chan struct{} {
	if c.ch == nil {
		c.ch = make(chan struct{})
	}
	return c.ch
}

// notify closes the channel of the waiters; the caller holds the lock.
func (c *changes) notify() {
	if c.ch != nil {
		close(c.ch)
		c.ch = nil
	}
}

// waitUntil waits for changes of a value until cond, read under lock,
// holds, failing the test after wait.
func waitUntil(t *testing.T, what string, mu *sync.Mutex, c *changes, cond func() bool) {
	t.Helper()
	timeout := time.After(wait)
	for {
		mu.Lock()
		ok, next := cond(), c.changed()
		mu.Unlock()
		if ok {
			return
		}
		select {
		case <-next:
		case <-timeout:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// events is the order in which the run's providers and Terraform acted,
// shared by the recorder and every counting provider.
type events struct {
	mu      sync.Mutex
	list    []string
	changes changes
}

func (e *events) add(s string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list = append(e.list, s)
	e.changes.notify()
}

func (e *events) all() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.list...)
}

// waitFor waits until event has happened.
func (e *events) waitFor(t *testing.T, event string) {
	t.Helper()
	waitUntil(t, event, &e.mu, &e.changes, func() bool { return slices.Contains(e.list, event) })
}

// started is one Terraform command the recorder started: its spec, and
// the stage's journal status, read from disk, at the moment it started.
type started struct {
	spec   command.Spec
	status string
}

// recorder is the fake Terraform with every command it starts recorded,
// and each apply announced on applies once it has started.
type recorder struct {
	*fake.Terraform
	events *events
	// journal, when set, is the run directory whose journal each start reads
	// the stage's status from; only a test with one writer sets it.
	journal string
	mu      sync.Mutex
	started []started
	applies chan string
}

func (r *recorder) Start(s command.Spec) (command.Process, error) {
	verb := s.Args[1]
	r.events.add(filepath.Base(strings.TrimPrefix(s.Args[0], "-chdir=")) + " " + verb)
	status := ""
	if r.journal != "" {
		d, err := journal.Read(r.journal)
		if err != nil {
			return nil, err //nolint:wrapcheck // the test reports the journal's own error
		}
		cloud, role, _ := strings.Cut(strings.TrimSuffix(s.Label, " "+verb), " ")
		status = d.Clouds[cloud].Stages[role]
	}
	r.mu.Lock()
	r.started = append(r.started, started{spec: s, status: status})
	r.mu.Unlock()
	p, err := r.Terraform.Start(s)
	if err == nil && verb == "apply" {
		r.applies <- s.Label
	}
	return p, err //nolint:wrapcheck // the fake's own error
}

// verb returns every command of verb the recorder started, in order.
func (r *recorder) verb(verb string) []started {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []started
	for _, s := range r.started {
		if s.spec.Args[1] == verb {
			out = append(out, s)
		}
	}
	return out
}

// counting is a fake provider whose every Refresh is an event. With hold
// set, a refresh that succeeds is recorded as started and then waits for
// its context to end before it is recorded as ended.
type counting struct {
	*fake.Provider
	events *events
	hold   bool
}

func (c counting) Refresh(ctx context.Context) error {
	err := c.Provider.Refresh(ctx)
	if err != nil {
		c.events.add("refresh " + c.ID() + " failed")
		return err //nolint:wrapcheck // the fake's own error
	}
	c.events.add("refresh " + c.ID())
	if c.hold {
		<-ctx.Done()
		c.events.add("refresh " + c.ID() + " ended")
	}
	return nil
}

// syncBuffer is the progress output, read while stages write it.
type syncBuffer struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	changes changes
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.changes.notify()
	return b.buf.Write(p) //nolint:wrapcheck // a buffer's write
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// waitFor waits until the output holds text.
func (b *syncBuffer) waitFor(t *testing.T, text string) {
	t.Helper()
	waitUntil(t, text, &b.mu, &b.changes, func() bool { return strings.Contains(b.buf.String(), text) })
}

// run is an engine over the fake cloud for the hosting environment
// clouds[0] and worker pool clouds clouds, with a journal listing the
// hosting deployment and every cloud's worker cluster.
type run struct {
	engine    *Engine
	cloud     *fake.Cloud
	terraform *recorder
	providers map[string]*fake.Provider
	events    *events
	progress  *syncBuffer
	stages    []Stage
	store     *store
}

func newRun(t *testing.T, clouds ...string) *run {
	t.Helper()
	// The fake providers fetch a token when a job's token endpoint is set;
	// these tests never reach it.
	t.Setenv(ciidentity.RequestURLVariable, "")
	directory := t.TempDir()
	fc := &fake.Cloud{Directory: t.TempDir()}
	ev := &events{}
	rec := &recorder{Terraform: &fake.Terraform{Cloud: fc}, events: ev, applies: make(chan string, 16)}
	r := &run{cloud: fc, terraform: rec, providers: map[string]*fake.Provider{}, events: ev, progress: &syncBuffer{}, store: &store{Directory: runstate.Directory(t.TempDir())}}
	providers := make([]provider.Provider, 0, len(clouds))
	r.stages = []Stage{hostingStage()}
	for _, c := range clouds {
		p := fake.New(c, fc)
		r.providers[c] = p
		providers = append(providers, counting{Provider: p, events: ev})
		r.stages = append(r.stages, clusterStage(c))
	}
	d := &journal.Deployment{
		Owner: owner, HostingEnvironment: clouds[0], Terraform: "terraform", WorkflowRun: "local",
		Parallelism: 2, CleanupSeconds: 600, ExpiresAt: time.Now().Add(time.Hour),
	}
	j, err := Create(t.Context(), directory, d, r.stages, r.store)
	if err != nil {
		t.Fatal(err)
	}
	redactor := &evidence.Redactor{}
	r.engine = &Engine{
		Terraform: "terraform", Root: "repository", Directory: directory,
		Processes: command.NewProcesses(rec), Journal: j, Providers: providers, Store: r.store,
		Bounds:   capabilityprofile.Bounds{ProvisionSeconds: 1200},
		Progress: evidence.NewProgress(r.progress, redactor), Redactor: redactor,
	}
	return r
}

func hostingStage() Stage {
	return Stage{Role: capabilityprofile.RootHostingDeployment, Root: fake.Root(fake.RootHosting)}
}

func clusterStage(cloud string) Stage {
	return Stage{Cloud: cloud, Role: capabilityprofile.RootWorkerCluster, Root: fake.Root(fake.RootCluster)}
}

// variables are what each fixture root requires.
func (r *run) variables(st Stage) map[string]any {
	ownership := journal.Ownership{Owner: owner, HostingEnvironment: r.engine.Journal.HostingEnvironment(), Labels: map[string]string{}}
	if st.Role == capabilityprofile.RootHostingDeployment {
		return map[string]any{
			"ownership": ownership, "provider_name": "fake", "domain_name": "lab.example.test",
			"operator_keys": []string{}, "idp": map[string]any{}, "idp_image": "dex", "image": "server",
		}
	}
	return map[string]any{
		"ownership": ownership, "cloud": map[string]string{"provider": st.Cloud},
		"cluster_id": st.Cloud + "-cluster", "name": "lab-workers", "endpoint": "https://cluster.example.test",
		"ca_certificate": "ca",
	}
}

func (r *run) apply(ctx context.Context, st Stage) error {
	_, err := r.engine.Apply(ctx, st, r.variables(st))
	return err
}

// statuses reads every stage's status back from the journal on disk.
func (r *run) statuses(t *testing.T) map[string]map[string]string {
	t.Helper()
	d, err := journal.Read(r.engine.Directory)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]string{}
	for name, c := range d.Clouds {
		out[name] = c.Stages
	}
	return out
}

// nextApply waits for the next apply the recorder starts.
func (r *run) nextApply(t *testing.T) string {
	t.Helper()
	select {
	case label := <-r.terraform.applies:
		return label
	case <-time.After(wait):
		t.Fatal("no apply started")
		return ""
	}
}

// store is the directory store with every Put recorded as an event,
// "put <key>", once events is set; a Put of a key with the suffix refuse fails, and backend,
// when set, replaces the directory store's local backend.
type store struct {
	runstate.Directory
	events  *events
	mu      sync.Mutex
	refuse  string
	backend func(key, directory string) []string
}

var errRefused = errors.New("the store refuses the key")

func (s *store) Put(ctx context.Context, key string, data []byte) error {
	s.mu.Lock()
	refuse := s.refuse
	s.mu.Unlock()
	if refuse != "" && strings.HasSuffix(key, refuse) {
		s.event("refused " + key)
		return errRefused
	}
	s.event("put " + key)
	return s.Directory.Put(ctx, key, data) //nolint:wrapcheck // the directory store's own error
}

func (s *store) Backend(key, directory string) ([]string, error) {
	if s.backend != nil {
		return s.backend(key, directory), nil
	}
	return s.Directory.Backend(key, directory) //nolint:wrapcheck // the directory store's own error
}

// refuseKeys makes every later Put of a key ending in suffix fail.
func (s *store) refuseKeys(suffix string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse = suffix
}

func (s *store) event(e string) {
	s.mu.Lock()
	ev := s.events
	s.mu.Unlock()
	if ev != nil {
		ev.add(e)
	}
}

// trace records every later Put among ev.
func (s *store) trace(ev *events) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = ev
}
