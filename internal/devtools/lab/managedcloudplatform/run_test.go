package managedcloudplatform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// The stand-in test runner's outcomes of a capability profile's go test.
const (
	pass  = "pass"
	fail  = "fail"
	block = "block"
)

// profileRunner stands in for the go command of a whole run: go test of
// a capability profile passes, writing a cucumber report of one passed
// gherkin feature scenario, fails, or blocks until it is terminated, as
// outcome says for the capability profile whose directory it runs in;
// go list answers a version, go tool runs the go on PATH, and git a
// commit. It records the order the
// capability profiles ran in.
type profileRunner struct {
	mu      sync.Mutex
	outcome map[string]string
	ran     []string
	// env is each capability profile's go test environment.
	env map[string][]string
	// says is what each go test prints first.
	says string
	// started is called with each capability profile as its go test
	// starts.
	started func(name string)
}

func (r *profileRunner) Start(s command.Spec) (command.Process, error) {
	done := func(code int, out string) (command.Process, error) {
		if s.Stdout != nil {
			_, _ = io.WriteString(s.Stdout, out)
		}
		p := &process{done: make(chan struct{})}
		if code != 0 {
			p.err = &command.ExitError{Code: code}
		}
		close(p.done)
		return p, nil
	}
	switch {
	case filepath.Base(s.Path) == "git":
		return done(0, workerRevision+"\n")
	case len(s.Args) > 0 && s.Args[0] == "list":
		return done(0, "v1.0.0\n")
	case len(s.Args) > 0 && s.Args[0] == "tool":
		return command.Exec{}.Start(s)
	case len(s.Args) == 0 || s.Args[0] != "test":
		return nil, fmt.Errorf("the profile runner answers no %s %v", s.Path, s.Args)
	}
	cucumber := ""
	for _, kv := range s.Env {
		if v, ok := strings.CutPrefix(kv, acceptancerun.EnvCucumber+"="); ok {
			cucumber = v
		}
	}
	name := filepath.Base(filepath.Dir(filepath.Dir(cucumber)))
	r.mu.Lock()
	r.ran = append(r.ran, name)
	if r.env == nil {
		r.env = map[string][]string{}
	}
	r.env[name] = slices.Clone(s.Env)
	outcome, started := r.outcome[name], r.started
	r.mu.Unlock()
	if started != nil {
		started(name)
	}
	switch outcome {
	case fail:
		return done(1, r.says+"--- FAIL: TestE2EFeatures\n")
	case block:
		return &blocked{done: make(chan struct{})}, nil
	}
	report := `[{"uri":"features/workers/cross_cloud_workers.feature","elements":[{"type":"scenario","steps":[{"result":{"status":"passed"}}]}]}]`
	if err := os.WriteFile(cucumber, []byte(report), 0o600); err != nil {
		return done(1, err.Error())
	}
	return done(0, r.says+"ok\n")
}

func (r *profileRunner) order() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.ran)
}

// blocked is a go test that runs until it is terminated.
type blocked struct {
	once sync.Once
	done chan struct{}
}

func (b *blocked) Done() <-chan struct{} { return b.done }
func (b *blocked) Wait() error           { <-b.done; return &command.ExitError{Code: -1} }
func (b *blocked) Terminate(time.Duration, time.Duration) error {
	b.once.Do(func() { close(b.done) })
	return nil
}

// readiness fails WaitReady once failing is set, and otherwise hands each
// call to the controls' onboarder; ready, when set, is called first.
type readiness struct {
	Onboarder
	failing atomic.Bool
	ready   func()
}

func (r *readiness) WaitReady(ctx context.Context, c onboard.Config, deadline time.Time) error {
	if r.ready != nil {
		r.ready()
	}
	if r.failing.Load() {
		return errors.New("the deployment does not answer")
	}
	return r.Onboarder.WaitReady(ctx, c, deadline)
}

// wholeRunHarness is a whole run of the aws hosting environment on the
// fakes, whose managed cloud platform lists the stand-in capability
// profiles first, second and third.
type wholeRunHarness struct {
	env       *environmentControls
	inv       *invocation
	runner    *controlsRunner
	profiles  *profileRunner
	readiness *readiness
	clock     atomic.Int64
	lab       acceptancerun.Lab
}

// first is the first capability profile the harness's hosting
// environment lists: the catalogue's, since the run's shared manifest
// names the first capability profile of the selection and a manifest
// names only a capability profile of the catalogue. second and third are
// stand-ins.
const first = "cross-cloud-workers"

// standInProfiles are the capability profiles the harness's hosting
// environment lists, in its order.
var standInProfiles = []string{first, "second", "third"}

func newWholeRun(t *testing.T, outcome map[string]string, failing ...string) *wholeRunHarness {
	t.Helper()
	refusedOnWindows(t)
	c, runner := newControls(t)
	e := &environmentControls{Controls: c, name: "aws"}
	if err := e.setUp(t.Context(), mustCatalog(t)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		e.github.server.close()
		for _, api := range e.apis {
			api.close()
		}
	})
	m := *e.env.ManagedCloudPlatform
	m.CapabilityProfiles = standInProfiles
	e.env.ManagedCloudPlatform = &m
	inv, err := e.deployment("run", failing...)
	if err != nil {
		t.Fatal(err)
	}
	h := &wholeRunHarness{env: e, inv: inv, runner: runner, profiles: &profileRunner{outcome: outcome}}
	p := inv.platform
	p.Definition = func(env, name string) (capabilityprofile.Definition, error) {
		d := e.suite
		d.Name = name
		return d, nil
	}
	p.NewOwner = func() string { return inv.run.Owner }
	p.Now = func() time.Time { return time.Now().Add(time.Duration(h.clock.Load())) }
	h.readiness = &readiness{Onboarder: p.Onboarder}
	p.Onboarder = h.readiness
	h.lab = acceptancerun.Lab{Commands: h.profiles, Go: "go", Git: "git", Progress: evidence.NewProgress(io.Discard, &evidence.Redactor{})}
	return h
}

func (h *wholeRunHarness) run(t *testing.T, names ...string) (journal.Result, error) {
	t.Helper()
	return h.inv.platform.RunSuite(t.Context(), h.lab, acceptancerun.Options{
		Suite: h.env.suite, Root: h.env.Root, Directory: h.inv.run.Directory, CapabilityProfiles: names,
	})
}

// phases are the run's phases as "<name> passed|failed|skipped: <why>".
func phases(r journal.Result) []string {
	out := make([]string, 0, len(r.Phases))
	for _, ph := range r.Phases {
		switch {
		case ph.Skipped != "":
			out = append(out, ph.Name+" skipped: "+ph.Skipped)
		case ph.Passed:
			out = append(out, ph.Name+" passed")
		default:
			out = append(out, ph.Name+" failed")
		}
	}
	return out
}

// count is how many times the router ran event.
func (h *wholeRunHarness) count(event string) int {
	h.runner.router.events.mu.Lock()
	defer h.runner.router.events.mu.Unlock()
	n := 0
	for _, e := range h.runner.router.events.list {
		if e == event {
			n++
		}
	}
	return n
}

// absent fails the test when the clouds hold anything of the run's
// owner or its run state remains.
func (h *wholeRunHarness) absent(t *testing.T) {
	t.Helper()
	if err := h.env.absent(h.inv.run.Owner); err != nil {
		t.Error(err)
	}
	if owners, err := h.env.store.Owners(t.Context()); err != nil || slices.Contains(owners, h.inv.run.Owner) {
		t.Errorf("the run state remains: %v, %v", owners, err)
	}
}

func TestUnitAnEnvironmentRunProvisionsOnceAndTearsDownOnce(t *testing.T) {
	h := newWholeRun(t, map[string]string{first: pass, "second": fail, "third": pass})
	r, err := h.run(t)
	if err == nil || r.Passed {
		t.Fatalf("a run with a failed capability profile passed: %v", err)
	}
	for _, event := range []string{"hosting apply", "hosting destroy", "aws/cluster apply", "gcp/cluster destroy"} {
		if n := h.count(event); n != 1 {
			t.Errorf("%s ran %d times", event, n)
		}
	}
	if !slices.Equal(h.profiles.order(), standInProfiles) || r.Cleanup == nil {
		t.Errorf("ran %v, cleanup %v", h.profiles.order(), r.CleanupError)
	}
	h.absent(t)
}

func TestUnitAnEnvironmentRunRunsEveryListedProfileInFileOrder(t *testing.T) {
	h := newWholeRun(t, nil)
	if _, err := h.run(t, "third", first); err != nil {
		t.Fatal(err)
	}
	if got := h.profiles.order(); !slices.Equal(got, []string{first, "third"}) {
		t.Errorf("ran %v; want first, third", got)
	}
	h = newWholeRun(t, nil)
	r, err := h.run(t)
	if err != nil || !r.Passed || !slices.Equal(h.profiles.order(), standInProfiles) {
		t.Errorf("the whole run ran %v: %+v, %v", h.profiles.order(), r, err)
	}
	if r.Census == nil || r.GherkinFeatureScenarios != 3 {
		t.Errorf("census %+v", r.Census)
	}
}

func TestUnitEachProfileWritesItsOwnResultCoverageAndLog(t *testing.T) {
	h := newWholeRun(t, map[string]string{"second": fail})
	_, _ = h.run(t)
	for _, name := range standInProfiles {
		dir := filepath.Join(h.inv.run.Directory, ProfilesDirectory, name)
		var res journal.Result
		if err := journal.ReadJSON(filepath.Join(dir, journal.ResultFile), &res); err != nil {
			t.Fatal(err)
		}
		if res.CapabilityProfile != "aws/"+name || res.Passed == (name == "second") || res.Revision != workerRevision || res.Run == nil {
			t.Errorf("%s: result %+v", name, res)
		}
		for _, f := range []string{acceptancerun.CoverProvisioned, filepath.Join(evidence.Directory, acceptancerun.LogFile)} {
			if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(h.inv.run.Directory, ProfilesDirectory, "second", evidence.Directory, deploymentEvidence)); err != nil {
		t.Errorf("the failed capability profile kept no diagnostics: %v", err)
	}
}

func TestUnitAFailingProfileDoesNotStopTheOthers(t *testing.T) {
	h := newWholeRun(t, map[string]string{first: fail})
	r, err := h.run(t)
	if !errors.Is(err, acceptancerun.ErrFailed) || r.Passed {
		t.Fatalf("run = %v", err)
	}
	if got := phases(r); !slices.Equal(got, []string{first + " failed", "second passed", "third passed"}) {
		t.Errorf("phases %v", got)
	}
	if r.Cleanup == nil || r.CleanupError != "" {
		t.Errorf("cleanup %s", r.CleanupError)
	}
	h.absent(t)
}

func TestUnitAnUnhealthyDeploymentSkipsTheRemainingProfilesAsFailed(t *testing.T) {
	h := newWholeRun(t, map[string]string{first: fail})
	h.profiles.started = func(string) { h.readiness.failing.Store(true) }
	r, err := h.run(t)
	if !errors.Is(err, ErrRun) || !strings.Contains(err.Error(), "unhealthy after "+first) {
		t.Fatalf("run = %v", err)
	}
	want := []string{first + " failed", "second skipped: deployment unhealthy after " + first, "third skipped: deployment unhealthy after " + first}
	if got := phases(r); !slices.Equal(got, want) || r.Passed || r.Cleanup == nil {
		t.Errorf("phases %v, passed %t, cleanup %s", got, r.Passed, r.CleanupError)
	}
	if got := h.profiles.order(); !slices.Equal(got, []string{first}) {
		t.Errorf("ran %v", got)
	}
	h.absent(t)
}

func TestUnitNoProfileStartsAfterTheCleanupDeadline(t *testing.T) {
	h := newWholeRun(t, nil)
	h.profiles.started = func(name string) {
		if name == first {
			h.clock.Store(int64(24 * time.Hour))
		}
	}
	r, err := h.run(t)
	if err == nil || r.Passed {
		t.Fatalf("run = %v", err)
	}
	want := []string{first + " passed", "second skipped: " + SkippedDeadline, "third skipped: " + SkippedDeadline}
	if got := phases(r); !slices.Equal(got, want) || r.Cleanup == nil {
		t.Errorf("phases %v, cleanup %s", got, r.CleanupError)
	}
	h.absent(t)
}

func TestUnitAProfileIsCancelledAtTheCleanupDeadline(t *testing.T) {
	h := newWholeRun(t, map[string]string{first: block})
	b := h.env.env.ManagedCloudPlatform.Bounds
	// Up reads its deadline from a clock set back so that the last moment
	// a capability profile may start is two seconds after Up began; the
	// clock is right again once the hosting deployment is being waited
	// for.
	h.clock.Store(int64(-(time.Duration(b.TTLMinutes)*time.Minute - time.Duration(b.CleanupSeconds)*time.Second - 2*time.Second)))
	h.readiness.ready = func() { h.clock.Store(0) }
	started := time.Now()
	r, err := h.run(t)
	if err == nil || time.Since(started) > time.Minute {
		t.Fatalf("run = %v after %s", err, time.Since(started))
	}
	want := []string{first + " failed", "second skipped: " + SkippedDeadline, "third skipped: " + SkippedDeadline}
	if got := phases(r); !slices.Equal(got, want) || r.Cleanup == nil {
		t.Errorf("phases %v, cleanup %s", got, r.CleanupError)
	}
	h.absent(t)
}

func TestUnitASingleProfileRunsAloneOnItsOwnDeployment(t *testing.T) {
	h := newWholeRun(t, nil)
	r, err := h.run(t, first)
	if err != nil || !r.Passed {
		t.Fatalf("run = %+v, %v", r, err)
	}
	if got := phases(
		r,
	); !slices.Equal(got, []string{first + " passed"}) || !slices.Equal(h.profiles.order(), []string{first}) || h.count("hosting apply") != 1 ||
		h.count("hosting destroy") != 1 {
		t.Errorf("phases %v", got)
	}
	if !slices.Equal(h.inv.platform.Settings.CapabilityProfiles, []string{first}) {
		t.Errorf("preflight reviewed %v", h.inv.platform.Settings.CapabilityProfiles)
	}
}

func TestUnitAnUnlistedProfileIsRefusedBeforeProvisioning(t *testing.T) {
	h := newWholeRun(t, nil)
	r, err := h.run(t, first, "fourth")
	if !errors.Is(err, ErrRun) || !strings.Contains(err.Error(), "lists no capability profile fourth") || len(r.Phases) != 0 {
		t.Fatalf("run = %+v, %v", r, err)
	}
	if _, err := os.Stat(filepath.Join(h.inv.run.Directory, ReviewFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused run reviewed: %v", err)
	}
}

func TestUnitADimensionWithoutAProfileIsRefused(t *testing.T) {
	h := newWholeRun(t, nil)
	_, err := h.inv.platform.RunSuite(t.Context(), h.lab, acceptancerun.Options{
		Suite: h.env.suite, Root: h.env.Root, Directory: h.inv.run.Directory, Dimensions: map[string][]string{"worker-pool-cloud": {"gcp"}},
	})
	if !errors.Is(err, ErrRun) || !strings.Contains(err.Error(), "no --capability-profile names one") {
		t.Fatalf("run = %v", err)
	}
	if len(h.profiles.order()) != 0 || h.count("hosting apply") != 0 {
		t.Error("a refused run ran something")
	}
}

func TestUnitFailedPreflightSkipsEveryProfileAndProvisionsNothing(t *testing.T) {
	h := newWholeRun(t, nil)
	h.env.fakes.Providers["azure"].Unavailable("VerifyIdentity")
	r, err := h.run(t)
	if !errors.Is(err, ErrPreflight) || r.Passed {
		t.Fatalf("run = %v", err)
	}
	want := []string{first + " skipped: " + SkippedPreflight, "second skipped: " + SkippedPreflight, "third skipped: " + SkippedPreflight}
	if got := phases(r); !slices.Equal(got, want) || r.Cleanup != nil || r.CleanupError != "" {
		t.Errorf("phases %v, cleanup %v %s", got, r.Cleanup, r.CleanupError)
	}
	if _, err := os.Stat(filepath.Join(h.inv.run.Directory, journal.File)); !errors.Is(err, os.ErrNotExist) || len(h.runner.router.events.list) != 0 {
		t.Errorf("a failed preflight provisioned: %v %v", err, h.runner.router.events.list)
	}
}

func TestUnitFailedProvisioningStillTearsDown(t *testing.T) {
	h := newWholeRun(t, nil, "gcp")
	r, err := h.run(t)
	if !errors.Is(err, ErrUp) || r.Passed {
		t.Fatalf("run = %v", err)
	}
	want := []string{first + " skipped: " + SkippedProvisioning, "second skipped: " + SkippedProvisioning, "third skipped: " + SkippedProvisioning}
	if got := phases(r); !slices.Equal(got, want) || r.Cleanup == nil || h.count("hosting destroy") != 1 {
		t.Errorf("phases %v, cleanup %s", got, r.CleanupError)
	}
	if len(h.profiles.order()) != 0 {
		t.Errorf("ran %v after a failed provisioning", h.profiles.order())
	}
	h.absent(t)
}

func TestUnitACleanupFailureFailsTheRunAndKeepsTheProfilesResults(t *testing.T) {
	h := newWholeRun(t, nil)
	h.profiles.started = func(name string) {
		if name == "third" {
			for range 1000 {
				h.env.fakes.Providers["azure"].Unavailable("Owned")
			}
		}
	}
	r, err := h.run(t)
	if !errors.Is(err, ErrRun) || !errors.Is(err, ErrCleanup) || r.Passed || r.CleanupError == "" {
		t.Fatalf("run = %+v, %v", r, err)
	}
	if got := phases(r); !slices.Equal(got, []string{first + " passed", "second passed", "third passed"}) {
		t.Errorf("phases %v", got)
	}
	var res journal.Result
	if err := journal.ReadJSON(filepath.Join(h.inv.run.Directory, ProfilesDirectory, "third", journal.ResultFile), &res); err != nil || !res.Passed {
		t.Errorf("the third capability profile's result %+v, %v", res, err)
	}
}

func TestUnitTheRunResultListsOnePhasePerProfile(t *testing.T) {
	h := newWholeRun(t, map[string]string{"second": fail})
	_, _ = h.run(t)
	var r journal.Result
	if err := journal.ReadJSON(filepath.Join(h.inv.run.Directory, journal.ResultFile), &r); err != nil {
		t.Fatal(err)
	}
	if r.CapabilityProfile != "aws" || r.Passed || len(r.Phases) != 3 {
		t.Fatalf("result %+v", r)
	}
	for i, ph := range r.Phases {
		if ph.Name != standInProfiles[i] || ph.Directory != ProfilesDirectory+"/"+standInProfiles[i] || ph.Passed == (ph.Name == "second") {
			t.Errorf("phase %d = %+v", i, ph)
		}
	}
	if r.Phases[0].Census == nil || r.Phases[1].Error == "" {
		t.Errorf("phases %+v", r.Phases)
	}
	var listed []ProfileOutcome
	if err := journal.ReadJSON(filepath.Join(h.inv.run.Directory, ProfilesFile), &listed); err != nil || len(listed) != 3 {
		t.Fatalf("profiles.json %+v, %v", listed, err)
	}
	if listed[1].CapabilityProfile != "second" || listed[1].Passed || listed[1].Result != "profiles/second/result.json" || !listed[2].Passed {
		t.Errorf("profiles.json %+v", listed)
	}
}

func TestUnitRunningVCPUsAreCheckedAfterEachProfile(t *testing.T) {
	h := newWholeRun(t, nil)
	bound := h.env.env.ManagedCloudPlatform.Bounds.VCPUs
	h.profiles.started = func(name string) {
		if name == first {
			h.env.fakes.Providers["gcp"].VCPUs(bound, bound+1)
		}
	}
	r, err := h.run(t)
	if !errors.Is(err, ErrBounds) || r.Passed {
		t.Fatalf("run = %v", err)
	}
	want := []string{first + " passed", "second skipped: deployment unhealthy after " + first, "third skipped: deployment unhealthy after " + first}
	if got := phases(r); !slices.Equal(got, want) || r.Cleanup == nil {
		t.Errorf("phases %v, cleanup %s", got, r.CleanupError)
	}
	h.absent(t)
}

func TestUnitAWholeRunNeedsAManagedCloudPlatformAndARevision(t *testing.T) {
	t.Parallel()
	local := acceptancerun.Options{Suite: capabilityprofile.Definition{HostingEnvironment: "local-machine"}, Directory: t.TempDir()}
	if _, err := (&Platform{}).RunSuite(t.Context(), acceptancerun.Lab{}, local); !errors.Is(err, ErrRun) ||
		!strings.Contains(err.Error(), "describes no managed cloud platform") {
		t.Errorf("a run of local-machine = %v", err)
	}
	cloud := acceptancerun.Options{Suite: capabilityprofile.Definition{HostingEnvironment: "aws"}, Directory: t.TempDir(), Root: t.TempDir()}
	lab := acceptancerun.Lab{Commands: &profileRunner{}, Go: "go", Git: "no-such-git"}
	if _, err := (&Platform{}).RunSuite(t.Context(), lab, cloud); !errors.Is(err, ErrRun) || !strings.Contains(err.Error(), "no-such-git") {
		t.Errorf("a run without a revision = %v", err)
	}
}

// leftBehind answers Leftovers with names or err, recording each key file
// and run space it is asked about, and hands every other call to the
// Onboarder it wraps.
type leftBehind struct {
	Onboarder
	names  []string
	err    error
	mu     sync.Mutex
	looked []string
}

func (l *leftBehind) Leftovers(_ context.Context, _ onboard.Config, keyFile, runSpace string) ([]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.looked = append(l.looked, filepath.Base(keyFile)+" "+runSpace)
	return slices.Clone(l.names), l.err
}

// journeysRun is a whole run of cross-cloud-workers, standing in for a
// capability profile on the process target, and then
// deployed-server-journeys on the deployed target, whose leftover check
// answers as left does.
func journeysRun(t *testing.T, left *leftBehind) (*wholeRunHarness, journal.Result, error) {
	t.Helper()
	h := newWholeRun(t, nil)
	h.env.env.ManagedCloudPlatform.CapabilityProfiles = []string{first, journeys}
	definition := h.inv.platform.Definition
	h.inv.platform.Definition = func(env, name string) (capabilityprofile.Definition, error) {
		d, err := definition(env, name)
		d.Target = capabilityprofile.TargetProcess
		if name == journeys {
			d.Target = capabilityprofile.TargetDeployed
		}
		return d, err
	}
	left.Onboarder = h.inv.platform.Onboarder
	h.inv.platform.Onboarder = left
	r, err := h.run(t)
	return h, r, err
}

const journeys = "deployed-server-journeys"

func TestUnitALeftoverSpaceFailsTheJourneysResult(t *testing.T) {
	left := &leftBehind{names: []string{"context acc-0a1b2c3d-fed-aws-server", "space acc-0a1b2c3d-Team"}}
	h, r, err := journeysRun(t, left)
	if !errors.Is(err, acceptancerun.ErrFailed) || r.Passed {
		t.Fatalf("a run that left a space and a context passed: %v", err)
	}
	if got := phases(r); !slices.Equal(got, []string{first + " passed", journeys + " failed"}) || r.Cleanup == nil {
		t.Errorf("phases %v, cleanup %s", got, r.CleanupError)
	}
	if !strings.Contains(r.Phases[1].Error, ErrLeftovers.Error()) || !strings.Contains(r.Phases[1].Error, "acc-0a1b2c3d-Team") {
		t.Errorf("the journeys failed with %q; want the leftovers named", r.Phases[1].Error)
	}
	if want := []string{onboard.AccountAdmin + ".json " + standInRunSpaceID}; !slices.Equal(left.looked, want) {
		t.Errorf("the leftover check looked at %v; want %v alone, the deployed target's", left.looked, want)
	}
	var recorded []string
	if err := journal.ReadJSON(filepath.Join(h.inv.run.Directory, evidence.Directory, journeys, LeftoversFile), &recorded); err != nil ||
		!slices.Equal(recorded, left.names) {
		t.Errorf("leftovers.json = %v, %v; want %v", recorded, err, left.names)
	}
	if _, err := os.Stat(filepath.Join(h.inv.run.Directory, evidence.Directory, first, LeftoversFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the process target's capability profile was checked for leftovers: %v", err)
	}
	h.absent(t)
}

// A clean run space passes the journeys, each capability profile reading
// the manifest under its own name, and a check that cannot look fails
// them.
func TestUnitACleanRunSpacePassesTheJourneysAndACheckThatCannotLookFailsThem(t *testing.T) {
	h, r, err := journeysRun(t, &leftBehind{})
	if err != nil || !r.Passed {
		t.Fatalf("a clean run = %+v, %v", phases(r), err)
	}
	raw, err := repofiles.Read(t, filepath.Join(h.inv.run.Directory, evidence.Directory, journeys, LeftoversFile))
	if err != nil || strings.TrimSpace(string(raw)) != "[]" {
		t.Errorf("leftovers.json = %q, %v; want an empty list", raw, err)
	}
	eachProfileReadsItsOwnManifest(t, h)
	_, r, err = journeysRun(t, &leftBehind{err: errors.New("leftover space list answered 503")})
	if err == nil || r.Passed || !strings.Contains(r.Phases[1].Error, "the leftover check: leftover space list answered 503") {
		t.Errorf("a check that could not look = %+v, %v", r.Phases, err)
	}
}

// eachProfileReadsItsOwnManifest checks that each capability profile of
// the journeys run read the manifest under its own name, so the harness
// gave each its own target: the first the shared one, the journeys a copy.
func eachProfileReadsItsOwnManifest(t *testing.T, h *wholeRunHarness) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(h.inv.run.Directory, ProfilesDirectory, first, acceptancerun.ManifestFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the first capability profile has a manifest of its own: %v", err)
	}
	m, err := deployment.Read(filepath.Join(h.inv.run.Directory, ProfilesDirectory, journeys, acceptancerun.ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	shared, err := deployment.Read(filepath.Join(h.inv.run.Directory, acceptancerun.ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	if m.CapabilityProfile != "aws/"+journeys || shared.CapabilityProfile != "aws/"+first || len(m.Workers) != len(shared.Workers) {
		t.Fatalf("the journeys' manifest names %s with %d workers entries; the shared one %s", m.CapabilityProfile, len(m.Workers), shared.CapabilityProfile)
	}
	for i, w := range m.Workers {
		if w.CapabilityProfile != m.CapabilityProfile || w.ClusterID != shared.Workers[i].ClusterID {
			t.Errorf("workers entry %d = %+v", i, w)
		}
	}
	if m.Services.CapabilityProfile != "aws/"+first || shared.Services.CapabilityProfile != "aws/"+first {
		t.Errorf("the services name %q in the journeys' manifest and %q in the shared one, want the first profile they were applied for",
			m.Services.CapabilityProfile, shared.Services.CapabilityProfile)
	}
	if !reflect.DeepEqual(m.Platform, shared.Platform) {
		t.Errorf("the journeys' platform %+v differs from %+v", m.Platform, shared.Platform)
	}
}

func TestUnitANarrowedProfileRunRecordsWhatNarrowedIt(t *testing.T) {
	h := newWholeRun(t, nil)
	if _, err := h.inv.platform.RunSuite(t.Context(), h.lab, acceptancerun.Options{
		Suite: h.env.suite, Root: h.env.Root, Directory: h.inv.run.Directory, CapabilityProfiles: []string{first}, Tags: "@case:success",
		Dimensions: map[string][]string{"worker-pool-cloud": {"gcp"}},
	}); err != nil {
		t.Fatal(err)
	}
	var res journal.Result
	if err := journal.ReadJSON(filepath.Join(h.inv.run.Directory, ProfilesDirectory, first, journal.ResultFile), &res); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Narrowed, []string{"worker-pool-cloud=gcp", "tags"}) {
		t.Errorf("narrowed %q", res.Narrowed)
	}
	h = newWholeRun(t, nil)
	if _, err := h.run(t, first); err != nil {
		t.Fatal(err)
	}
	res = journal.Result{}
	if err := journal.ReadJSON(filepath.Join(h.inv.run.Directory, ProfilesDirectory, first, journal.ResultFile), &res); err != nil || len(res.Narrowed) != 0 {
		t.Errorf("a whole profile's result: %+v, %v", res, err)
	}
}
