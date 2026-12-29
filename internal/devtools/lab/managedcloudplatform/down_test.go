package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

var workerClouds = []string{"aws", "azure", "gcp"}

// Each worker pool cloud loses its pool deployment, then its setup, then
// its cluster; every cloud's pools leave the platform before offboarding,
// which comes before the hosting deployment's destroy; and nothing the run
// owned remains.
func TestUnitDownDestroysInReverseStageOrder(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	c, err := r.down(t, DownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !c.Passed || c.Platform == nil || c.Platform.Offboarding != Offboarded {
		t.Errorf("the cleanup %+v", c)
	}
	for _, cloud := range workerClouds {
		for _, order := range [][]string{
			{cloud + "/pool-deployment destroy", "kubectl delete " + cloud, cloud + "/cluster destroy"},
			{cloud + "/pool-deployment destroy", "offboard", "hosting destroy"},
		} {
			for i := 1; i < len(order); i++ {
				if before, after := r.events.index(order[i-1]), r.events.index(order[i]); before < 0 || after < 0 || before > after {
					t.Errorf("%q (%d) does not come before %q (%d)", order[i-1], before, order[i], after)
				}
			}
		}
		cc := cloudOf(t, c, cloud)
		if !cc.Passed || cc.Readback == nil || !cc.Readback.Passed || cc.Setup == nil || cc.Setup.State != SetupRemoved {
			t.Errorf("%s's cleanup %+v", cloud, cc)
		}
		for _, role := range []string{"worker-pool-deployment", "worker-cluster"} {
			if cc.Stages[role] != (terraform.Destroyed{State: stages.Destroyed, EmptyState: true}) {
				t.Errorf("%s %s: %+v", cloud, role, cc.Stages[role])
			}
		}
	}
	if aws := cloudOf(t, c, "aws"); aws.Stages["hosting-deployment"].State != stages.Destroyed {
		t.Errorf("the hosting deployment: %+v", aws.Stages)
	}
	if left := r.left(t); len(left) != 0 {
		t.Errorf("the clouds still hold %v", left)
	}
	written := r.written(t)
	if !written.Passed || written.Owner != r.owner || len(written.Clouds) != len(c.Clouds) {
		t.Errorf("cleanup.json %+v", written)
	}
}

// A journal that names another owner destroys nothing: every stage's
// state names the run's owner. The run's own journal then cleans it up.
func TestUnitAForeignJournalCannotDestroyAndTheOwnersCleanupStillSucceeds(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	before := r.left(t)
	foreign := journal.NewOwner()
	r.rewriteJournal(t, func(d *journal.Deployment) { d.Owner = foreign })
	// A cleanup of a run directory takes its owner from the journal.
	run := r.run()
	run.Owner = ""
	r.platform.Kube = r.teardown
	c, err := r.platform.Down(t.Context(), run)
	errorIs(t, err, ErrCleanup, terraform.ErrOwner)
	if c.Passed || !strings.Contains(c.Error, "refusing every destroy") {
		t.Errorf("the refused cleanup %+v", c)
	}
	if got := r.destroys(); len(got) != 0 {
		t.Errorf("a foreign journal destroyed %v", got)
	}
	if left := r.left(t); !slices.Equal(left, before) {
		t.Errorf("the clouds hold %v, want %v", left, before)
	}
	if _, err := os.Stat(filepath.Join(r.stagePath("aws", capabilityprofile.RootWorkerCluster), terraform.VariablesFile)); err != nil {
		t.Errorf("the refused cleanup removed a variables file: %v", err)
	}
	if owners, err := r.store.Owners(t.Context()); err != nil || slices.Contains(owners, foreign) {
		t.Errorf("the foreign owner got a run state: %v %v", owners, err)
	}
	r.rewriteJournal(t, func(d *journal.Deployment) { d.Owner = r.owner })
	if c, err := r.down(t, DownOptions{}); err != nil || !c.Passed {
		t.Fatalf("the owner's cleanup: %+v %v", c, err)
	}
	if left := r.left(t); len(left) != 0 {
		t.Errorf("the clouds still hold %v", left)
	}
}

// A run asked to clean another owner's journal refuses it before reading
// any stage.
func TestUnitAForeignJournalIsRefusedForTheOwnerAsked(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	run := r.run()
	run.Owner = journal.NewOwner()
	c, err := r.platform.Down(t.Context(), run)
	errorIs(t, err, ErrCleanup, terraform.ErrOwner)
	if c.Passed || len(r.destroys()) != 0 || r.written(t).Passed {
		t.Errorf("the refused cleanup %+v destroyed %v", c, r.destroys())
	}
}

// One stage whose variables name another owner refuses the whole
// teardown before any stage is destroyed.
func TestUnitAForeignStateIsRefusedBeforeDestroy(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	before := r.left(t)
	file := filepath.Join(r.stagePath("gcp", capabilityprofile.RootWorkerCluster), terraform.VariablesFile)
	var v map[string]any
	if err := journal.ReadJSON(file, &v); err != nil {
		t.Fatal(err)
	}
	v["ownership"] = journal.Ownership{Owner: journal.NewOwner(), Labels: map[string]string{}}
	if err := journal.WriteJSON(file, v); err != nil {
		t.Fatal(err)
	}
	c, err := r.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup, terraform.ErrOwner)
	if !strings.Contains(c.Error, "gcp worker-cluster") {
		t.Errorf("the error %q does not name the foreign stage", c.Error)
	}
	if got := r.destroys(); len(got) != 0 {
		t.Errorf("destroyed %v before refusing", got)
	}
	if left := r.left(t); !slices.Equal(left, before) {
		t.Errorf("the clouds hold %v, want %v", left, before)
	}
	if r.onboarder.offboards() != nil {
		t.Error("a refused cleanup offboarded")
	}
}

// A run that applied nothing destroys nothing and reads no cloud: every
// stage is never applied, every cloud passes without a call, and there
// was nothing to offboard.
func TestUnitANeverAppliedStageIsSkipped(t *testing.T) {
	r := newTeardownRun(t)
	c, err := r.down(t, DownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, cloud := range workerClouds {
		cc := cloudOf(t, c, cloud)
		for _, role := range []string{"worker-pool-deployment", "worker-cluster"} {
			if cc.Stages[role] != (terraform.Destroyed{State: stages.NeverApplied, EmptyState: true}) {
				t.Errorf("%s %s: %+v", cloud, role, cc.Stages[role])
			}
		}
		if cc.Readback == nil || !cc.Readback.Passed || cc.Readback.Reason != "never applied" || len(cc.Readback.Checks) != 0 {
			t.Errorf("%s's readback %+v", cloud, cc.Readback)
		}
	}
	for _, cloud := range workerClouds {
		if got := r.tf[cloud].Ran(); len(got) != 0 {
			t.Errorf("Terraform ran %v on %s", got, cloud)
		}
	}
	if c.Platform.Offboarding != NeverOnboarded {
		t.Errorf("offboarding %q", c.Platform.Offboarding)
	}
}

// One cloud whose cluster apply failed still has its cluster destroyed,
// and every other cloud is cleaned.
func TestUnitOneCloudsFailedApplyStillCleansEveryOwnedCloud(t *testing.T) {
	r := newTeardownRun(t)
	r.tf["gcp"].FailApply(fake.RootCluster)
	r.host(t, r.hosted.Record)
	if err := r.attach(t); err == nil || !strings.Contains(err.Error(), "gcp") {
		t.Fatalf("the failed apply returned %v", err)
	}
	c, err := r.down(t, DownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	gcp := cloudOf(t, c, "gcp")
	if gcp.Stages["worker-pool-deployment"].State != stages.NeverApplied || gcp.Stages["worker-cluster"].State != stages.Destroyed {
		t.Errorf("gcp's stages %+v", gcp.Stages)
	}
	if aws := cloudOf(t, c, "aws"); aws.Stages["worker-pool-deployment"].State != stages.Destroyed {
		t.Errorf("aws's stages %+v", aws.Stages)
	}
	if left := r.left(t); len(left) != 0 {
		t.Errorf("the clouds still hold %v", left)
	}
}

// A namespace setup owns goes whole between the pool deployment and the
// cluster; a delegated one loses only the Secrets setup created, each
// read back. The journal records the setup as removed.
func TestUnitSetupIsRemovedBetweenThePoolDeploymentAndTheCluster(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	if _, err := r.down(t, DownOptions{}); err != nil {
		t.Fatal(err)
	}
	c := r.written(t)
	if setup := cloudOf(t, c, "aws").Setup; !reflect.DeepEqual(*setup, SetupCleanup{State: SetupRemoved, Namespace: "iw-workers", NamespaceOwned: true, Secrets: 2}) {
		t.Errorf("aws's setup %+v", setup)
	}
	if got := r.setupRecord(t, "aws").Status; got != SetupRemoved {
		t.Errorf("the journal's setup is %q", got)
	}
	var deleted []string
	for _, call := range r.teardown.recorded() {
		if call[0] == "aws" && call[1] == "delete" {
			deleted = append(deleted, strings.Join(call[2:4], " "))
		}
	}
	if !slices.Equal(deleted, []string{"namespace iw-workers"}) {
		t.Errorf("deleted %v", deleted)
	}

	delegated := newTeardownRun(t, delegatedSetup)
	delegated.up(t)
	if _, err := delegated.down(t, DownOptions{}); err != nil {
		t.Fatal(err)
	}
	var verbs []string
	for _, call := range delegated.teardown.recorded() {
		if call[0] == "azure" {
			verbs = append(verbs, strings.Join(call[1:4], " "))
		}
	}
	want := []string{
		"delete secret management", "get secret management",
		"delete secret stable-credentials", "get secret stable-credentials",
	}
	if !slices.Equal(verbs, want) {
		t.Errorf("kubectl ran %v, want %v", verbs, want)
	}
	if setup := cloudOf(t, delegated.written(t), "azure").Setup; setup.State != SetupRemoved || setup.NamespaceOwned {
		t.Errorf("azure's setup %+v", setup)
	}
}

// A setup removal kubectl cannot verify keeps the cluster, recorded as
// kept, and fails the cloud, so a retry removes what the setup's objects
// own; the retry then passes.
func TestUnitUnverifiedSetupRemovalKeepsTheClusterForARetry(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	r.teardown.set(func(k *teardownKube) { k.unavailable = true })
	c, err := r.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup)
	for _, cloud := range workerClouds {
		cc := cloudOf(t, c, cloud)
		if cc.Passed || !strings.Contains(cc.Error, "kubectl is not installed") || !strings.Contains(cc.Error, "the cluster is kept") {
			t.Errorf("%s's cleanup %+v", cloud, cc)
		}
		if cc.Stages["worker-cluster"] != (terraform.Destroyed{State: stages.Kept}) || cc.Stages["worker-pool-deployment"].State != stages.Destroyed {
			t.Errorf("%s's stages %+v", cloud, cc.Stages)
		}
		if left, _ := r.clouds[cloud].List(); !slices.ContainsFunc(left, func(rec fake.Record) bool { return rec.Kind == fake.KindCluster }) {
			t.Errorf("%s's cluster was destroyed: %v", cloud, left)
		}
	}
	r.teardown.set(func(k *teardownKube) { k.unavailable = false })
	again, err := r.down(t, DownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if aws := cloudOf(t, again, "aws"); aws.Setup.State != SetupRemoved || aws.Stages["worker-cluster"].State != stages.Destroyed {
		t.Errorf("the retry %+v", aws)
	}
	if left := r.left(t); len(left) != 0 {
		t.Errorf("the clouds still hold %v", left)
	}
}

// With AbandonSetup, a setup removal that cannot be verified goes with
// its cluster, and the journal says so.
func TestUnitAbandonSetupDestroysTheClusterAnyway(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	r.teardown.set(func(k *teardownKube) { k.unavailable = true })
	c, err := r.down(t, DownOptions{AbandonSetup: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, cloud := range workerClouds {
		cc := cloudOf(t, c, cloud)
		if cc.Setup.State != SetupAbandonedWithCluster || !strings.Contains(cc.Setup.Error, "kubectl is not installed") ||
			cc.Stages["worker-cluster"].State != stages.Destroyed {
			t.Errorf("%s's cleanup %+v", cloud, cc)
		}
		if got := r.setupRecord(t, cloud).Status; got != SetupAbandonedWithCluster {
			t.Errorf("%s's journalled setup is %q", cloud, got)
		}
	}
	if left := r.left(t); len(left) != 0 {
		t.Errorf("the clouds still hold %v", left)
	}
	if again, err := r.down(t, DownOptions{}); err != nil || cloudOf(t, again, "aws").Setup.State != SetupAbandonedWithCluster {
		t.Errorf("a later cleanup %+v %v", again, err)
	}
}

// namespaceHeld answers kubectl as clusters whose namespace stays
// Terminating, held by a WorkerPool's finalizer, until gone says it went,
// each cloud's from its own delete.
func namespaceHeld(gone func(time.Duration) bool) func(cloud string, args []string) (int, string) {
	var mu sync.Mutex
	started := map[string]time.Time{}
	return func(cloud string, args []string) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		switch call := strings.Join(args, " "); {
		case strings.HasPrefix(call, "delete namespace"):
			started[cloud] = time.Now()
		case strings.Contains(call, "jsonpath="):
			return 0, finalizer + "; "
		case strings.HasPrefix(call, "get namespace"):
			if !gone(time.Since(started[cloud])) {
				return 0, "namespace/" + args[2] + "\n"
			}
		}
		return 0, ""
	}
}

// poolsHeld answers kubectl as clusters whose namespace holds the
// WorkerPool stable until it is released: by its controller once it is
// deleted, when finalizes is set, or else only by the removal of its
// cleanup finalizer. gcp keeps the storage Secret of a Helm release that
// Terraform did not record. Each namespace goes once its pool has.
func poolsHeld(finalizes bool) func(cloud string, args []string) (int, string) {
	var mu sync.Mutex
	released := map[string]bool{}
	pool := `{"items":[{"metadata":{"name":"stable"},"status":{"conditions":[` +
		`{"type":"Terminating","status":"False","reason":"RemoteUnavailable","message":"exchange the management key: the installation is unreachable."}]}}]}`
	return func(cloud string, args []string) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		switch call := strings.Join(args, " "); {
		case strings.Contains(call, "owner=helm"):
			if cloud == "gcp" {
				return 0, "secret/sh.helm.release.v1.workers.v1\n"
			}
		case strings.Contains(call, "jsonpath={.metadata.finalizers}"):
			if !released[cloud] {
				return 0, `["workers.infraweave.io/cleanup"]`
			}
		case strings.HasPrefix(call, "get workerpools.workers.infraweave.io"):
			if !released[cloud] {
				return 0, pool
			}
		case strings.HasPrefix(call, "delete workerpools.workers.infraweave.io"):
			released[cloud] = finalizes
		case strings.HasPrefix(call, "patch workerpools.workers.infraweave.io"):
			released[cloud] = true
		case strings.HasPrefix(call, "get namespace") && !strings.Contains(call, "jsonpath="):
			if !released[cloud] {
				return 0, "namespace/" + args[2] + "\n"
			}
		}
		return 0, ""
	}
}

// A namespace's WorkerPools are deleted while their controller still
// runs, after the pool deployment and before the hosting deployment's
// destroy, so the controller releases them before the namespace goes.
func TestUnitTeardownReleasesTheWorkerPoolsBeforeTheHostingDeploymentGoes(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	var c journal.Cleanup
	var err error
	synctest.Test(t, func(t *testing.T) {
		r.teardown.set(func(k *teardownKube) { k.answer = poolsHeld(true) })
		c, err = r.down(t, DownOptions{})
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, cloud := range workerClouds {
		order := []string{cloud + "/pool-deployment destroy", "kubectl delete " + cloud, "hosting destroy"}
		for i := 1; i < len(order); i++ {
			if before, after := r.events.index(order[i-1]), r.events.index(order[i]); before < 0 || after < 0 || before > after {
				t.Errorf("%q (%d) does not come before %q (%d)", order[i-1], before, order[i], after)
			}
		}
		if setup := cloudOf(t, c, cloud).Setup; setup.State != SetupRemoved || len(setup.FinalizersRemoved) != 0 {
			t.Errorf("%s's setup %+v", cloud, setup)
		}
	}
	var deleted []string
	for _, call := range r.teardown.recorded() {
		if call[0] == "gcp" && call[1] == "delete" {
			deleted = append(deleted, call[2])
		}
	}
	if !slices.Equal(deleted, []string{"workerpools.workers.infraweave.io", "namespace"}) {
		t.Errorf("gcp deleted %v, want its WorkerPools, then its namespace", deleted)
	}
	out := r.progress.String()
	for _, want := range []string{
		"setup: Helm release workers is left in namespace iw-workers by the pool deployment's destroy; its WorkerPools are released, and its namespace deletion removes the rest",
		"setup: deleting WorkerPools stable while their controller runs",
		"setup: WorkerPools released in ",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the progress lacks %q:\n%s", want, out)
		}
	}
}

// A WorkerPool its controller cannot release within the bound keeps its
// cleanup finalizer until the hosting deployment, the only installation it
// can be registered with, is destroyed; then the finalizer is removed,
// cleanup.json records it, and the namespace goes.
func TestUnitAWorkerPoolHeldPastTheBoundLosesItsFinalizerOnceTheHostingDeploymentIsDestroyed(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	var c journal.Cleanup
	var err error
	synctest.Test(t, func(t *testing.T) {
		r.teardown.set(func(k *teardownKube) { k.answer = poolsHeld(false) })
		c, err = r.down(t, DownOptions{})
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, cloud := range workerClouds {
		if hosting, patched := r.events.index("hosting destroy"), r.events.index("kubectl patch "+cloud); patched < 0 || hosting < 0 || patched < hosting {
			t.Errorf("%s's finalizer was removed at %d, the hosting deployment destroyed at %d", cloud, patched, hosting)
		}
		cc := cloudOf(t, c, cloud)
		if !cc.Passed || cc.Setup.State != SetupRemoved || !slices.Equal(cc.Setup.FinalizersRemoved, []string{"stable"}) {
			t.Errorf("%s's cleanup %+v, setup %+v", cloud, cc, cc.Setup)
		}
	}
	if got := cloudOf(t, r.written(t), "gcp").Setup.FinalizersRemoved; !slices.Equal(got, []string{"stable"}) {
		t.Errorf("cleanup.json records the removed finalizers of %v", got)
	}
	out := r.progress.String()
	for _, want := range []string{
		"setup: WorkerPools still terminating after 1m00s: stable (RemoteUnavailable: exchange the management key: the installation is unreachable.)",
		"setup: WorkerPools still held after 10m00s: stable (RemoteUnavailable: ",
		"setup: removed the workers.infraweave.io/cleanup finalizer of WorkerPools stable: the hosting deployment is destroyed",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the progress lacks %q:\n%s", want, out)
		}
	}
}

func TestUnitATerminatingNamespaceReportsWhatHoldsItUntilItGoes(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	synctest.Test(t, func(t *testing.T) {
		r.teardown.set(func(k *teardownKube) {
			k.answer = namespaceHeld(func(d time.Duration) bool { return d >= 65*time.Second })
		})
		if _, err := r.down(t, DownOptions{}); err != nil {
			t.Fatal(err)
		}
	})
	out := r.progress.String()
	for _, want := range []string{
		"setup: namespace iw-workers still terminating after 1m00s: " + finalizer,
		"setup: namespace iw-workers deleted in 1m05s",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the progress lacks %q:\n%s", want, out)
		}
	}
}

func TestUnitANamespaceHeldPastTheBoundNamesItsBlockers(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	var c journal.Cleanup
	var err error
	synctest.Test(t, func(t *testing.T) {
		r.teardown.set(func(k *teardownKube) { k.answer = namespaceHeld(func(time.Duration) bool { return false }) })
		c, err = r.down(t, DownOptions{})
	})
	errorIs(t, err, ErrCleanup)
	aws := cloudOf(t, c, "aws")
	if !strings.Contains(aws.Error, "could not be deleted within 50m00s: "+finalizer) {
		t.Errorf("aws's error %q", aws.Error)
	}
	if aws.Stages["worker-cluster"] != (terraform.Destroyed{State: stages.Kept}) {
		t.Errorf("a cluster whose namespace is held was destroyed: %+v", aws.Stages)
	}
}

// A failed onboarding's partial record is still offboarded, and the
// hosting deployment destroyed.
func TestUnitAFailedOnboardingIsStillOffboardedAndTheHostingDeploymentDestroyed(t *testing.T) {
	r := newTeardownRun(t)
	partial := onboard.Record{Status: onboard.StatusCreating, Organizations: []onboard.Organization{{Slug: "iwlab-org"}}}
	r.host(t, partial)
	c, err := r.down(t, DownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	offboards := r.onboarder.offboards()
	if len(offboards) != 1 || offboards[0].record.Status != onboard.StatusCreating {
		t.Fatalf("offboarded %+v", offboards)
	}
	if got := offboards[0].config.Platform; got.PublicURL != "https://"+inputs.DomainName(r.owner, labZone) || got.Issuer != "https://issuer.example.test" {
		t.Errorf("offboarding reached %+v", got)
	}
	aws := cloudOf(t, c, "aws")
	if aws.Stages["hosting-deployment"].State != stages.Destroyed || aws.Stages["worker-cluster"].State != stages.NeverApplied {
		t.Errorf("aws's stages %+v", aws.Stages)
	}
	if c.Platform.Offboarding != Offboarded {
		t.Errorf("offboarding %q", c.Platform.Offboarding)
	}
}

// A failed offboarding still destroys the hosting deployment, fails the
// cleanup and keeps the secrets. A retry finds the platform destroyed,
// and its organizations with it, so it signs in to nothing and passes.
func TestUnitAFailedOffboardingDestroysTheHostingDeploymentAndFailsTheRun(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	r.onboarder.mu.Lock()
	r.onboarder.offboardErr = errors.New("organization delete answered 503")
	r.onboarder.mu.Unlock()
	c, err := r.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup)
	if c.Platform.Offboarding != OffboardingFailed || c.Platform.Passed || !strings.Contains(c.Platform.Error, "503") {
		t.Errorf("the platform's cleanup %+v", c.Platform)
	}
	if aws := cloudOf(t, c, "aws"); aws.Stages["hosting-deployment"].State != stages.Destroyed {
		t.Errorf("the hosting deployment %+v", aws.Stages)
	}
	if _, err := os.Stat(filepath.Join(r.directory, SecretsFile)); err != nil {
		t.Errorf("the secrets went with a failed cleanup: %v", err)
	}
	again, err := r.down(t, DownOptions{})
	if err != nil || again.Platform.Offboarding != PlatformDestroyed {
		t.Fatalf("the retry %+v %v", again.Platform, err)
	}
	if n := len(r.onboarder.offboards()); n != 1 {
		t.Errorf("offboarded %d times, want the failure alone", n)
	}
}

// What gherkin feature scenarios left is recorded in evidence/leftovers.json
// and deleted by offboarding, which then counts as done, and the cleanup
// still fails naming it; a retry passes without offboarding again.
func TestUnitALeftStackFailsTheCleanupAfterOffboardingDeletedIt(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	leaked := []string{"stack acc-0a1b2c3d-left in " + onboard.AccountSlug}
	r.onboarder.mu.Lock()
	r.onboarder.leaked = leaked
	r.onboarder.mu.Unlock()
	c, err := r.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup, onboard.ErrLeftovers)
	if c.Platform.Offboarding != Offboarded || c.Platform.Passed || !strings.Contains(c.Platform.Error, leaked[0]) {
		t.Errorf("the platform's cleanup %+v", c.Platform)
	}
	var recorded []string
	if err := journal.ReadJSON(filepath.Join(r.directory, evidence.Directory, LeftoversFile), &recorded); err != nil || !slices.Equal(recorded, leaked) {
		t.Errorf("leftovers.json = %v, %v; want %v", recorded, err, leaked)
	}
	if aws := cloudOf(t, c, "aws"); aws.Stages["hosting-deployment"].State != stages.Destroyed {
		t.Errorf("the hosting deployment %+v", aws.Stages)
	}
	again, err := r.down(t, DownOptions{})
	if err != nil || again.Platform.Offboarding != Offboarded || len(r.onboarder.offboards()) != 1 {
		t.Fatalf("the retry %+v %v after %d offboardings", again.Platform, err, len(r.onboarder.offboards()))
	}
}

// A resumed cleanup never offboards, whether the journal says it was
// resumed or the caller does.
func TestUnitAResumedCleanupSkipsOffboarding(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	c, err := r.down(t, DownOptions{Resumed: true})
	if err != nil {
		t.Fatal(err)
	}
	if c.Platform.Offboarding != SkippedResumed || len(r.onboarder.offboards()) != 0 {
		t.Errorf("offboarding %q after %d calls", c.Platform.Offboarding, len(r.onboarder.offboards()))
	}
	if left := r.left(t); len(left) != 0 {
		t.Errorf("the clouds still hold %v", left)
	}
}

// An owner search that still lists a removed cluster is read again every
// ReadbackInterval until it stops.
func TestUnitReadbackWaitsOutALaggingOwnerSearch(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	r.providers["azure"].Lag(fake.KindCluster, 3)
	var c journal.Cleanup
	var elapsed time.Duration
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		var err error
		c, err = r.down(t, DownOptions{})
		elapsed = time.Since(started)
		if err != nil {
			t.Fatal(err)
		}
	})
	if elapsed != 3*ReadbackInterval {
		t.Errorf("the cleanup took %s, want three readback intervals", elapsed)
	}
	if rb := cloudOf(t, c, "azure").Readback; !rb.Passed || rb.Checks[0] != (Check{Check: readOwnerSearch, Outcome: Absent}) {
		t.Errorf("azure's readback %+v", rb)
	}
}

// A readback that waits out a lagging owner search outlasts the token a
// cloud's federation issues, and its commands start new sessions from the
// token file, so the teardown renews every cloud's credentials while it
// runs and not only as each destroy starts.
func TestUnitTeardownRenewsCredentialsThroughALongReadback(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	const passes = 40
	r.providers["azure"].Lag(fake.KindCluster, passes)
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		if _, err := r.down(t, DownOptions{}); err != nil {
			t.Fatal(err)
		}
		ended := time.Now()
		if ended.Sub(started) < passes*ReadbackInterval {
			t.Fatalf("the cleanup took %s, shorter than the lag it waits out", ended.Sub(started))
		}
		for cloud, pr := range r.providers {
			last := started
			for _, at := range append(pr.Renewals(), ended) {
				if at.Before(started) {
					continue
				}
				if gap := at.Sub(last); gap > stages.RefreshInterval {
					t.Errorf("%s went %s without a credential renewal at %s into the cleanup, longer than %s",
						cloud, gap, last.Sub(started), stages.RefreshInterval)
				}
				last = at
			}
		}
	})
}

// A kind the owner search cannot list is described by Present until it is
// absent, and counted while it remains.
func TestUnitUnlabelledResourcesAreDescribedUntilAbsent(t *testing.T) {
	r := newTeardownRun(t)
	r.providers["gcp"].Hide(fake.KindNamespace)
	r.up(t)
	r.tf["gcp"].LeaveBehind(fake.KindNamespace)
	var c journal.Cleanup
	var err error
	synctest.Test(t, func(t *testing.T) { c, err = r.down(t, DownOptions{}) })
	errorIs(t, err, ErrCleanup)
	rb := cloudOf(t, c, "gcp").Readback
	if rb.Passed || !slices.Contains(rb.Checks, Check{Check: readUnlabelled, Outcome: Present, Remaining: 1}) ||
		!slices.Contains(rb.Checks, Check{Check: readOwnerSearch, Outcome: Absent}) || rb.Reason != "still present at the deadline" {
		t.Errorf("gcp's readback %+v", rb)
	}
	if !slices.ContainsFunc(rb.Inventory, func(i InventoryOutcome) bool { return i.Kind == fake.KindNamespace && i.Outcome == Present }) {
		t.Errorf("gcp's inventory %+v", rb.Inventory)
	}
	records, _ := r.clouds["gcp"].List()
	for _, rec := range records {
		if err := r.clouds["gcp"].Remove(rec.Kind, rec.ID); err != nil {
			t.Fatal(err)
		}
	}
	again, err := r.down(t, DownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rb := cloudOf(t, again, "gcp").Readback; !rb.Passed || !slices.Contains(rb.Checks, Check{Check: readUnlabelled, Outcome: Absent}) {
		t.Errorf("gcp's readback once absent %+v", rb)
	}
}

// An answer the cloud cannot give ends the readback as unknown at once,
// and a resource that remains is present: neither passes, and the
// private files stay for the retry that does.
func TestUnitUnknownOrRemainingResourcesAreNeverReportedAbsent(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	variables := filepath.Join(r.stagePath("azure", capabilityprofile.RootWorkerPoolDeployment), terraform.VariablesFile)
	for _, method := range []string{"Owned", "Cluster"} {
		r.providers["azure"].Unavailable(method)
		c, err := r.down(t, DownOptions{})
		errorIs(t, err, ErrCleanup)
		rb := cloudOf(t, c, "azure").Readback
		if last := rb.Checks[len(rb.Checks)-1]; rb.Passed || rb.Reason != Unknown || last.Outcome != Unknown || last.Check != readReadback {
			t.Errorf("%s refused: azure's readback %+v", method, rb)
		}
		if _, err := os.Stat(variables); err != nil {
			t.Errorf("%s refused: the variables went: %v", method, err)
		}
	}
	d, _ := r.journal(t)
	var cluster struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(d.Clouds["azure"].Cluster, &cluster)
	if err := r.clouds["azure"].Put(fake.Record{Kind: fake.KindCluster, ID: cluster.ID, Labels: map[string]string{fake.OwnerLabel: r.owner}}); err != nil {
		t.Fatal(err)
	}
	var c journal.Cleanup
	var err error
	synctest.Test(t, func(t *testing.T) { c, err = r.down(t, DownOptions{}) })
	errorIs(t, err, ErrCleanup)
	rb := cloudOf(t, c, "azure").Readback
	if rb.Passed || rb.Checks[0] != (Check{Check: readOwnerSearch, Outcome: Present, Remaining: 1}) {
		t.Errorf("a remaining cluster: azure's readback %+v", rb)
	}
	outcomes := map[string]string{}
	for _, i := range rb.Inventory {
		outcomes[i.Kind] = i.Outcome
	}
	if outcomes[fake.KindCluster] != Present || outcomes[fake.KindNamespace] != Absent {
		t.Errorf("a remaining cluster: azure's inventory %v", outcomes)
	}
	if err := r.clouds["azure"].Remove(fake.KindCluster, cluster.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.down(t, DownOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(variables); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the variables outlived a passed cleanup: %v", err)
	}
}

// An inventory entry the run does not own is recorded borrowed: no
// destroy reaches it and no readback counts it.
func TestUnitBorrowedInventoryIsNeverDestroyedOrCounted(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	zone := fake.Record{Kind: "zone", ID: "zones/other", Labels: map[string]string{fake.OwnerLabel: "iw-lab-another"}}
	if err := r.clouds["azure"].Put(zone); err != nil {
		t.Fatal(err)
	}
	r.journalEntry(t, "azure", map[string]any{"kind": "zone", "id": zone.ID, "scope": "global", "owned": false, "owner": "", "lifecycle": "external"})
	c, err := r.down(t, DownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rb := cloudOf(t, c, "azure").Readback
	if !slices.Contains(rb.Inventory, InventoryOutcome{Kind: "zone", ID: zone.ID, Lifecycle: "external", Outcome: Borrowed}) {
		t.Errorf("azure's inventory %+v", rb.Inventory)
	}
	if _, ok, _ := r.clouds["azure"].Get("zone", zone.ID); !ok {
		t.Error("the borrowed zone was destroyed")
	}
}

// privateFiles are the private files of a run that attached every cloud.
func (r *teardownRun) privateFiles() []string {
	files := []string{filepath.Join(r.directory, SecretsFile), filepath.Join(r.directory, OnboardingDirectory)}
	for _, cloud := range workerClouds {
		files = append(files, filepath.Join(r.directory, cloud, KubeconfigFile))
		for _, role := range []capabilityprofile.RootRole{capabilityprofile.RootWorkerCluster, capabilityprofile.RootWorkerPoolDeployment} {
			files = append(files, filepath.Join(r.stagePath(cloud, role), terraform.VariablesFile), filepath.Join(r.stagePath(cloud, role), terraform.PlanFile))
		}
	}
	return append(files, filepath.Join(r.stagePath("", capabilityprofile.RootHostingDeployment), terraform.VariablesFile))
}

func TestUnitPrivateFilesAndRunStateSurviveAFailedCleanup(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	r.providers["gcp"].Unavailable("Owned")
	c, err := r.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup)
	if c.PrivateInputsRemoved {
		t.Error("a failed cleanup says it removed the private inputs")
	}
	for _, f := range r.privateFiles() {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("a failed cleanup removed %s: %v", f, err)
		}
	}
	if _, found, err := r.store.Get(t.Context(), runstate.JournalKey(r.owner)); err != nil || !found {
		t.Errorf("a failed cleanup removed the run state: %t %v", found, err)
	}
}

func TestUnitPrivateFilesAndRunStateAreRemovedAfterAPassedCleanup(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	c, err := r.down(t, DownOptions{})
	if err != nil || !c.PrivateInputsRemoved || !r.written(t).PrivateInputsRemoved {
		t.Fatalf("the cleanup %+v %v", c, err)
	}
	for _, f := range r.privateFiles() {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s outlived the cleanup: %v", f, err)
		}
	}
	if owners, err := r.store.Owners(t.Context()); err != nil || len(owners) != 0 {
		t.Errorf("the store still holds %v %v", owners, err)
	}
	if _, err := os.Stat(filepath.Join(r.stagePath("aws", capabilityprofile.RootWorkerCluster), terraform.StateFile)); err != nil {
		t.Errorf("the state a repeated cleanup lists went: %v", err)
	}
}

// A second Down over a passed cleanup finds every stage empty or never
// applied, reads back again, and passes without offboarding again.
func TestUnitDownTwiceStillPasses(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	if _, err := r.down(t, DownOptions{}); err != nil {
		t.Fatal(err)
	}
	again, err := r.down(t, DownOptions{})
	if err != nil || !again.Passed {
		t.Fatalf("the second cleanup %+v %v", again, err)
	}
	for _, cloud := range workerClouds {
		for role, st := range cloudOf(t, again, cloud).Stages {
			if st.State != stages.Empty && st.State != stages.NeverApplied {
				t.Errorf("%s %s is %s", cloud, role, st.State)
			}
		}
	}
	if again.Platform.Offboarding != Offboarded || len(r.onboarder.offboards()) != 1 {
		t.Errorf("the second cleanup offboarded: %q after %d calls", again.Platform.Offboarding, len(r.onboarder.offboards()))
	}
}

// A run applied by one Platform is cleaned by another in a fresh
// directory that Resume rebuilt from the store alone: it reaches each
// cluster through a kubeconfig written from the cluster stage, skips
// offboarding, and leaves nothing.
func TestUnitDownFromAFreshProcessDestroysEverything(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	if err := os.RemoveAll(r.directory); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(t.TempDir(), "resumed")
	if _, err := runstate.Resume(t.Context(), r.store, r.owner, fresh); err != nil {
		t.Fatal(err)
	}
	p := &Platform{
		Root: "repository", Terraform: "terraform", Commands: r.router, Kube: r.teardown, Providers: r.platform.Providers,
		Environment: r.platform.Environment, RunState: r.store, Onboarder: r.onboarder, Externals: r.platform.Externals,
		Getenv: r.platform.Getenv,
	}
	c, err := p.Down(t.Context(), testinfrastructure.Run{Directory: fresh, Owner: r.owner})
	if err != nil {
		t.Fatal(err)
	}
	if left := r.left(t); len(left) != 0 {
		t.Errorf("the clouds still hold %v", left)
	}
	if c.Platform.Offboarding != SkippedResumed || len(r.onboarder.offboards()) != 0 {
		t.Errorf("offboarding %q", c.Platform.Offboarding)
	}
	for _, call := range r.teardown.recorded() {
		if call[1] == "delete" && call[0] == "" {
			t.Errorf("kubectl %v named no kubeconfig", call)
		}
	}
	if _, err := os.Stat(filepath.Join(fresh, "aws", KubeconfigFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the kubeconfig the cleanup wrote outlived it: %v", err)
	}
	if owners, err := r.store.Owners(t.Context()); err != nil || len(owners) != 0 {
		t.Errorf("the store still holds %v %v", owners, err)
	}
}

// Every wait of a teardown counts against the one deadline of the
// journal's cleanup bound: a cloud whose owner search never empties
// spends it, and the readback ends at it.
func TestUnitDownSharesOneCleanupDeadline(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	r.rewriteJournal(t, func(d *journal.Deployment) { d.CleanupSeconds = 120 })
	r.providers["azure"].Lag(fake.KindCluster, 1000)
	var c journal.Cleanup
	var err error
	var elapsed time.Duration
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		c, err = r.down(t, DownOptions{})
		elapsed = time.Since(started)
	})
	errorIs(t, err, ErrCleanup)
	if elapsed != 120*time.Second {
		t.Errorf("the cleanup took %s, want its 2m00s bound once", elapsed)
	}
	if rb := cloudOf(t, c, "azure").Readback; rb.Reason != "still present at the deadline" {
		t.Errorf("azure's readback %+v", rb)
	}
	if aws := cloudOf(t, c, "aws"); aws.Stages["hosting-deployment"].State != stages.Destroyed {
		t.Errorf("the hosting deployment beside azure's readback: %+v", aws)
	}
}

// A journal without a cleanup bound or parallelism takes the hosting
// environment's: its cleanupSeconds is the deadline and its parallelism
// bounds how many clouds tear down at once; the journal's own win.
func TestUnitDownTakesItsBoundsFromTheJournalOrTheEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name        string
		parallelism int
		want        int
	}{{"the environment's", 0, 3}, {"the journal's", 1, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTeardownRun(t)
			r.up(t)
			r.rewriteJournal(t, func(d *journal.Deployment) { d.Parallelism = tc.parallelism })
			r.providers["gcp"].Lag(fake.KindCluster, 1000)
			var elapsed time.Duration
			synctest.Test(t, func(t *testing.T) {
				r.teardown.set(func(k *teardownKube) { k.hold = time.Second })
				started := time.Now()
				_, _ = r.down(t, DownOptions{})
				elapsed = time.Since(started)
			})
			if want := time.Duration(r.env.ManagedCloudPlatform.Bounds.CleanupSeconds) * time.Second; elapsed != want {
				t.Errorf("the cleanup took %s, want the environment's %s", elapsed, want)
			}
			r.teardown.mu.Lock()
			most := r.teardown.most
			r.teardown.mu.Unlock()
			if most != tc.want {
				t.Errorf("%d clouds tore down at once, want %d", most, tc.want)
			}
		})
	}
}

// A worker cluster whose destroy outlasts every other stage's, as a
// regional GKE cluster's does, never holds the hosting deployment back:
// once every cloud's pool deployment is gone the platform is offboarded
// and its deployment destroyed beside the clusters, and the slow cluster
// still ends within its own bound and the cleanup's.
func TestUnitASlowWorkerClusterNeverStarvesTheHostingDeployment(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	r.router.slowDestroy("gcp/cluster", 35*time.Minute)
	var c journal.Cleanup
	var err error
	var started time.Time
	synctest.Test(t, func(t *testing.T) {
		started = time.Now()
		c, err = r.down(t, DownOptions{})
	})
	if err != nil {
		t.Fatal(err)
	}
	hosting, gcp := r.router.destroyEnded("hosting"), r.router.destroyEnded("gcp/cluster")
	if hosting.IsZero() || hosting.Sub(started) >= time.Minute {
		t.Errorf("the hosting deployment's destroy ended at %s, want within a minute of the cleanup's start", hosting.Sub(started))
	}
	if gcp.Sub(started) < 35*time.Minute {
		t.Errorf("gcp's cluster destroy ended at %s, want after its 35 minutes", gcp.Sub(started))
	}
	if !c.Passed {
		t.Errorf("the cleanup %+v", c)
	}
	for cloud, role := range map[string]string{"aws": "hosting-deployment", "gcp": "worker-cluster"} {
		if got := cloudOf(t, c, cloud).Stages[role]; got.State != stages.Destroyed || !got.EmptyState {
			t.Errorf("%s %s: %+v", cloud, role, got)
		}
	}
	if left := r.left(t); len(left) != 0 {
		t.Errorf("the clouds still hold %v", left)
	}
}

// Each stage's destroy runs under the bound sized for its role on its
// cloud, never the whole cleanup bound; a bound past the cleanup's
// deadline is cut to the time left.
func TestUnitEachStageDestroysWithinItsSizedBound(t *testing.T) {
	sized := map[string]time.Duration{
		"aws/ci-identity":       5 * time.Minute,
		"aws/pool-deployment":   10 * time.Minute,
		"azure/pool-deployment": 10 * time.Minute,
		"gcp/pool-deployment":   10 * time.Minute,
		"aws/cluster":           15 * time.Minute,
		"azure/cluster":         20 * time.Minute,
		"gcp/cluster":           40 * time.Minute,
		"hosting":               25 * time.Minute,
	}
	for _, tc := range []struct {
		name    string
		cleanup int
	}{{"the sized bounds", 0}, {"the time left", 120}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTeardownRun(t)
			r.addRoots(ciIdentity)
			r.up(t)
			r.applyAdded(t, "aws", ciIdentity)
			if tc.cleanup > 0 {
				r.rewriteJournal(t, func(d *journal.Deployment) { d.CleanupSeconds = tc.cleanup })
			}
			synctest.Test(t, func(t *testing.T) {
				if _, err := r.down(t, DownOptions{}); err != nil {
					t.Fatal(err)
				}
			})
			got := r.router.destroyBounds()
			if !slices.Equal(slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(sized))) {
				t.Fatalf("destroyed %v, want %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(sized)))
			}
			for name, bound := range got {
				want := sized[name]
				if tc.cleanup > 0 {
					want = time.Duration(tc.cleanup) * time.Second
				}
				if bound != want {
					t.Errorf("%s destroyed within %s, want %s", name, bound, want)
				}
			}
		})
	}
}

// Azure deletes a Container Apps environment in more than 25 minutes, and the
// hosting deployment's network goes only after it.
func TestUnitAzuresHostingDeploymentIsDestroyedWithinABoundOfItsOwn(t *testing.T) {
	for cloud, want := range map[string]time.Duration{"aws": 25 * time.Minute, "azure": 40 * time.Minute, "gcp": 25 * time.Minute} {
		if got := destroyBound(capabilityprofile.RootHostingDeployment, cloud); got != want {
			t.Errorf("%s destroys its hosting deployment within %s, want %s", cloud, got, want)
		}
	}
}

// Each cloud hosting environment's cleanup bound holds the longest
// teardown its stages' destroy bounds allow, so raising one of them past
// the cleanup bound fails here before a live run finds it.
func TestUnitEveryCloudCleanupBoundHoldsTheLongestTeardown(t *testing.T) {
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	longest := LongestTeardown()
	for _, name := range capabilityprofile.WorkerPoolClouds {
		env, err := c.Environment(name)
		if err != nil || env.ManagedCloudPlatform == nil {
			t.Fatalf("%s: %+v, %v", name, env, err)
		}
		if got := time.Duration(env.ManagedCloudPlatform.Bounds.CleanupSeconds) * time.Second; got < longest {
			t.Errorf("%s's cleanup bound %s is shorter than the longest teardown, %s", name, got, longest)
		}
	}
}

// addRoots adds roles outside the four a run applies to the environment,
// each on the fixture cluster root, in this apply order.
func (r *teardownRun) addRoots(roles ...capabilityprofile.RootRole) {
	m := *r.env.ManagedCloudPlatform
	m.Roots = slices.Clone(m.Roots)
	for _, role := range roles {
		m.Roots = append(m.Roots, capabilityprofile.Root{Role: role, Path: "added/" + string(role) + "/" + fake.RootCluster})
	}
	r.env.ManagedCloudPlatform = &m
}

// applyAdded applies the added role's stage under cloud as the engine
// lays a stage out, journalling it applying first and applied after, as
// the root's own apply will.
func (r *teardownRun) applyAdded(t *testing.T, cloud string, role capabilityprofile.RootRole) {
	t.Helper()
	st := stages.Stage{Cloud: cloud, Role: role}
	ts := &terraform.Stage{
		Directory: st.Directory(r.directory), Root: filepath.Join("repository", "added", string(role), fake.RootCluster),
		Terraform: "terraform", Runner: r.engine.Processes, Env: []string{"PATH=/bin"},
	}
	if err := os.MkdirAll(ts.Directory, 0o700); err != nil {
		t.Fatal(err)
	}
	j := r.engine.Journal
	if _, err := ts.Up(t.Context(), terraform.Up{
		Variables: map[string]any{
			"ownership": j.Ownership(), "cloud": map[string]string{"provider": cloud},
			"cluster_id": cloud + "/" + string(role), "name": string(role), "endpoint": "https://added.example.test", "ca_certificate": "ca",
		},
		Bound: time.Minute, Output: "cluster",
		Applying: func() error { return j.Stage(cloud, string(role), stages.StatusApplying, nil) },
		Applied:  func() error { return j.Stage(cloud, string(role), stages.StatusApplied, nil) },
	}); err != nil {
		t.Fatal(err)
	}
}

const (
	ciIdentity   capabilityprofile.RootRole = "ci-identity"
	relyingParty capabilityprofile.RootRole = "relying-party"
)

func TestUnitAddedStagesAreDestroyedFirstLastAppliedFirst(t *testing.T) {
	r := newTeardownRun(t)
	r.addRoots(ciIdentity, relyingParty)
	r.up(t)
	r.applyAdded(t, "aws", ciIdentity)
	r.applyAdded(t, "aws", relyingParty)
	c, err := r.down(t, DownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := r.destroys()
	if len(got) < 3 || got[0] != "aws/relying-party" || got[1] != "aws/ci-identity" {
		t.Errorf("destroyed %v, want the added stages first, last applied first", got)
	}
	if aws := cloudOf(t, c, "aws"); aws.Stages[string(ciIdentity)].State != stages.Destroyed {
		t.Errorf("aws's stages %+v", aws.Stages)
	}
	if left := r.left(t); len(left) != 0 {
		t.Errorf("the clouds still hold %v", left)
	}
}

// A role the environment has no root for cannot be destroyed, and fails
// its cloud.
func TestUnitAnAddedStageWithoutARootFailsItsCloud(t *testing.T) {
	r := newTeardownRun(t)
	r.addRoots(ciIdentity)
	r.up(t)
	r.applyAdded(t, "aws", ciIdentity)
	r.env.ManagedCloudPlatform.Roots = r.env.ManagedCloudPlatform.Roots[:len(r.env.ManagedCloudPlatform.Roots)-1]
	c, err := r.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup)
	if aws := cloudOf(t, c, "aws"); !strings.Contains(aws.Error, "no ci-identity root for aws") {
		t.Errorf("aws's cleanup %+v", aws)
	}
}

// repository is a journalled repository entry of the run's GitHub organization.
func repository(owner, id string) map[string]any {
	return map[string]any{"kind": KindGitHubRepository, "id": id, "scope": "global", "owned": true, "owner": owner, "lifecycle": "deployment"}
}

func TestUnitAnExternalResourceIsReadBackUntilAbsent(t *testing.T) {
	r := newTeardownRun(t)
	r.addRoots(ciIdentity)
	r.up(t)
	r.applyAdded(t, "aws", ciIdentity)
	id := labOrganization + "/extra"
	r.journalEntry(t, "aws", repository(r.owner, id))
	// Present before the destroy, and twice more after it.
	r.external.set(id, 3, nil)
	var c journal.Cleanup
	var elapsed time.Duration
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		var err error
		c, err = r.down(t, DownOptions{})
		elapsed = time.Since(started)
		if err != nil {
			t.Fatal(err)
		}
	})
	if elapsed != 2*ReadbackInterval {
		t.Errorf("the readback took %s, want two intervals", elapsed)
	}
	if !slices.Contains(c.Externals, journal.External{Kind: KindGitHubRepository, ID: publicID(id), Outcome: Absent}) {
		t.Errorf("the externals %+v", c.Externals)
	}
}

// publicID is a repository of the lab's organization as a cleanup record
// names it.
func publicID(id string) string {
	return strings.Replace(id, labOrganization, "[LAB_GITHUB_ORGANIZATION]", 1)
}

// An answer outside the clouds that cannot be read is unknown, never
// absent, and fails the cleanup.
func TestUnitAnExternalReadbackErrorIsNeverAbsent(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	r.external.set(r.sourcesID(), 0, errors.New("GET /repos answered HTTP 403"))
	c, err := r.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup, ErrExternal)
	if len(c.Externals) != 1 || c.Externals[0].Outcome != Unknown || !strings.Contains(c.Externals[0].Error, "403") {
		t.Errorf("the externals %+v", c.Externals)
	}
	if c.PrivateInputsRemoved {
		t.Error("an unknown answer removed the private inputs")
	}
}

// An entry outside the clouds that its stage's destroy never saw present
// is unknown, as a credential that cannot see a private repository is
// told it is absent: its stage is not destroyed and the cleanup fails,
// naming it.
func TestUnitAnExternalNeverSeenPresentIsUnknown(t *testing.T) {
	r := newTeardownRun(t)
	r.addRoots(ciIdentity)
	r.up(t)
	r.applyAdded(t, "aws", ciIdentity)
	id := labOrganization + "/unseen"
	r.journalEntry(t, "aws", repository(r.owner, id))
	c, err := r.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup, ErrExternal)
	if !strings.Contains(c.Error, publicID(id)) {
		t.Errorf("the error %q does not name %s", c.Error, publicID(id))
	}
	i := slices.IndexFunc(c.Externals, func(x journal.External) bool { return x.ID == publicID(id) })
	if i < 0 || c.Externals[i].Outcome != Unknown || !strings.Contains(c.Externals[i].Error, "never seen present") {
		t.Errorf("the externals %+v", c.Externals)
	}
	if slices.Contains(r.destroys(), "aws/ci-identity") {
		t.Error("the stage of an entry never seen present was destroyed")
	}
}

// An owned entry of a kind nothing reads fails the cleanup, naming the
// kind: a kind outside the clouds no External reads, and every kind of a
// cloud without a provider.
func TestUnitAnOwnedInventoryKindNothingReadsFailsCleanup(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	r.journalEntry(t, "aws", map[string]any{"kind": "github:team", "id": labOrganization + "/team", "scope": "global", "owned": true, "owner": r.owner, "lifecycle": "deployment"})
	c, err := r.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup, ErrExternal)
	if !slices.Contains(c.Externals, journal.External{Kind: "github:team", ID: publicID(labOrganization + "/team"), Outcome: Unknown, Error: "nothing reads kind github:team"}) {
		t.Errorf("the externals %+v", c.Externals)
	}
	if !strings.Contains(c.Error, "github:team") {
		t.Errorf("the error %q does not name the kind", c.Error)
	}

	unread := newTeardownRun(t)
	unread.up(t)
	unread.platform.Providers = &provider.Registry{}
	for _, cloud := range []string{"aws", "azure"} {
		pr, _ := r.platform.Providers.Lookup(cloud)
		unread.platform.Providers.Register(pr)
	}
	c, err = unread.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup)
	if !slices.ContainsFunc(c.Externals, func(x journal.External) bool {
		return x.Kind == fake.KindCluster && x.Error == "nothing reads kind cluster"
	}) {
		t.Errorf("the externals of a cloud without a provider %+v", c.Externals)
	}
}

// The run's source repository is read by name whether or not a stage
// journalled it: one that answers fails the cleanup, and one whose
// organization is not set is unknown.
func TestUnitTheRunsSourceRepositoryIsReadBackByName(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	r.external.set(r.sourcesID(), -1, nil)
	var c journal.Cleanup
	var err error
	synctest.Test(t, func(t *testing.T) { c, err = r.down(t, DownOptions{}) })
	errorIs(t, err, ErrCleanup, ErrExternal)
	if !slices.Contains(c.Externals, journal.External{Kind: KindGitHubRepository, ID: publicID(r.sourcesID()), Outcome: Present}) {
		t.Errorf("the externals %+v", c.Externals)
	}
	if !slices.Contains(r.external.questions(), r.sourcesID()) {
		t.Errorf("asked %v", r.external.questions())
	}

	r.platform.Getenv = func(string) string { return "" }
	c, err = r.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup, ErrExternal)
	want := journal.External{Kind: KindGitHubRepository, ID: journal.SourcesRepository(r.owner), Outcome: Unknown, Error: "LAB_GITHUB_ORGANIZATION is not set"}
	if !slices.Contains(c.Externals, want) {
		t.Errorf("the externals without an organization %+v", c.Externals)
	}
}

// The runner's services are removed through their own platform, and a
// later cleanup finds them gone.
func TestUnitDownRemovesTheRunnersServices(t *testing.T) {
	h := newHosting(t)
	fc := &fake.Cloud{Directory: t.TempDir()}
	registry := &provider.Registry{}
	registry.Register(fake.New("aws", fc))
	ev := &events{}
	rt := &router{hosting: "aws", clouds: map[string]*fake.Terraform{"aws": {Cloud: fc}}, events: ev, other: h.services}
	h.engine.Processes = command.NewProcesses(rt)
	h.platform.Commands, h.platform.Providers, h.platform.RunState = rt, registry, h.store
	h.platform.Externals = []External{newFakeExternal(KindGitHubRepository)}
	h.platform.Getenv = func(string) string { return labOrganization }
	if _, err := h.host(t); err != nil {
		t.Fatal(err)
	}
	c, err := h.platform.Down(t.Context(), h.run)
	if err != nil {
		t.Fatal(err)
	}
	if c.Runner == nil || !c.Runner.Passed || c.Runner.EmptyState == nil {
		t.Errorf("the runner's cleanup %+v", c.Runner)
	}
	if _, err := os.Stat(filepath.Join(h.run.Directory, ServicesDirectory, journal.CleanupFile)); err != nil {
		t.Errorf("the services' cleanup record: %v", err)
	}
	if left, _ := fc.List(); len(left) != 0 {
		t.Errorf("the cloud still holds %v", left)
	}
	if again, err := h.platform.Down(t.Context(), h.run); err != nil || !again.Runner.Passed {
		t.Errorf("a second cleanup %+v %v", again.Runner, err)
	}
}

// A cleanup refuses, recording why in cleanup.json, a directory without
// a journal, a journal of another kind, a run without a run-state store
// and a journal and environment without a cleanup bound.
func TestUnitDownRefusesWhatItCannotTearDown(t *testing.T) {
	r := newTeardownRun(t)
	empty := t.TempDir()
	if c, err := r.platform.Down(t.Context(), testinfrastructure.Run{Directory: empty}); !errors.Is(err, ErrCleanup) || c.Error == "" {
		t.Errorf("a directory without a journal: %+v %v", c, err)
	}
	if _, err := os.Stat(filepath.Join(empty, journal.CleanupFile)); err != nil {
		t.Errorf("no cleanup.json for a refused cleanup: %v", err)
	}
	local := t.TempDir()
	if err := journal.Write(local, &journal.Deployment{Schema: journal.Schema, Owner: r.owner, HostingEnvironment: "local-machine"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.platform.Down(t.Context(), testinfrastructure.Run{Directory: local}); err == nil || !strings.Contains(err.Error(), `kind ""`) {
		t.Errorf("a local journal: %v", err)
	}
	store := r.platform.RunState
	r.platform.RunState = nil
	if _, err := r.down(t, DownOptions{}); !errors.Is(err, ErrNoRunState) {
		t.Errorf("no store: %v", err)
	}
	r.platform.RunState = store
	r.env.ManagedCloudPlatform.Bounds.CleanupSeconds = 0
	if _, err := r.down(t, DownOptions{}); err == nil || !strings.Contains(err.Error(), "cleanup bound") {
		t.Errorf("no cleanup bound: %v", err)
	}
	r.platform.Environment = func(string) (capabilityprofile.Environment, error) {
		return capabilityprofile.Environment{}, errors.New("no catalogue")
	}
	if _, err := r.down(t, DownOptions{}); !errors.Is(err, ErrCleanup) {
		t.Errorf("no environment: %v", err)
	}
	r.platform.Environment = nil
	r.platform.RunState = failingStore{store}
	r.env.ManagedCloudPlatform.Bounds.CleanupSeconds = 600
	r.platform.Environment = func(string) (capabilityprofile.Environment, error) { return r.env, nil }
	if _, err := r.down(t, DownOptions{}); !errors.Is(err, errStoreDown) {
		t.Errorf("a store that refuses the journal: %v", err)
	}
}

var errStoreDown = errors.New("the store is down")

// failingStore refuses every Put and Delete.
type failingStore struct{ runstate.Store }

func (failingStore) Put(context.Context, string, []byte) error { return errStoreDown }
func (failingStore) Delete(context.Context, string) error      { return errStoreDown }

// delegatedSetup gives every cloud's setup a namespace it does not own.
func delegatedSetup(_ string, v map[string]any) {
	v["deployment"].(map[string]any)["namespace"] = map[string]any{"name": "iw-workers", "setup_owned": false}
}

// A Secret kubectl cannot delete, or still lists, is not verified gone:
// the cloud fails naming it and keeps its cluster.
func TestUnitASecretNotVerifiedGoneKeepsTheCluster(t *testing.T) {
	for name, tc := range map[string]struct {
		answer func(string, []string) (int, string)
		want   string
	}{
		"refused": {func(_ string, a []string) (int, string) {
			if a[0] == "delete" {
				return 1, ""
			}
			return 0, ""
		}, "Secret management could not be deleted"},
		"unread": {func(_ string, a []string) (int, string) {
			if a[0] == "get" {
				return 1, ""
			}
			return 0, ""
		}, "Secret management is not verified absent"},
		"still listed": {func(_ string, a []string) (int, string) {
			if a[0] == "get" {
				return 0, "secret/" + a[2] + "\n"
			}
			return 0, ""
		}, "Secret management is not verified absent"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newTeardownRun(t, delegatedSetup)
			r.up(t)
			r.teardown.set(func(k *teardownKube) { k.answer = tc.answer })
			c, err := r.down(t, DownOptions{})
			errorIs(t, err, ErrCleanup)
			azure := cloudOf(t, c, "azure")
			if !strings.Contains(azure.Error, tc.want) || !strings.Contains(azure.Error, "the cluster is kept") {
				t.Errorf("azure's error %q, want %q", azure.Error, tc.want)
			}
			if azure.Stages["worker-cluster"] != (terraform.Destroyed{State: stages.Kept}) {
				t.Errorf("the cluster was destroyed: %+v", azure.Stages)
			}
		})
	}
}

// A cleanup whose record cannot be written fails, whatever it found.
func TestUnitACleanupRecordThatCannotBeWrittenFailsTheCleanup(t *testing.T) {
	r := newTeardownRun(t)
	if err := os.Mkdir(filepath.Join(r.directory, journal.CleanupFile), 0o700); err != nil {
		t.Fatal(err)
	}
	r.external.set(r.sourcesID(), 0, nil)
	c, err := r.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup)
	if c.Passed || !strings.Contains(err.Error(), "cleanup record") {
		t.Errorf("the cleanup %+v %v", c, err)
	}
}

// A cloud whose teardown stops before its cluster keeps the cluster for
// a retry, and the cleanup still reads the kept stage's state back: its
// row says kept, and the cloud's failure names the stage and what its
// state still holds.
func TestUnitAStageTheTeardownKeptIsReadBackAndNamed(t *testing.T) {
	r := newTeardownRun(t)
	r.up(t)
	r.tf["gcp"].FailDestroy(fake.RootPoolDeployment)
	c, err := r.down(t, DownOptions{})
	errorIs(t, err, ErrCleanup)
	gcp := cloudOf(t, c, "gcp")
	for role, want := range map[string]string{"worker-pool-deployment": stages.Kept, "worker-cluster": stages.Kept} {
		if got := gcp.Stages[role]; got.State != want || got.EmptyState {
			t.Errorf("gcp %s: %+v, want %s with resources", role, got, want)
		}
	}
	for _, want := range []string{"gcp worker-cluster still holds 1 resource", "gcp worker-pool-deployment still holds 1 resource"} {
		if !strings.Contains(gcp.Error, want) {
			t.Errorf("gcp's failure %q does not name %q", gcp.Error, want)
		}
	}
	if gcp.Passed {
		t.Error("gcp passed with its cluster kept")
	}
	if aws := cloudOf(t, c, "aws"); !aws.Passed || aws.Stages["worker-cluster"].State != stages.Destroyed {
		t.Errorf("aws's cleanup %+v", aws)
	}
}
