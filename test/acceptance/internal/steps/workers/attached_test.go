package workers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/weaveplatform/infraweave/internal/agent/controller"
	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

const attachedNamespace = "iw-workers"

// workerPool is a WorkerPool resource of attachedNamespace, its status
// recording poolID unless it is empty.
func workerPool(name, poolID string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": controller.Group + "/" + controller.Version, "kind": "WorkerPool",
		"metadata": map[string]any{"name": name, "namespace": attachedNamespace},
		"spec":     map[string]any{"mode": controller.Managed, "capacity": int64(1)},
	}}
	if poolID != "" {
		_ = unstructured.SetNestedField(u.Object, poolID, "status", "poolID")
	}
	return u
}

// workerResource is a Worker resource of attachedNamespace of the pool
// poolID, registered as workerID and assigned run unless it is empty.
func workerResource(name, poolID, workerID, run string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": controller.Group + "/" + controller.Version, "kind": "Worker",
		"metadata": map[string]any{"name": name, "namespace": attachedNamespace},
		"spec":     map[string]any{"poolID": poolID, "slot": int64(0)},
		"status":   map[string]any{"workerID": workerID},
	}}
	if run != "" {
		_ = unstructured.SetNestedField(u.Object, map[string]any{"runID": run, "state": "PLANNING"}, "status", "assignment")
	}
	return u
}

// fakeCluster is a fake dynamic client holding objects, which lists and
// watches WorkerPools and Workers.
func fakeCluster(objects ...runtime.Object) *dynamicfake.FakeDynamicClient {
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		controller.PoolResource: "WorkerPoolList", controller.WorkerResource: "WorkerList",
	}, objects...)
}

// attachedWorld is a world whose deployment manifest attaches the pools
// "stable" and "second" on aws and "stable" on azure, every entry in
// attachedNamespace, and whose evidence directory is out.
func attachedWorld(out string) *harness.World {
	manifest := &deployment.Manifest{Workers: []deployment.WorkerHosting{
		{
			Provider: "aws", ClusterID: "arn:aws:eks:eu-west-1:000000000000:cluster/lab-workers", Namespace: attachedNamespace,
			Pools: []string{"stable", "second"}, Capacity: 2, Kubeconfig: "/run/aws/kubeconfig.json",
		},
		{Provider: "azure", ClusterID: "aks", Namespace: attachedNamespace, Pools: []string{"stable"}, Capacity: 1},
	}}
	return &harness.World{Suite: &harness.Suite{Deployment: manifest, Out: out}, IDs: map[string]string{}}
}

// withCluster are attached steps of w whose every kubeconfig reaches c.
func withCluster(w *harness.World, c dynamic.Interface) *attachedSteps {
	return &attachedSteps{w: w, kube: func(string) (dynamic.Interface, error) { return c, nil }, pools: map[string]*attachedPool{}}
}

func TestUnitAnAttachedPoolStepFailsNamingTheCloudWithoutAPool(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		manifest bool
		n        int
		cloud    string
		want     string
	}{
		{"no workers section", false, 1, "aws", "this run deployed no managed cloud workers"},
		{"no entry for the cloud", true, 1, "gcp", "the run attached no pool on the worker pool cloud gcp, so no pool 1"},
		{"no such pool", true, 3, "aws", "the worker pool cloud aws attached 2 pools, so no pool 3"},
		{"pool zero", true, 0, "azure", "the worker pool cloud azure attached 1 pools, so no pool 0"},
		{"no kubeconfig", true, 1, "azure", "the workers entry of the worker pool cloud azure names no kubeconfig"},
	} {
		w := attachedWorld(t.TempDir())
		if !tc.manifest {
			w.Suite.Deployment = nil
		}
		err := withCluster(w, fakeCluster()).attached(t.Context(), "pool", tc.n, tc.cloud)
		if !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), tc.cloud) {
			t.Errorf("%s: %v; want %q", tc.name, err, tc.want)
		}
		if len(w.IDs) != 0 {
			t.Errorf("%s kept %v", tc.name, w.IDs)
		}
	}
	w := attachedWorld(t.TempDir())
	unreachable := errors.New("no cluster")
	a := &attachedSteps{w: w, kube: func(string) (dynamic.Interface, error) { return nil, unreachable }, pools: map[string]*attachedPool{}}
	if err := a.attached(t.Context(), "pool", 1, "aws"); !errors.Is(err, unreachable) || !errors.Is(err, harness.ErrStep) {
		t.Errorf("an unreachable cluster = %v", err)
	}
	if err := withCluster(w, fakeCluster()).connected(t.Context(), "h", 1, "absent", "A"); !errors.Is(err, harness.ErrStep) ||
		!strings.Contains(err.Error(), `no pool "absent"`) {
		t.Errorf("an unkept pool = %v", err)
	}
}

func TestUnitAnAttachedPoolKeepsItsPoolIDFromTheWorkerPoolStatus(t *testing.T) {
	t.Parallel()
	cluster := fakeCluster(workerPool("stable", "01JPOOLSTABLE0000000000000"), workerPool("second", ""))
	w := attachedWorld(t.TempDir())
	a := withCluster(w, cluster)
	t.Cleanup(a.stop)
	// The controller records a Managed pool's ID once the server answers
	// its creation, so the step reads the pool until it does: here, from
	// the third read on.
	var reads atomic.Int32
	cluster.PrependReactor("get", "workerpools", func(action k8stesting.Action) (bool, runtime.Object, error) {
		get, ok := action.(k8stesting.GetAction)
		if !ok || get.GetName() != "second" || reads.Add(1) < 3 {
			return false, nil, nil
		}
		return true, workerPool("second", "01JPOOLSECOND0000000000000"), nil
	})
	if err := a.attached(t.Context(), "b", 2, "aws"); err != nil {
		t.Fatal(err)
	}
	if err := a.attached(t.Context(), "a", 1, "aws"); err != nil {
		t.Fatal(err)
	}
	if reads.Load() < 3 {
		t.Errorf("the pool was read %d times; want until its status records the ID", reads.Load())
	}
	if got := w.Resolve("{a} {b} {b.kubeconfig} {b.namespace} {b.provider} {b.clusterId}"); got !=
		"01JPOOLSTABLE0000000000000 01JPOOLSECOND0000000000000 /run/aws/kubeconfig.json iw-workers aws arn:aws:eks:eu-west-1:000000000000:cluster/lab-workers" {
		t.Errorf("resolved %q", got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	unset := attachedWorld(t.TempDir())
	unset.Suite.Deployment.Workers[0].Pools = []string{"pending"}
	if err := withCluster(unset, fakeCluster(workerPool("pending", ""))).attached(ctx, "p", 1, "aws"); !errors.Is(err, harness.ErrStep) ||
		!strings.Contains(err.Error(), "the WorkerPool pending on aws to record its pool ID") {
		t.Errorf("a pool whose status records no ID = %v", err)
	}
}

func TestUnitPlacementIsReadFromTheWorkersAssignments(t *testing.T) {
	t.Parallel()
	const stable, second = "01JPOOLSTABLE0000000000000", "01JPOOLSECOND0000000000000"
	// A Worker the list finds already holds a run; the others are assigned
	// after attachment, and the first's assignment is then cleared, as
	// the controller clears it once the run ends.
	cluster := fakeCluster(workerPool("stable", stable), workerPool("second", second),
		workerResource("stable-0", stable, "01JWORKERLISTED00000000000", "01JRUNLISTED00000000000000"))
	out := t.TempDir()
	w := attachedWorld(out)
	a := withCluster(w, cluster)
	t.Cleanup(a.stop)
	for name, n := range map[string]int{"a": 1, "b": 2} {
		if err := a.attached(t.Context(), name, n, "aws"); err != nil {
			t.Fatal(err)
		}
	}
	workers := cluster.Resource(controller.WorkerResource).Namespace(attachedNamespace)
	ctx := t.Context()
	if _, err := workers.Create(ctx, workerResource("stable-1", stable, "01JWORKERSTABLE00000000000", "01jrunone00000000000000000"), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := workers.Create(ctx, workerResource("second-0", second, "01JWORKERSECOND00000000000", "01JRUNTWO00000000000000000"), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := workers.Update(ctx, workerResource("stable-1", stable, "01JWORKERSTABLE00000000000", ""), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	w.IDs["one"], w.IDs["two"], w.IDs["listed"], w.IDs["never"] =
		"01JRUNONE00000000000000000", "01JRUNTWO00000000000000000", "01JRUNLISTED00000000000000", "01JRUNNEVER000000000000000"
	if err := deps.Eventually(ctx, "the watches to record both runs", func(context.Context) (bool, error) {
		_, one := a.pools["a"].placed(w.IDs["one"])
		_, two := a.pools["b"].placed(w.IDs["two"])
		return one && two, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.ranOn("one", "a"); err != nil {
		t.Errorf("a run seen on its pool: %v", err)
	}
	if err := a.ranOn("listed", "a"); err != nil {
		t.Errorf("a run the list found on its pool: %v", err)
	}
	if err := a.ranOn("two", "a"); !errors.Is(err, harness.ErrStep) ||
		!strings.Contains(err.Error(), `the run two ran on the worker 01JWORKERSECOND00000000000 of the pool "b", not of "a"`) {
		t.Errorf("a run seen on another attached pool = %v", err)
	}
	if err := a.ranOn("never", "a"); !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), `no Worker of the pool "a" was seen assigned the run never`) {
		t.Errorf("a run never seen = %v", err)
	}
	if err := a.ranOn("one", "absent"); !errors.Is(err, harness.ErrStep) {
		t.Errorf("an unattached pool = %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(out, PlacementsFile)) //nolint:forbidigo // the test's evidence directory, not a repository file
	if err != nil {
		t.Fatal(err)
	}
	var got []placement
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := []placement{
		{Run: "01JRUNONE00000000000000000", Pool: stable, Worker: "01JWORKERSTABLE00000000000", Cloud: "aws", ClusterID: w.Suite.Deployment.Workers[0].ClusterID},
		{Run: "01JRUNLISTED00000000000000", Pool: stable, Worker: "01JWORKERLISTED00000000000", Cloud: "aws", ClusterID: w.Suite.Deployment.Workers[0].ClusterID},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("%s = %+v; want %+v", PlacementsFile, got, want)
	}
	a.stop()
	if len(a.pools) != 0 {
		t.Errorf("stop left %d watches", len(a.pools))
	}
	none := attachedWorld("")
	if err := (&attachedSteps{w: none}).appendPlacement(placement{}); !errors.Is(err, harness.ErrStep) {
		t.Errorf("no evidence directory = %v", err)
	}
}

// runsAPI answers each run's state from states, advancing a run to its
// next state on every read.
func runsAPI(t *testing.T, states map[string][]string) *sdk.Client {
	t.Helper()
	var mu sync.Mutex
	r := chi.NewRouter()
	r.Get("/api/v1/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		id := chi.URLParam(r, "id")
		s := states[id]
		if len(s) == 0 {
			http.Error(w, `{"status":404}`, http.StatusNotFound)
			return
		}
		if len(s) > 1 {
			states[id] = s[1:]
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"id": id, "state": s[0]})
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	c, err := sdk.New(srv.URL, sdk.WithRetry(sdk.NoRetry))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestUnitFourRunsAreRunningAtOneMomentOnlyWhenOnePollReadsThemAll(t *testing.T) {
	t.Parallel()
	w := attachedWorld(t.TempDir())
	w.IDs = map[string]string{"ra": "A", "rb": "B", "rc": "C", "rd": "D"}
	w.API = runsAPI(t, map[string][]string{
		"A": {"QUEUED", "PREPARING", "PLANNING", "APPLYING"}, "B": {"READY", "INITIALIZING", "PLANNING"},
		"C": {"PLANNING"}, "D": {"QUEUED", "QUEUED", "PREPARING_APPLY"},
	})
	if err := (&attachedSteps{w: w}).allRunning(t.Context(), "ra", "rb", "rc", "rd"); err != nil {
		t.Fatal(err)
	}
	w.API = runsAPI(t, map[string][]string{"A": {"PLANNING"}, "B": {"FINISHED"}, "C": {"PLANNING"}, "D": {"PLANNING"}})
	if err := (&attachedSteps{w: w}).allRunning(t.Context(), "ra", "rb", "rc", "rd"); !errors.Is(err, harness.ErrStep) ||
		!strings.Contains(err.Error(), "the run rb ended FINISHED before the others ran") {
		t.Errorf("a run that ended first = %v", err)
	}
	w.API = runsAPI(t, map[string][]string{"A": {"PLANNING"}})
	if err := (&attachedSteps{w: w}).allRunning(t.Context(), "ra", "rb", "rc", "rd"); !errors.Is(err, harness.ErrStep) {
		t.Errorf("a run the API does not find = %v", err)
	}
	w.API = nil
	if err := (&attachedSteps{w: w}).allRunning(t.Context(), "ra", "rb", "rc", "rd"); !errors.Is(err, harness.ErrStep) {
		t.Errorf("no API client = %v", err)
	}
}
