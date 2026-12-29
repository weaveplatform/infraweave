package managedcloudplatform

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// ReadbackInterval is the wait between two readbacks of a cloud or of a
// resource outside the clouds. AWS's tag search lists a deleted resource
// for minutes, so the readback asks again rather than trusting one
// answer, and a shorter interval only spends API calls on the lag.
const ReadbackInterval = 15 * time.Second

// destroyKey names the stages one destroy bound applies to: a role on a
// cloud, or on every cloud with no bound of its own when cloud is empty.
type destroyKey struct {
	role  capabilityprofile.RootRole
	cloud string
}

// gcpWorkerClusterDestroyBound bounds the destroy of gcp's worker cluster,
// a regional GKE cluster whose node pool, cluster, router and NAT, subnet
// and network go one after another: more than 28 minutes in a live run. No
// bound is longer, so it sets LongestTeardown, and so the cleanupSeconds each environment.yaml must reach.
const gcpWorkerClusterDestroyBound = 40 * time.Minute

// destroyBounds bound each stage's destroy, sized from the destroys of
// live runs: a worker pool deployment 19 seconds; worker clusters
// 4m58s on aws and 6m49s on azure, and gcp's as its own bound says; the
// aws hosting deployment 5m43s, where its README allows 10 to 15 minutes
// and the gcp one's about 10; the azure one about 27 minutes, 25m29s
// of them its Container Apps environment, which Azure deletes in one
// operation; the run-sources stage 7 seconds. Each leaves room above the
// slowest seen, and a worker cluster on a cloud without its own bound takes
// gcp's, the longest. A destroy past its bound is stuck, and waiting longer
// only spends the cleanup bound the other stages need.
var destroyBounds = map[destroyKey]time.Duration{
	{capabilityprofile.RootWorkerPoolDeployment, ""}:   10 * time.Minute,
	{capabilityprofile.RootWorkerCluster, "aws"}:       15 * time.Minute,
	{capabilityprofile.RootWorkerCluster, "azure"}:     20 * time.Minute,
	{capabilityprofile.RootWorkerCluster, "gcp"}:       gcpWorkerClusterDestroyBound,
	{capabilityprofile.RootWorkerCluster, ""}:          gcpWorkerClusterDestroyBound,
	{capabilityprofile.RootHostingDeployment, "azure"}: 40 * time.Minute,
	{capabilityprofile.RootHostingDeployment, ""}:      25 * time.Minute,
}

// teardownOverhead is what a teardown spends outside its longest destroy:
// the owner checks, about 2.5 minutes in live runs, the added stages and
// the pool deployments, seconds each, and the readbacks, the reads
// outside the clouds and the runner, about a minute.
const teardownOverhead = 5 * time.Minute

// LongestTeardown is the longest a teardown takes when its slowest stage
// uses its whole destroy bound: the overhead and that bound, since the
// clusters and the hosting deployment go side by side. Each cloud hosting
// environment's cleanupSeconds holds it, and the reaper's bound holds it
// and the direct deletes and readback after it.
func LongestTeardown() time.Duration {
	return teardownOverhead + slices.Max(slices.Collect(maps.Values(destroyBounds)))
}

// addedDestroyBound bounds the destroy of a stage of an added role, the
// run-sources, credential-federation and version-control-provider stages
// among them, each a handful of API objects.
const addedDestroyBound = 5 * time.Minute

// destroyBound is the bound of the destroy of the stage of role under
// cloud.
func destroyBound(role capabilityprofile.RootRole, cloud string) time.Duration {
	if b, ok := destroyBounds[destroyKey{role, cloud}]; ok {
		return b
	}
	if b, ok := destroyBounds[destroyKey{role, ""}]; ok {
		return b
	}
	return addedDestroyBound
}

// The statuses a teardown writes into a cloud's setup record. Removed is
// a setup whose objects were read back as gone; AbandonedWithCluster is
// one whose removal could not be verified, which went with its cluster
// because the cleanup was told to abandon it.
const (
	SetupRemoved              = "removed"
	SetupAbandonedWithCluster = "abandoned-with-cluster"
)

// The ways a teardown's offboarding ends, which cleanup.json records as
// the platform's offboarding. Unreachable and failed fail the cleanup.
const (
	Offboarded        = "offboarded"
	NeverOnboarded    = "never-onboarded"
	Unreachable       = "unreachable"
	SkippedResumed    = "skipped-resumed"
	OffboardingFailed = "failed"
	// PlatformDestroyed is a repeated cleanup after one whose offboarding
	// failed and whose hosting deployment was destroyed: the organizations
	// went with the platform's database, and nothing answers a sign-in.
	PlatformDestroyed = "platform-destroyed"
)

// The outcomes a readback records for a resource. Borrowed is a resource
// the run uses and does not own, which is neither destroyed nor counted;
// unknown is an answer that could not be read, which never passes.
const (
	Absent   = "absent"
	Present  = "present"
	Borrowed = "borrowed"
	Unknown  = "unknown"
)

var (
	// ErrCleanup is returned by Down for a cleanup that did not verify
	// that nothing the run owns remains.
	ErrCleanup = errors.New("the managed cloud platform cleanup could not verify absence")
	// ErrNoRunState is returned by Down without a run-state store, which
	// every stage's backend and saved state come from.
	ErrNoRunState = errors.New("no run-state store is configured")
)

// DownOptions change what Down does. Down from a run directory takes none;
// a cleanup from a fresh process sets Resumed, and the reaper, which
// nobody retries after, sets AbandonSetup.
type DownOptions struct {
	// Resumed skips offboarding, which signs in with credentials that
	// only the run's own directory holds; the hosting
	// deployment's destroy removes the organizations' database anyway. A
	// journal that Resume rebuilt is resumed without it.
	Resumed bool
	// AbandonSetup destroys a worker cluster whose setup removal cannot be
	// verified, recording the setup as abandoned with its cluster.
	AbandonSetup bool
}

// CloudCleanup is one cloud's part of cleanup.json: what became of each of
// its stages, its setup and its readback.
type CloudCleanup struct {
	Stages   map[string]terraform.Destroyed `json:"stages"`
	Setup    *SetupCleanup                  `json:"setup,omitempty"`
	Readback *Readback                      `json:"readback,omitempty"`
	Passed   bool                           `json:"passed"`
	Error    string                         `json:"error,omitempty"`
}

// SetupCleanup is what became of a cloud's setup: none, removed or
// abandoned-with-cluster, and what it held.
type SetupCleanup struct {
	State          string `json:"state"`
	Namespace      string `json:"namespace,omitempty"`
	NamespaceOwned bool   `json:"namespaceOwned,omitempty"`
	Secrets        int    `json:"secrets,omitempty"`
	// FinalizersRemoved names the WorkerPools whose cleanup finalizer the
	// teardown removed once the hosting deployment was destroyed, because
	// their controller had not released them within the bound.
	FinalizersRemoved []string `json:"finalizersRemoved,omitempty"`
	Error             string   `json:"error,omitempty"`
}

// Readback is a cloud's last readback: each check, each journalled
// inventory entry's outcome, whether every check read absent and, when
// not, why.
type Readback struct {
	Checks    []Check            `json:"checks"`
	Inventory []InventoryOutcome `json:"inventory"`
	Passed    bool               `json:"passed"`
	Reason    string             `json:"reason,omitempty"`
}

// Check is one check of a readback: the owner search, the cluster, the
// resources of kinds no owner search lists, or the readback itself when
// it could not be read.
type Check struct {
	Check     string `json:"check"`
	Outcome   string `json:"outcome"`
	Remaining int    `json:"remaining,omitempty"`
	// Unjournalled names what an owner search lists that no inventory
	// entry names, each as its kind and ID, separated by ", ": the
	// inventory's outcomes cannot show it. A string keeps Check
	// comparable.
	Unjournalled string `json:"unjournalled,omitempty"`
	Error        string `json:"error,omitempty"`
}

// InventoryOutcome is one journalled inventory entry as a readback found
// it.
type InventoryOutcome struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Owned     bool   `json:"owned"`
	Lifecycle string `json:"lifecycle"`
	Outcome   string `json:"outcome"`
}

// Down removes everything the run in r.Directory owns, with no options.
func (p *Platform) Down(ctx context.Context, r testinfrastructure.Run) (journal.Cleanup, error) {
	return p.DownWith(ctx, r, DownOptions{})
}

// DownWith removes everything the run in r.Directory owns and reads it
// back, within one deadline of the journal's cleanup bound, in this
// order: the test GitHub App's webhook, parked from every cleanup journal
// a gherkin feature scenario left in the run directory; the stages of roles outside the
// four the hosting and worker stages apply, the run-sources stage among
// them, last applied first; each worker pool cloud's pool deployment, at
// most the bound's parallelism at once; then, side by side, each worker
// pool cloud's setup and cluster and then its readback, at most the
// bound's parallelism at once, and the platform's offboarding and its
// hosting deployment; the hosting cloud's readback; what the run owns
// outside the clouds; and the runner's identity provider and services.
// Each destroy runs within its role's destroyBound or the time left,
// whichever is shorter. Each failure is recorded and the rest still run.
// Only a cleanup that passed removes the run's
// private files and its run state. It always writes cleanup.json, which
// a workflow prints and uploads and which so names no account, and
// returns an error wrapping ErrCleanup when the cleanup did not pass.
func (p *Platform) DownWith(ctx context.Context, r testinfrastructure.Run, o DownOptions) (journal.Cleanup, error) {
	t, err := p.openTeardown(ctx, r, o)
	if err != nil {
		c := journal.Cleanup{Owner: r.Owner, Error: err.Error()}
		return c, writeCleanup(r.Directory, &c, err)
	}
	// A cleanup that passes removes the secrets the redactor reads.
	public := p.publicRedactor(r.Directory, t.d)
	c, err := t.run(ctx)
	if err != nil {
		c.Error = t.e.Redactor.Scrub(err.Error())
		err = fmt.Errorf("%w: %w", ErrCleanup, public.ScrubError(err))
	}
	c, cerr := publicCleanup(public, c)
	return c, writeCleanup(r.Directory, &c, errors.Join(err, cerr))
}

// writeCleanup writes c as the run's cleanup.json, passed exactly when err
// is nil, and returns err with any failure to write it.
func writeCleanup(directory string, c *journal.Cleanup, err error) error {
	c.Passed = err == nil
	if err != nil && !errors.Is(err, ErrCleanup) {
		err = fmt.Errorf("%w: %w", ErrCleanup, err)
	}
	if werr := journal.WriteJSON(filepath.Join(directory, journal.CleanupFile), c); werr != nil {
		c.Passed = false
		return errors.Join(err, fmt.Errorf("%w: cleanup record: %w", ErrCleanup, werr))
	}
	return err
}

// teardown is one Down: the run's journal and the engine its stages are
// destroyed through, and what it found so far.
type teardown struct {
	p        *Platform
	r        testinfrastructure.Run
	o        DownOptions
	j        *journal.Journal
	d        *journal.Deployment
	e        *stages.Engine
	m        *capabilityprofile.ManagedCloudPlatform
	owner    string
	resumed  bool
	deadline time.Time
	// externals are the readers of what the run owns outside the clouds,
	// by kind.
	externals map[string]External

	mu     sync.Mutex
	clouds map[string]*CloudCleanup
	// refused holds each entry outside the clouds that this process never
	// saw present before its stage was to be destroyed, and why.
	refused map[string]string
	// stopped holds each worker pool cloud whose pool deployment step
	// stopped its teardown.
	stopped map[string]bool
	// hostingDone is closed once the hosting deployment's destroy has
	// ended, and hostingDestroyed then says whether it destroyed it; nil
	// while no destroy is under way, which never counts as destroyed.
	hostingDone      chan struct{}
	hostingDestroyed bool
}

// openTeardown reads the journal in r.Directory, refuses one of another
// kind or owner, and builds the engine the teardown destroys through, its
// deadline the journal's cleanup bound from now. A journal without a
// bound or parallelism takes the hosting environment's.
func (p *Platform) openTeardown(ctx context.Context, r testinfrastructure.Run, o DownOptions) (*teardown, error) {
	j, err := journal.Open(r.Directory)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCleanup, err)
	}
	d := j.Value()
	if d.Kind != journal.KindManagedCloudPlatform {
		return nil, fmt.Errorf("%w: the journal is of kind %q, not %s", ErrCleanup, d.Kind, journal.KindManagedCloudPlatform)
	}
	if r.Owner != "" && r.Owner != d.Owner {
		return nil, fmt.Errorf("%w: %w: the journal names owner %s, not %s", ErrCleanup, terraform.ErrOwner, d.Owner, r.Owner)
	}
	store, err := p.openStore(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCleanup, err)
	}
	m, err := p.managedCloudPlatform(d.HostingEnvironment)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCleanup, err)
	}
	b := m.Bounds
	if d.CleanupSeconds > 0 {
		b.CleanupSeconds = d.CleanupSeconds
	}
	if d.Parallelism > 0 {
		b.Parallelism = d.Parallelism
	}
	if b.CleanupSeconds <= 0 {
		return nil, fmt.Errorf("%w: neither the journal nor %s names a cleanup bound", ErrCleanup, d.HostingEnvironment)
	}
	redactor := d.Redactor()
	if s, err := readSecrets(r.Directory); err == nil {
		s.redact(redactor)
	}
	p.redactAdminToken(redactor)
	t := &teardown{
		p: p, r: r, o: o, j: j, d: d, m: m, owner: d.Owner, resumed: o.Resumed || d.Resumed,
		deadline: time.Now().Add(time.Duration(b.CleanupSeconds) * time.Second),
		e: &stages.Engine{
			Terraform: p.terraformPath(), Root: p.Root, Directory: r.Directory, Processes: command.NewProcesses(p.commands()),
			Journal: j, Providers: p.runProviders(d), Bounds: b, Progress: r.Progress, Redactor: redactor, Store: store, Env: p.stageEnv,
		},
		externals: map[string]External{}, clouds: map[string]*CloudCleanup{}, refused: map[string]string{}, stopped: map[string]bool{},
	}
	for _, x := range p.externals() {
		t.externals[x.Kind()] = x
	}
	for cloud := range d.Clouds {
		t.clouds[cloud] = &CloudCleanup{Stages: map[string]terraform.Destroyed{}}
	}
	return t, nil
}

// runProviders are the registered providers of the clouds d's journal
// names, in cloud order: an engine without them starts Terraform without
// the clouds' credentials.
func (p *Platform) runProviders(d *journal.Deployment) []provider.Provider {
	var out []provider.Provider
	for _, cloud := range slices.Sorted(maps.Keys(d.Clouds)) {
		if pr, err := p.providers().Lookup(cloud); err == nil {
			out = append(out, pr)
		}
	}
	return out
}

// run is the teardown in its order; see DownWith.
func (t *teardown) run(ctx context.Context) (journal.Cleanup, error) {
	c := journal.Cleanup{Owner: t.owner}
	t.line(t.d.HostingEnvironment, "cleanup: "+strings.Join(slices.Sorted(maps.Keys(t.d.Clouds)), ", ")+
		" within "+evidence.Duration(time.Until(t.deadline)))
	// Each destroy renews the credentials as it starts, but a readback can
	// wait out a lagging owner search for most of the cleanup bound, and a
	// cloud CLI that starts a session from a token file older than its
	// token's few minutes is refused.
	stopRefresh := t.e.KeepFresh(ctx)
	defer stopRefresh()
	all, unresolved := t.stages()
	if err := t.checkOwners(ctx, all); err != nil {
		return c, err
	}
	// The journal is mirrored only once its owner is verified: a forged
	// owner never gets a run state.
	if err := t.j.Mirror(func(data []byte) error {
		return t.p.RunState.Put(context.WithoutCancel(ctx), runstate.JournalKey(t.owner), data) //nolint:wrapcheck // the journal names its mirror
	}); err != nil {
		return c, err //nolint:wrapcheck // the journal names its mirror
	}
	errs := []error{unresolved, t.restoreAppHooks(ctx), t.destroyAdded(ctx, all)}
	errs = append(errs, stages.Each(ctx, t.e.Bounds.Parallelism, t.m.WorkerPoolClouds, t.poolDeployment))
	// The WorkerPools go while their controllers still run and their
	// installation still answers, before the hosting deployment's destroy.
	errs = append(errs, stages.Each(ctx, t.e.Bounds.Parallelism, t.m.WorkerPoolClouds, t.releasePools))
	// The hosting deployment goes beside the clusters, not after them: only
	// the pool deployments reach the platform, and one cluster's slow
	// destroy would otherwise spend the bound the deployment needs.
	var hosting sync.WaitGroup
	var platform *journal.Cleanup
	var hostingErr error
	t.hostingDone = make(chan struct{})
	hosting.Go(func() {
		defer close(t.hostingDone)
		platform, hostingErr = t.hosting(ctx)
	})
	errs = append(errs, stages.Each(ctx, t.e.Bounds.Parallelism, t.m.WorkerPoolClouds, t.workerCluster))
	hosting.Wait()
	c.Platform = platform
	errs = append(errs, hostingErr, t.readHostingCloudBack(ctx))
	externals, err := t.readExternals(ctx)
	c.Externals = externals
	errs = append(errs, err)
	runner, err := t.runner(ctx)
	c.Runner = runner
	errs = append(errs, err, t.readKept(ctx, all))
	c.Clouds = map[string]json.RawMessage{}
	for cloud, cc := range t.clouds {
		cc.Passed = cc.Error == ""
		raw, merr := json.Marshal(cc)
		errs = append(errs, merr)
		c.Clouds[cloud] = raw
	}
	err = errors.Join(errs...)
	if err != nil {
		return c, err
	}
	if err := t.removePrivate(all); err != nil {
		return c, err
	}
	c.PrivateInputsRemoved = true
	if err := t.p.RunState.Delete(context.WithoutCancel(ctx), t.owner); err != nil {
		return c, fmt.Errorf("delete the run state: %w", err)
	}
	return c, nil
}

func (t *teardown) line(where, message string) {
	if t.r.Progress != nil {
		t.r.Progress.Line(where, message)
	}
}

// cleanup is cloud's record, made on first use.
func (t *teardown) cleanup(cloud string) *CloudCleanup {
	t.mu.Lock()
	defer t.mu.Unlock()
	cc, ok := t.clouds[cloud]
	if !ok {
		cc = &CloudCleanup{Stages: map[string]terraform.Destroyed{}}
		t.clouds[cloud] = cc
	}
	return cc
}

// fail records err as cloud's failure, after any it already has.
func (t *teardown) fail(cloud string, err error) {
	if err == nil {
		return
	}
	cc := t.cleanup(cloud)
	t.mu.Lock()
	defer t.mu.Unlock()
	message := t.e.Redactor.Scrub(err.Error())
	if cc.Error != "" {
		message = cc.Error + "; " + message
	}
	cc.Error = message
}

// failed reports whether cloud has a failure recorded.
func (t *teardown) failed(cloud string) bool {
	cc := t.cleanup(cloud)
	t.mu.Lock()
	defer t.mu.Unlock()
	return cc.Error != ""
}

// status is the journal's status of the stage of role under cloud, empty
// for a stage it does not name.
func (t *teardown) status(cloud string, role capabilityprofile.RootRole) string {
	entry := t.d.Clouds[cloud]
	if entry == nil {
		return ""
	}
	return entry.Stages[string(role)]
}

// remaining is the time left before the deadline, failing once it passed.
func (t *teardown) remaining() (time.Duration, error) {
	left := time.Until(t.deadline)
	if left <= 0 {
		return 0, fmt.Errorf("%w: the cleanup bound passed", ErrCleanup)
	}
	return left, nil
}

// destroy destroys st, a stage the journal names under cloud, within its
// destroyBound or the time left, whichever is shorter, recording its
// outcome under cloud; a state that is not empty after the destroy fails
// it. A stage the journal does not name was never created, and is
// skipped.
func (t *teardown) destroy(ctx context.Context, cloud string, st stages.Stage, before func(context.Context) error) error {
	status := t.status(cloud, st.Role)
	if status == "" {
		return nil
	}
	left, err := t.remaining()
	if err != nil {
		return fmt.Errorf("%s %s: %w", cloud, st.Role, err)
	}
	bound := min(destroyBound(st.Role, cloud), left)
	got, err := t.e.Destroy(ctx, st, stages.Destroy{Bound: bound, Pending: status == stages.StatusPending, Before: before})
	if err != nil {
		return err //nolint:wrapcheck // the engine names the stage
	}
	cc := t.cleanup(cloud)
	t.mu.Lock()
	cc.Stages[string(st.Role)] = got
	t.mu.Unlock()
	if !got.EmptyState {
		return fmt.Errorf("%w: %s %s: the state is not empty after the destroy", ErrCleanup, cloud, st.Role)
	}
	return nil
}

// readKept reads back the state of every stage in all that has no
// outcome recorded, because a failure before it stopped its cloud's
// teardown, and records it: never applied or empty when its state lists
// nothing, and otherwise kept, which fails its cloud naming the stage and
// how many resources its state still holds. A state that cannot be read
// fails its cloud too, so no stage of the run goes unaccounted for.
func (t *teardown) readKept(ctx context.Context, all []planned) error {
	var errs []error
	for _, s := range all {
		cc := t.cleanup(s.cloud)
		t.mu.Lock()
		_, recorded := cc.Stages[string(s.stage.Role)]
		t.mu.Unlock()
		if recorded {
			continue
		}
		listed, err := t.e.StateList(ctx, s.stage)
		if err != nil {
			err = fmt.Errorf("%w: %s %s: the state could not be read back: %w", ErrCleanup, s.cloud, s.stage.Role, err)
			t.fail(s.cloud, err)
			errs = append(errs, err)
			continue
		}
		got := terraform.Destroyed{State: stages.Kept}
		switch {
		case len(listed) == 0 && t.status(s.cloud, s.stage.Role) == stages.StatusPending:
			got = terraform.Destroyed{State: stages.NeverApplied, EmptyState: true}
		case len(listed) == 0:
			got = terraform.Destroyed{State: stages.Empty, EmptyState: true}
		}
		t.mu.Lock()
		cc.Stages[string(s.stage.Role)] = got
		t.mu.Unlock()
		if got.State == stages.Kept {
			noun := "resources"
			if len(listed) == 1 {
				noun = "resource"
			}
			err := fmt.Errorf("%w: %s %s still holds %d %s", ErrCleanup, s.cloud, s.stage.Role, len(listed), noun)
			t.fail(s.cloud, err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// planned is one stage a teardown destroys, under the journal's cloud
// entry, at the index of its root in the environment's apply order.
type planned struct {
	cloud string
	stage stages.Stage
	order int
	added bool
}

// appliedRoles are the roles whose stages the teardown destroys in its
// own steps: the runner's services, the hosting deployment and each worker
// pool cloud's two. Every other role, the run-sources stage's among them,
// is added: its stage goes first, last applied first, so nothing it
// created outside the clouds outlives the deployment it served.
var appliedRoles = []capabilityprofile.RootRole{
	capabilityprofile.RootRunnerServices, capabilityprofile.RootHostingDeployment,
	capabilityprofile.RootWorkerCluster, capabilityprofile.RootWorkerPoolDeployment,
}

// stages are every stage the journal names, but the runner's services,
// which run on the runner and keep no store copy: each worker pool
// cloud's, the hosting deployment and each of an added role, whose root
// is the environment's root of that role for the cloud or for no cloud. A
// stage of the hosting deployment or of the run-sources root is the
// hosting environment's own, at runs/<owner>/hosting/ and
// runs/<owner>/run-sources/. A role the environment has no root for
// cannot be destroyed, and fails its cloud.
func (t *teardown) stages() ([]planned, error) {
	var out []planned
	var errs []error
	for _, cloud := range slices.Sorted(maps.Keys(t.d.Clouds)) {
		for _, name := range slices.Sorted(maps.Keys(t.d.Clouds[cloud].Stages)) {
			role := capabilityprofile.RootRole(name)
			if role == capabilityprofile.RootRunnerServices {
				continue
			}
			added := !slices.Contains(appliedRoles, role)
			rootOf := func(c string) int {
				return slices.IndexFunc(t.m.Roots, func(r capabilityprofile.Root) bool { return r.Role == role && r.Cloud() == c })
			}
			i := rootOf(cloud)
			if role == capabilityprofile.RootHostingDeployment || added && i < 0 {
				i = rootOf("")
			}
			if i < 0 {
				err := fmt.Errorf("%w: %s has no %s root for %s", ErrCleanup, t.d.HostingEnvironment, role, cloud)
				t.fail(cloud, err)
				errs = append(errs, err)
				continue
			}
			root := t.m.Roots[i]
			st := stages.Stage{Cloud: cloud, Role: role, Root: root.Path}
			if role == capabilityprofile.RootHostingDeployment || role == capabilityprofile.RootRunSources {
				st.Cloud = ""
			}
			out = append(out, planned{cloud: cloud, stage: st, order: i, added: added})
		}
	}
	return out, errors.Join(errs...)
}

// checkOwners refuses the whole teardown before anything is destroyed
// when any stage's state or variables name another owner than the
// journal's. Other failures are left to each stage's destroy, which
// meets them again and records them under its cloud.
func (t *teardown) checkOwners(ctx context.Context, all []planned) error {
	var errs []error
	for _, s := range all {
		if err := t.e.Check(ctx, s.stage); errors.Is(err, terraform.ErrOwner) {
			t.fail(s.cloud, err)
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("refusing every destroy: %w", errors.Join(errs...))
	}
	return nil
}

// destroyAdded destroys the stages of added roles, last applied first,
// each only once every resource outside the clouds its cloud journals was
// seen present.
func (t *teardown) destroyAdded(ctx context.Context, all []planned) error {
	added := slices.DeleteFunc(slices.Clone(all), func(s planned) bool { return !s.added })
	slices.SortStableFunc(added, func(a, b planned) int { return cmp.Compare(b.order, a.order) })
	var errs []error
	for _, s := range added {
		if err := t.destroy(ctx, s.cloud, s.stage, t.seenPresent(s.cloud)); err != nil {
			t.fail(s.cloud, err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// poolDeployment destroys one worker pool cloud's pool deployment, whose
// pools deregister through the platform while it still runs. A failure
// stops the cloud: its setup, cluster and readback are left for a retry.
// A cloud the environment has no worker roots for stops too, and fails
// only when the journal names a worker stage of it.
func (t *teardown) poolDeployment(ctx context.Context, cloud string) error {
	if t.d.Clouds[cloud] == nil {
		return nil
	}
	_, poolStage, err := t.p.workerStages(t.d.HostingEnvironment, cloud)
	switch {
	case err != nil && t.status(cloud, capabilityprofile.RootWorkerCluster) == "" && t.status(cloud, capabilityprofile.RootWorkerPoolDeployment) == "":
		err = nil
	case err == nil:
		if err = t.destroy(ctx, cloud, poolStage, nil); err == nil {
			return nil
		}
	}
	t.mu.Lock()
	t.stopped[cloud] = true
	t.mu.Unlock()
	t.fail(cloud, err)
	return err
}

// workerCluster tears down the rest of one worker pool cloud whose pool
// deployment is gone: the setup between it and the cluster, the cluster,
// and then, unless it is the hosting cloud, whose readback waits for the
// hosting deployment, its readback. A step that fails stops the cloud,
// and its readback.
func (t *teardown) workerCluster(ctx context.Context, cloud string) error {
	t.mu.Lock()
	stopped := t.stopped[cloud]
	t.mu.Unlock()
	if t.d.Clouds[cloud] == nil || stopped {
		return nil
	}
	err := t.workers(ctx, cloud)
	if err == nil && cloud != t.d.HostingEnvironment {
		err = t.readCloudBack(ctx, cloud)
	}
	t.fail(cloud, err)
	return err
}

func (t *teardown) workers(ctx context.Context, cloud string) error {
	clusterStage, _, err := t.p.workerStages(t.d.HostingEnvironment, cloud)
	if err != nil {
		return err
	}
	if err := t.removeSetup(ctx, cloud); err != nil {
		if !t.o.AbandonSetup {
			return fmt.Errorf("%w; the cluster is kept so a retry can remove what the setup's objects own", err)
		}
		cc := t.cleanup(cloud)
		t.mu.Lock()
		cc.Setup = &SetupCleanup{State: SetupAbandonedWithCluster, Error: t.e.Redactor.Scrub(err.Error())}
		t.mu.Unlock()
		if jerr := t.recordSetupStatus(cloud, SetupAbandonedWithCluster); jerr != nil {
			return jerr
		}
		t.line(cloud, "setup: removal not verified; abandoned with the cluster")
	}
	return t.destroy(ctx, cloud, clusterStage, t.drain(cloud))
}

// drain is what runs before cloud's worker cluster destroy when its
// provider is a provider.NodePoolDrainer: the node pools of the clusters
// labelled with the run's owner scaled to 0 and read back stable, within
// the stage's bound. It finds the cluster by its label, not the journal's
// cluster record, which an apply that failed on its node pool never
// wrote. A drain that fails stops the destroy, and the stage is kept.
func (t *teardown) drain(cloud string) func(context.Context) error {
	pr, err := t.p.providers().Lookup(cloud)
	d, ok := pr.(provider.NodePoolDrainer)
	if err != nil || !ok {
		return nil
	}
	ids := provider.Identifiers(t.d.Clouds[cloud].Identifiers)
	return func(ctx context.Context) error {
		t.line(cloud, "node pools: scaling the instance groups to 0")
		if err := d.DrainNodePools(ctx, ids, t.owner); err != nil {
			return fmt.Errorf("%w: node pools: %w", ErrCleanup, err)
		}
		return nil
	}
}

// hosting offboards the platform's organizations and destroys the hosting
// deployment. A failed offboarding still destroys the hosting deployment,
// and fails the cleanup; the journal then records the platform destroyed,
// so a repeated cleanup signs in to nothing.
func (t *teardown) hosting(ctx context.Context) (*journal.Cleanup, error) {
	cloud := t.d.HostingEnvironment
	pc := &journal.Cleanup{Owner: t.owner}
	offboarded := t.offboard(ctx, pc)
	st, err := t.p.hostingStage(cloud)
	if err == nil {
		err = t.destroy(ctx, cloud, st, nil)
	}
	if err == nil && offboarded != nil {
		err = t.recordPlatformDestroyed(cloud)
	}
	t.mu.Lock()
	t.hostingDestroyed = err == nil
	t.mu.Unlock()
	t.fail(cloud, err)
	pc.Passed = offboarded == nil
	if offboarded != nil {
		pc.Error = t.e.Redactor.Scrub(offboarded.Error())
	}
	return pc, errors.Join(offboarded, err)
}

// recordPlatformDestroyed journals the onboarding record as going with its
// platform, unless it is offboarded already.
func (t *teardown) recordPlatformDestroyed(cloud string) error {
	var failed error
	err := t.j.Record(cloud, func(c *journal.Cloud) {
		var record onboard.Record
		if failed = json.Unmarshal(c.Onboarding, &record); failed != nil || record.Status == Offboarded {
			return
		}
		record.Status = PlatformDestroyed
		if raw, err := json.Marshal(record); err == nil {
			c.Onboarding = raw
		}
	})
	if err = errors.Join(failed, err); err != nil {
		return fmt.Errorf("%w: offboarding journal: %w", ErrCleanup, err)
	}
	return nil
}

// readHostingCloudBack reads the hosting cloud back once both its hosting
// deployment and its worker pool are torn down, since its owner search
// lists what either left, unless that cloud already failed.
func (t *teardown) readHostingCloudBack(ctx context.Context) error {
	cloud := t.d.HostingEnvironment
	if t.failed(cloud) {
		return nil
	}
	err := t.readCloudBack(ctx, cloud)
	t.fail(cloud, err)
	return err
}

// offboard removes what onboarding created, as far as the journal's
// record goes, and records how it ended in pc. It needs the platform's
// output and the run's secrets; a record without them is unreachable.
// A resumed cleanup skips it, and a record already offboarded, or whose
// platform an earlier cleanup destroyed, is done.
// Offboarding records the stacks and integrations gherkin feature
// scenarios left in evidence/leftovers.json before it deletes them; when
// it found any, the record is offboarded, since nothing is left to
// delete, and the cleanup still fails, naming them.
func (t *teardown) offboard(ctx context.Context, pc *journal.Cleanup) error {
	cloud := t.d.HostingEnvironment
	entry := t.d.Clouds[cloud]
	switch {
	case t.resumed:
		pc.Offboarding = SkippedResumed
		return nil
	case entry == nil || len(entry.Onboarding) == 0:
		pc.Offboarding = NeverOnboarded
		return nil
	}
	var record onboard.Record
	if err := json.Unmarshal(entry.Onboarding, &record); err != nil {
		pc.Offboarding = OffboardingFailed
		return fmt.Errorf("%w: offboarding: the journal's onboarding record: %w", ErrCleanup, err)
	}
	if record.Status == Offboarded || record.Status == PlatformDestroyed {
		pc.Offboarding = record.Status
		return nil
	}
	var out PlatformOutput
	_ = json.Unmarshal(entry.Platform, &out)
	s, err := readSecrets(t.r.Directory)
	if out.PublicURL == "" || err != nil {
		pc.Offboarding = Unreachable
		return fmt.Errorf("%w: offboarding: the run has an onboarding record but not its platform output and secrets", ErrCleanup)
	}
	t.line(cloud, "offboarding: leftover stacks and integrations, keys and organizations")
	c := onboard.Config{
		Platform: onboard.Platform{PublicURL: out.PublicURL, Issuer: t.d.Issuer},
		Secrets:  s.onboarding(),
		Progress: func(step string) { t.line(cloud, "offboarding: "+step) },
		RecordLeftovers: func(leftovers []string) error {
			return evidence.Publish(t.r.Directory, LeftoversFile, leftovers, t.e.Redactor) //nolint:wrapcheck // offboarding names the record
		},
	}
	_, leak := t.p.onboarder().Offboard(ctx, c, record)
	if leak != nil && !errors.Is(leak, onboard.ErrLeftovers) {
		pc.Offboarding = OffboardingFailed
		return fmt.Errorf("%w: offboarding: %w", ErrCleanup, leak)
	}
	// A repeated teardown, once the secrets are removed, finds it done.
	record.Status = Offboarded
	raw, err := json.Marshal(record)
	if err == nil {
		err = t.j.Record(cloud, func(c *journal.Cloud) { c.Onboarding = raw })
	}
	if err != nil {
		pc.Offboarding = OffboardingFailed
		return fmt.Errorf("%w: offboarding journal: %w", ErrCleanup, err)
	}
	pc.Offboarding = Offboarded
	if leak != nil {
		return fmt.Errorf("%w: offboarding: %w; %s/%s lists them", ErrCleanup, leak, evidence.Directory, LeftoversFile)
	}
	return nil
}

// runner removes the runner's services through their own platform.
func (t *teardown) runner(ctx context.Context) (*journal.Cleanup, error) {
	rc := &journal.Cleanup{Owner: t.owner}
	var errs []error
	directory := filepath.Join(t.r.Directory, ServicesDirectory)
	if _, err := os.Stat(filepath.Join(directory, journal.File)); err == nil {
		sc, err := t.p.services().Down(ctx, testinfrastructure.Run{
			Suite: t.r.Suite, Platform: t.r.Platform, Directory: directory, Owner: t.owner, Progress: t.r.Progress,
		})
		sc.Owner = t.owner
		rc = &sc
		errs = append(errs, err)
	}
	err := errors.Join(errs...)
	rc.Passed = err == nil
	if err != nil {
		rc.Error = t.e.Redactor.Scrub(err.Error())
		err = fmt.Errorf("%w: the runner: %w", ErrCleanup, err)
	}
	return rc, err
}

// privateFiles are the files every stage's directory holds that only its
// apply and destroy read.
var privateFiles = []string{terraform.VariablesFile, terraform.PlanFile, terraform.StateFile + ".backup"}

// removePrivate removes the run's private inputs: its secrets, the keys
// onboarding wrote, every cloud's kubeconfig and the variables, saved
// plan and state backup of every stage. Each stage's state stays: a
// repeated teardown lists it, empty.
func (t *teardown) removePrivate(all []planned) error {
	var errs []error
	remove := func(path string) {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	remove(filepath.Join(t.r.Directory, SecretsFile))
	if err := os.RemoveAll(filepath.Join(t.r.Directory, OnboardingDirectory)); err != nil {
		errs = append(errs, err)
	}
	for cloud := range t.d.Clouds {
		remove(filepath.Join(t.r.Directory, cloud, KubeconfigFile))
	}
	for _, s := range all {
		for _, file := range privateFiles {
			remove(filepath.Join(s.stage.Directory(t.r.Directory), file))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("%w: remove the private files: %w", ErrCleanup, err)
	}
	return nil
}

// readSecrets reads the run's secrets file.
func readSecrets(directory string) (Secrets, error) {
	var s Secrets
	if err := journal.ReadJSON(filepath.Join(directory, SecretsFile), &s); err != nil {
		return s, err //nolint:wrapcheck // the file's own error
	}
	return s, nil
}

// restoreAppHooks parks the test GitHub App's webhook from the cleanup
// journals a gherkin feature scenario left in the run directory, recording a failure
// under the hosting cloud. It runs before any destroy: a webhook left
// leased fails the next run's preflight on the same hosting environment.
func (t *teardown) restoreAppHooks(ctx context.Context) error {
	err := t.p.restoreAppHooks(ctx, t.r.Directory)
	t.fail(t.d.HostingEnvironment, err)
	return err
}
