package managedcloudplatform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// labOrganization is the GitHub organization the teardown tests name.
const labOrganization = "run-org"

// finalizer is what a namespace held by a WorkerPool reports.
const finalizer = "Some content in the namespace has finalizers remaining: workers.infraweave.io/pool in 1 resource instances"

// router stands in for Terraform on every cloud at once: each command on
// a fixture root goes to the fake Terraform of the cloud whose stage it
// runs, read from its TF_DATA_DIR, so each cloud's provider reads back
// only its own resources, as a real cloud's does. Every command is
// recorded as "<cloud>/<stage> <verb>", the hosting deployment's and the
// run-sources stage's, which are the hosting environment's own, as
// "hosting <verb>" and "run-sources <verb>"; any other command goes to
// other.
type router struct {
	hosting string
	clouds  map[string]*fake.Terraform
	events  *events
	other   command.Runner

	mu sync.Mutex
	// slow is how long the destroy of each named stage runs before the
	// fake Terraform answers it, unless its bound terminates it first.
	slow map[string]time.Duration
	// bounds and ended are each destroyed stage's bound and when its
	// destroy ended, by name.
	bounds map[string]time.Duration
	ended  map[string]time.Time
}

// slowDestroy makes the destroy of the named stage run for d.
func (r *router) slowDestroy(name string, d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.slow == nil {
		r.slow = map[string]time.Duration{}
	}
	r.slow[name] = d
}

// destroyBounds are the bound each destroyed stage's destroy ran under.
func (r *router) destroyBounds() map[string]time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.bounds)
}

// destroyEnded is when the named stage's destroy ended, zero when it never
// ran.
func (r *router) destroyEnded(name string) time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ended[name]
}

// heldProcess is a destroy that answers once its hold passes, or exits -1
// when its bound terminates it first, as Terraform interrupted does.
type heldProcess struct {
	done, stop chan struct{}
	err        error
	once       sync.Once
}

func (p *heldProcess) Done() <-chan struct{} { return p.done }

func (p *heldProcess) Wait() error {
	<-p.done
	return p.err
}

func (p *heldProcess) Terminate(time.Duration, time.Duration) error {
	p.once.Do(func() { close(p.stop) })
	<-p.done
	return nil
}

func (r *router) Start(s command.Spec) (command.Process, error) {
	if len(s.Args) < 2 || !strings.HasPrefix(s.Args[0], "-chdir=") ||
		!slices.Contains(fake.RootKinds, filepath.Base(strings.TrimPrefix(s.Args[0], "-chdir="))) {
		if r.other == nil {
			return nil, fmt.Errorf("the router answers no %v", s.Args)
		}
		return r.other.Start(s) //nolint:wrapcheck // the stand-in's answer
	}
	stage := ""
	for _, kv := range s.Env {
		if v, ok := strings.CutPrefix(kv, "TF_DATA_DIR="); ok {
			stage = filepath.Dir(v)
		}
	}
	verb := s.Args[1]
	if verb == "state" && len(s.Args) > 2 {
		verb += " " + s.Args[2]
	}
	name, cloud := filepath.Base(stage), filepath.Base(filepath.Dir(stage))
	if name == "hosting" || name == string(capabilityprofile.RootRunSources) {
		cloud = r.hosting
	} else {
		name = cloud + "/" + name
	}
	r.events.add(name + " " + verb)
	tf, ok := r.clouds[cloud]
	if !ok {
		return nil, fmt.Errorf("no fake Terraform for %s", cloud)
	}
	if verb != "destroy" {
		return tf.Start(s) //nolint:wrapcheck // the stand-in's answer
	}
	r.mu.Lock()
	if r.bounds == nil {
		r.bounds, r.ended = map[string]time.Duration{}, map[string]time.Time{}
	}
	r.bounds[name] = s.Bound
	hold := r.slow[name]
	r.mu.Unlock()
	p := &heldProcess{done: make(chan struct{}), stop: make(chan struct{})}
	go func() {
		defer close(p.done)
		defer func() {
			r.mu.Lock()
			r.ended[name] = time.Now()
			r.mu.Unlock()
		}()
		select {
		case <-time.After(hold):
		case <-p.stop:
			p.err = &command.ExitError{Code: -1}
			return
		}
		answered, err := tf.Start(s)
		if err != nil {
			p.err = err
			return
		}
		p.err = answered.Wait()
	}()
	return p, nil
}

// teardownKube stands in for kubectl at teardown: it records each
// command as "kubectl <verb> <cloud>", the cloud read from its
// kubeconfig's directory, and answers through answer, or with exit 0 and
// no output.
type teardownKube struct {
	events *events
	mu     sync.Mutex
	calls  [][]string
	// unavailable makes every command fail to start, as a kubectl that is
	// not installed does.
	unavailable bool
	// answer answers one command: its exit status and standard output.
	answer func(cloud string, args []string) (int, string)
	// hold is how long each namespace deletion's command takes, and the
	// most deletions in flight at once.
	hold     time.Duration
	inFlight int
	most     int
}

func (k *teardownKube) Start(s command.Spec) (command.Process, error) {
	args := slices.Clone(s.Args)
	cloud := ""
	if len(args) > 1 && args[0] == "--kubeconfig" {
		cloud = filepath.Base(filepath.Dir(args[1]))
		args = args[2:]
	}
	k.mu.Lock()
	k.calls = append(k.calls, append([]string{cloud}, args...))
	unavailable, answer, hold := k.unavailable, k.answer, k.hold
	k.mu.Unlock()
	verb := ""
	if len(args) > 0 {
		verb = args[0]
	}
	k.events.add("kubectl " + verb + " " + cloud)
	if unavailable {
		return nil, exec.ErrNotFound
	}
	if hold > 0 && verb == "delete" {
		k.mu.Lock()
		k.inFlight++
		k.most = max(k.most, k.inFlight)
		k.mu.Unlock()
		<-time.After(hold)
		k.mu.Lock()
		k.inFlight--
		k.mu.Unlock()
	}
	code, out := 0, ""
	if answer != nil {
		code, out = answer(cloud, args)
	}
	if s.Stdout != nil {
		_, _ = s.Stdout.Write([]byte(out))
	}
	p := &process{done: make(chan struct{})}
	if code != 0 {
		p.err = &command.ExitError{Code: code}
	}
	close(p.done)
	return p, nil
}

func (k *teardownKube) recorded() [][]string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.calls)
}

func (k *teardownKube) set(change func(k *teardownKube)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	change(k)
}

// fakeExternal reads back resources outside the clouds from memory: each
// id answers present as many more times as present holds, -1 for ever,
// or fails with fail.
type fakeExternal struct {
	kind    string
	mu      sync.Mutex
	present map[string]int
	fail    map[string]error
	asked   []string
}

func newFakeExternal(kind string) *fakeExternal {
	return &fakeExternal{kind: kind, present: map[string]int{}, fail: map[string]error{}}
}

func (f *fakeExternal) Kind() string { return f.kind }

func (f *fakeExternal) Present(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, id)
	if err := f.fail[id]; err != nil {
		return false, err
	}
	switch n := f.present[id]; {
	case n < 0:
		return true, nil
	case n > 0:
		f.present[id] = n - 1
		return true, nil
	}
	return false, nil
}

func (f *fakeExternal) set(id string, present int, fail error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.present[id] = present
	f.fail[id] = fail
}

func (f *fakeExternal) questions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

// teardownRun is an attachment whose every cloud has its own fake cloud
// and fake Terraform, behind the router, with a teardown's stand-ins: the
// recording onboarder, kubectl and a reader outside the clouds.
type teardownRun struct {
	*attachment
	clouds    map[string]*fake.Cloud
	tf        map[string]*fake.Terraform
	providers map[string]*fake.Provider
	router    *router
	onboarder *recordingOnboarder
	teardown  *teardownKube
	external  *fakeExternal
	env       capabilityprofile.Environment
	progress  *syncBuffer
}

// syncBuffer is the teardown's progress output.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p) //nolint:wrapcheck // a buffer's write
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newTeardownRun(t *testing.T, options ...attachmentOption) *teardownRun {
	t.Helper()
	// The fake providers fetch a token when a job's token endpoint is set;
	// these tests never reach it.
	t.Setenv(ciidentity.RequestURLVariable, "")
	a := newAttachment(t, options...)
	env, err := a.platform.environment("aws")
	if err != nil {
		t.Fatal(err)
	}
	r := &teardownRun{
		attachment: a, clouds: map[string]*fake.Cloud{}, tf: map[string]*fake.Terraform{}, providers: map[string]*fake.Provider{},
		onboarder: &recordingOnboarder{events: a.events}, teardown: &teardownKube{events: a.events},
		external: newFakeExternal(KindGitHubRepository), env: env, progress: &syncBuffer{},
	}
	registry := &provider.Registry{}
	for _, cloud := range env.ManagedCloudPlatform.WorkerPoolClouds {
		fc := &fake.Cloud{Directory: t.TempDir()}
		r.clouds[cloud], r.tf[cloud], r.providers[cloud] = fc, &fake.Terraform{Cloud: fc}, fake.New(cloud, fc)
		registry.Register(r.providers[cloud])
	}
	r.router = &router{hosting: "aws", clouds: r.tf, events: a.events}
	a.engine.Processes = command.NewProcesses(r.router)
	a.platform.Providers = registry
	a.platform.Commands = r.router
	a.platform.Root, a.platform.Terraform = "repository", "terraform"
	a.platform.RunState = a.store
	a.platform.Onboarder = r.onboarder
	a.platform.Externals = []External{r.external}
	a.platform.Getenv = func(name string) string {
		if name == github.EnvOrganization {
			return labOrganization
		}
		return ""
	}
	a.platform.Environment = func(string) (capabilityprofile.Environment, error) { return r.env, nil }
	return r
}

// hostingVariables are the fixture hosting root's variables.
func (r *teardownRun) hostingVariables() map[string]any {
	return map[string]any{
		"ownership": r.engine.Journal.Ownership(), "provider_name": "fake",
		"domain_name": inputs.DomainName(r.owner, labZone), "operator_keys": []string{}, "image": serverImage,
	}
}

// host applies the hosting deployment and journals what host journals:
// the platform output and inventory, the issuer and the onboarding
// record, with the run's secrets written.
func (r *teardownRun) host(t *testing.T, record any) {
	t.Helper()
	st := stages.Stage{Role: capabilityprofile.RootHostingDeployment, Root: fake.Root(fake.RootHosting)}
	raw, err := r.engine.Apply(t.Context(), st, r.hostingVariables())
	if err != nil {
		t.Fatal(err)
	}
	inventory, err := r.engine.Output(t.Context(), st, "inventory")
	if err != nil {
		t.Fatal(err)
	}
	_, list, err := r.engine.Inventory(inventory)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reusedSecrets(r.directory); err != nil {
		t.Fatal(err)
	}
	onboarding, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.engine.Journal.RecordIssuer("aws", "https://issuer.example.test", func(c *journal.Cloud) {
		c.Platform, c.PlatformInventory, c.Onboarding = raw, list, onboarding
	}); err != nil {
		t.Fatal(err)
	}
}

// up hosts the deployment and attaches every worker pool cloud, then
// hands kubectl to the teardown's stand-in.
func (r *teardownRun) up(t *testing.T) {
	t.Helper()
	r.host(t, r.hosted.Record)
	if err := r.attach(t); err != nil {
		t.Fatal(err)
	}
	r.platform.Kube = r.teardown
}

// run is the testinfrastructure.Run of the run's directory.
func (r *teardownRun) run() testinfrastructure.Run {
	return testinfrastructure.Run{Directory: r.directory, Owner: r.owner, Progress: evidence.NewProgress(r.progress, &evidence.Redactor{})}
}

func (r *teardownRun) down(t *testing.T, o DownOptions) (journal.Cleanup, error) {
	t.Helper()
	r.platform.Kube = r.teardown
	return r.platform.DownWith(t.Context(), r.run(), o)
}

// left is every record the run's clouds still hold, as "<cloud> <kind>".
func (r *teardownRun) left(t *testing.T) []string {
	t.Helper()
	var out []string
	for cloud, fc := range r.clouds {
		records, err := fc.List()
		if err != nil {
			t.Fatal(err)
		}
		for _, rec := range records {
			out = append(out, cloud+" "+rec.Kind)
		}
	}
	slices.Sort(out)
	return out
}

// cloud decodes cloud's part of c.
func cloudOf(t *testing.T, c journal.Cleanup, cloud string) CloudCleanup {
	t.Helper()
	var cc CloudCleanup
	if err := json.Unmarshal(c.Clouds[cloud], &cc); err != nil {
		t.Fatalf("the cleanup of %s %s: %v", cloud, c.Clouds[cloud], err)
	}
	return cc
}

// written is the cleanup.json Down wrote.
func (r *teardownRun) written(t *testing.T) journal.Cleanup {
	t.Helper()
	var c journal.Cleanup
	raw, err := repofiles.Read(t, filepath.Join(r.directory, journal.CleanupFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

// rewriteJournal changes the run's journal on disk.
func (r *teardownRun) rewriteJournal(t *testing.T, change func(d *journal.Deployment)) {
	t.Helper()
	d, err := journal.Read(r.directory)
	if err != nil {
		t.Fatal(err)
	}
	change(d)
	if err := journal.Write(r.directory, d); err != nil {
		t.Fatal(err)
	}
}

// journalEntry appends an inventory entry to cloud's journal.
func (r *teardownRun) journalEntry(t *testing.T, cloud string, entry map[string]any) {
	t.Helper()
	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	r.rewriteJournal(t, func(d *journal.Deployment) { d.Clouds[cloud].Inventory = append(d.Clouds[cloud].Inventory, raw) })
}

// stagePath is the directory of cloud's stage of role.
func (r *teardownRun) stagePath(cloud string, role capabilityprofile.RootRole) string {
	return stages.Stage{Cloud: cloud, Role: role}.Directory(r.directory)
}

// sourcesID is the run's source repository's ID.
func (r *teardownRun) sourcesID() string {
	return labOrganization + "/" + journal.SourcesRepository(r.owner)
}

// destroys are the stages the router destroyed, in order.
func (r *teardownRun) destroys() []string {
	var out []string
	r.events.mu.Lock()
	defer r.events.mu.Unlock()
	for _, e := range r.events.list {
		if name, ok := strings.CutSuffix(e, " destroy"); ok {
			out = append(out, name)
		}
	}
	return out
}

// errorIs fails the test unless err is all of want.
func errorIs(t *testing.T, err error, want ...error) {
	t.Helper()
	for _, w := range want {
		if !errors.Is(err, w) {
			t.Errorf("error %v is not %v", err, w)
		}
	}
}
