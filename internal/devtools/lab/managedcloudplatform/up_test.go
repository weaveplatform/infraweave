package managedcloudplatform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// upRun is the aws hosting environment's controls set up, without
// running them, and a deployment of it whose preflight passed.
type upRun struct {
	env    *environmentControls
	inv    *invocation
	runner *controlsRunner
}

// refusedOnWindows asserts, on Windows, that preflight refuses the
// controls' private input files, since Windows reports no owner-only
// mode, and skips the rest of the test there, as the reap and evidence
// tests do. Elsewhere it does nothing.
func refusedOnWindows(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "windows" {
		return
	}
	c, _ := newControls(t)
	e := &environmentControls{Controls: c, name: "aws"}
	if err := e.setUp(t.Context(), mustCatalog(t)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		e.tunnel.close()
		e.github.server.close()
		for _, api := range e.apis {
			api.close()
		}
	})
	inv, err := e.deployment("windows")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inv.platform.Preflight(t.Context(), inv.run); !errors.Is(err, ErrPreflight) {
		t.Fatalf("Windows preflight = %v; want it refused", err)
	}
	review, err := repofiles.Read(t, filepath.Join(inv.run.Directory, ReviewFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(review), "must be a private (0600) regular file") {
		t.Fatalf("Windows preflight refused for another reason: %s", review)
	}
	t.Skip("Windows reports no owner-only mode, so preflight refuses every private input file, as asserted")
}

func newUpRun(t *testing.T, failing ...string) *upRun {
	t.Helper()
	refusedOnWindows(t)
	c, runner := newControls(t)
	e := &environmentControls{Controls: c, name: "aws"}
	if err := e.setUp(t.Context(), mustCatalog(t)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		e.tunnel.close()
		e.github.server.close()
		for _, api := range e.apis {
			api.close()
		}
	})
	inv, err := e.deployment("a", failing...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inv.platform.Preflight(t.Context(), inv.run); err != nil {
		t.Fatal(err)
	}
	return &upRun{env: e, inv: inv, runner: runner}
}

func (u *upRun) up(ctx context.Context) (journal.Deployment, error) {
	return u.inv.platform.Up(ctx, u.inv.run)
}

// Up writes the journal, mirrored to the run-state store with every
// cloud stage pending, and keeps the review beside it, before its first
// apply.
func TestUnitUpJournalsBeforeItAppliesAnything(t *testing.T) {
	u := newUpRun(t)
	var first string
	var problems []string
	u.runner.applied = func(root string) {
		if first != "" {
			return
		}
		first = root
		d, err := journal.Read(u.inv.run.Directory)
		if err != nil {
			problems = append(problems, "no journal: "+err.Error())
			return
		}
		for cloud, c := range d.Clouds {
			for role, status := range c.Stages {
				if role != string(capabilityprofile.RootRunnerServices) && status != stages.StatusPending {
					problems = append(problems, cloud+" "+role+" is "+status)
				}
			}
		}
		ctx := context.Background()
		if _, found, err := u.env.store.Get(ctx, runstate.JournalKey(d.Owner)); err != nil || !found {
			problems = append(problems, "the store holds no journal")
		}
		if _, found, err := u.env.store.Get(ctx, runstate.OwnerKey(d.Owner)+"/"+ReviewFile); err != nil || !found {
			problems = append(problems, "the store holds no review")
		}
	}
	j, err := u.up(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if first != filepath.Base(localdockerservices.DefaultRoot) || len(problems) > 0 {
		t.Errorf("the first apply was of %s: %v", first, problems)
	}
	if j.Owner != u.inv.run.Owner || j.CapabilityProfile != "aws/cross-cloud-workers" ||
		j.ProvisionedTestInfrastructure != string(capabilityprofile.InfrastructureManagedCloudPlatform) || j.CleanupSeconds != u.env.cleanupSeconds() ||
		!j.ExpiresAt.After(time.Now()) || len(j.Clouds) != 3 {
		t.Errorf("journal %+v", j)
	}
	if _, err := u.inv.platform.Down(t.Context(), u.inv.run); err != nil {
		t.Errorf("down: %v", err)
	}
}

// Up hosts the deployment before it attaches any worker pool cloud, and
// only then holds the running vCPUs to the bound: a cloud running more
// fails it, every stage applied but the credential federation stages,
// which follow the check and stay pending.
func TestUnitUpHostsThenAttachesThenChecksRunningVCPUs(t *testing.T) {
	u := newUpRun(t)
	bound := u.env.env.ManagedCloudPlatform.Bounds.VCPUs
	u.env.fakes.Providers["gcp"].VCPUs(bound, bound+1)
	j, err := u.up(t.Context())
	if !errors.Is(err, ErrUp) || !errors.Is(err, ErrBounds) {
		t.Fatalf("up = %v; want the running vCPUs over the bound", err)
	}
	ran := u.runner.router.events.list
	hosting := slices.Index(ran, "hosting apply")
	for _, cloud := range u.env.env.ManagedCloudPlatform.WorkerPoolClouds {
		cluster, pools := slices.Index(ran, cloud+"/cluster apply"), slices.Index(ran, cloud+"/pool-deployment apply")
		if hosting < 0 || cluster < hosting || pools < cluster {
			t.Errorf("%s: hosting at %d, cluster at %d, pools at %d: %v", cloud, hosting, cluster, pools, ran)
		}
		for role, status := range j.Clouds[cloud].Stages {
			want := stages.StatusApplied
			if role == string(capabilityprofile.RootCredentialFederation) {
				want = stages.StatusPending
			}
			if status != want {
				t.Errorf("%s %s is %s", cloud, role, status)
			}
		}
	}
	if _, err := u.inv.platform.Down(t.Context(), u.inv.run); err != nil {
		t.Errorf("down: %v", err)
	}
}

// A failed Up returns the journal it wrote, the failed stage still
// applying, so its teardown reads back what it started; one that fails
// before writing a journal returns none and leaves the directory as it
// was.
func TestUnitUpReturnsItsJournalOnFailure(t *testing.T) {
	u := newUpRun(t, "gcp")
	j, err := u.up(t.Context())
	if !errors.Is(err, ErrUp) || j.Owner != u.inv.run.Owner {
		t.Fatalf("up = %+v, %v", j, err)
	}
	if got := j.Clouds["gcp"].Stages[string(capabilityprofile.RootWorkerCluster)]; got != stages.StatusApplying {
		t.Errorf("the failed cluster is %s", got)
	}
	if _, err := u.inv.platform.Down(t.Context(), u.inv.run); err != nil {
		t.Errorf("down: %v", err)
	}

	for name, change := range map[string]func(u *upRun){
		"no review": func(u *upRun) { _ = os.Remove(filepath.Join(u.inv.run.Directory, ReviewFile)) },
		"no inputs": func(u *upRun) { u.inv.platform.Settings.CloudInputs = u.inv.platform.Settings.CloudInputs[1:] },
		"no store":  func(u *upRun) { u.inv.platform.RunState, u.inv.platform.Settings.RunState = nil, "" },
		"an unknown hosting environment": func(u *upRun) {
			u.inv.platform.Environment = func(string) (capabilityprofile.Environment, error) {
				return capabilityprofile.Environment{Name: "local-machine"}, nil
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUpRun(t)
			change(u)
			j, err := u.up(t.Context())
			if !errors.Is(err, ErrUp) || j.Owner != "" {
				t.Errorf("up = %+v, %v", j, err)
			}
			if _, err := os.Stat(filepath.Join(u.inv.run.Directory, journal.File)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("up wrote a journal: %v", err)
			}
		})
	}
}

// Cancelling Up interrupts the Terraform it started, so it returns with
// the journal rather than waiting for the apply.
func TestUnitUpInterruptsItsChildrenOnCancellation(t *testing.T) {
	u := newUpRun(t)
	for _, tf := range u.runner.router.clouds {
		t.Cleanup(tf.BlockApply(fake.RootCluster))
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	u.runner.applied = func(root string) {
		if root == fake.RootCluster {
			cancel()
		}
	}
	done := make(chan struct{})
	var j journal.Deployment
	var err error
	go func() {
		defer close(done)
		j, err = u.up(ctx)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("up did not return once cancelled")
	}
	if err == nil || j.Owner != u.inv.run.Owner {
		t.Fatalf("up = %+v, %v", j, err)
	}
	applying := 0
	for _, c := range j.Clouds {
		if c.Stages[string(capabilityprofile.RootWorkerCluster)] == stages.StatusApplying {
			applying++
		}
	}
	if applying == 0 || !strings.Contains(err.Error(), "cluster") {
		t.Errorf("no cluster apply was interrupted: %v", err)
	}
}
