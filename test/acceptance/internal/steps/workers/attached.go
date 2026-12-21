package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/weaveplatform/infraweave/internal/agent/controller"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// PlacementsFile is the file in the harness's evidence directory that
// lists each run a gherkin feature scenario read the placement of.
const PlacementsFile = "placements.json"

// attachedSteps address the worker pools a cloud run attached, as the
// deployment manifest's workers section names them. A name keeps a pool's
// ID, which {name} expands to, read from its WorkerPool resource's status
// in the cluster, and its workers entry's kubeconfig, namespace, provider
// and cluster ID, which {name.kubeconfig}, {name.namespace},
// {name.provider} and {name.clusterId} expand to. They read the manifest
// on either target and fail, never skip, when it attached no such pool.
//
// A pool's placement is what its Workers were assigned. A Worker holds its
// assignment only while the run is active, and the run's Pod is deleted
// once it ends, so each attached pool's Workers are watched from
// attachment until the gherkin feature scenario ends; neither the Run API
// nor Spacelift's names the worker or pool a run ran on.
type attachedSteps struct {
	w *harness.World
	// kube is the dynamic client of the cluster a kubeconfig reaches.
	kube func(kubeconfig string) (dynamic.Interface, error)
	mu   sync.Mutex
	// pools are the attached pools by the name the scenario keeps them as.
	pools map[string]*attachedPool
	// stopped are the controllers the scenario stopped and has not
	// started again, by worker pool cloud.
	stopped map[string]*stoppedController
}

// attachedPool is one attached pool, its workers entry and the runs its
// Workers were seen assigned.
type attachedPool struct {
	id      string
	hosting deployment.WorkerHosting
	cancel  context.CancelFunc
	done    chan struct{}
	mu      sync.Mutex
	// current is the watch in flight, which stop ends.
	current watch.Interface
	// seen are the workers' IDs by the run ID, upper case, they were
	// assigned.
	seen map[string]string
	// err is the last error re-establishing the watch.
	err error
}

func (a *attachedSteps) register(sc *godog.ScenarioContext) {
	if a.kube == nil {
		a.kube = kubeconfigClient
	}
	a.pools = map[string]*attachedPool{}
	sc.Step(`^the worker pool "(\w+)" is attached pool (\d+) on the worker pool cloud "(aws|azure|gcp)"$`, a.attached)
	sc.Step(`^token "(\w+)" eventually reads (\d+) connected workers? of the pool "(\w+)" through ([AB])$`, a.connected)
	sc.Step(`^the run "(\w+)" ran on a worker of the pool "(\w+)"$`, a.ranOn)
	sc.Step(`^the runs "(\w+)", "(\w+)", "(\w+)" and "(\w+)" were all running at one moment$`, a.allRunning)
	sc.Step(`^the worker controller of the worker pool cloud "(aws|azure|gcp)" is stopped$`, a.stopController)
	sc.Step(`^the worker controller of the worker pool cloud "(aws|azure|gcp)" is started again$`, a.startController)
	sc.Step(`^the run "(\w+)" stays unclaimed with no worker for (\d+) seconds$`, a.unclaimed)
	sc.After(func(ctx context.Context, _ *godog.Scenario, err error) (context.Context, error) {
		restored := a.restoreAll(ctx)
		a.stop()
		return ctx, errors.Join(err, restored)
	})
}

// kubeconfigClient is the dynamic client of the cluster kubeconfig
// reaches; a cloud cluster's authenticates through its cloud's exec
// plugin with the runner's own cloud credentials.
func kubeconfigClient(kubeconfig string) (dynamic.Interface, error) {
	config, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("kubeconfig %s: %w", kubeconfig, err)
	}
	c, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("kubernetes client of %s: %w", kubeconfig, err)
	}
	return c, nil
}

// attached keeps under name the n-th pool of the workers entry of cloud,
// counting from 1: the pool ID its WorkerPool resource's status records,
// once it does, and the entry's kubeconfig, namespace, provider and
// cluster ID. It then watches the Workers of that pool for the rest of
// the scenario.
func (a *attachedSteps) attached(ctx context.Context, name string, n int, cloud string) error {
	hosting, err := a.w.Suite.Deployment.WorkerHosting()
	if err != nil {
		return fmt.Errorf("%w: attached pool %d on %s: %w", harness.ErrStep, n, cloud, err)
	}
	i := slices.IndexFunc(hosting, func(h deployment.WorkerHosting) bool { return h.Provider == cloud })
	if i < 0 {
		return fmt.Errorf("%w: the run attached no pool on the worker pool cloud %s, so no pool %d", harness.ErrStep, cloud, n)
	}
	h := hosting[i]
	if n < 1 || n > len(h.Pools) {
		return fmt.Errorf("%w: the worker pool cloud %s attached %d pools, so no pool %d", harness.ErrStep, cloud, len(h.Pools), n)
	}
	if h.Kubeconfig == "" {
		return fmt.Errorf("%w: the workers entry of the worker pool cloud %s names no kubeconfig", harness.ErrStep, cloud)
	}
	client, err := a.kube(h.Kubeconfig)
	if err != nil {
		return fmt.Errorf("%w: the cluster of the worker pool cloud %s: %w", harness.ErrStep, cloud, err)
	}
	resource := h.Pools[n-1]
	var id string
	if err := deps.Eventually(ctx, "the WorkerPool "+resource+" on "+cloud+" to record its pool ID", func(ctx context.Context) (bool, error) {
		pool, err := client.Resource(controller.PoolResource).Namespace(h.Namespace).Get(ctx, resource, metav1.GetOptions{})
		if err != nil {
			return false, err //nolint:wrapcheck // Eventually names what it waited for
		}
		id, _, _ = unstructured.NestedString(pool.Object, "status", "poolID")
		return id != "", nil
	}); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	p := &attachedPool{id: id, hosting: h, done: make(chan struct{}), seen: map[string]string{}}
	workers := client.Resource(controller.WorkerResource).Namespace(h.Namespace)
	watchCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	first, err := p.open(watchCtx, workers)
	if err != nil {
		cancel()
		return fmt.Errorf("%w: the Workers of the WorkerPool %s on %s: %w", harness.ErrStep, resource, cloud, err)
	}
	p.cancel = cancel
	a.mu.Lock()
	if old := a.pools[name]; old != nil {
		defer old.stop()
	}
	a.pools[name] = p
	a.mu.Unlock()
	go p.follow(watchCtx, workers, first)
	if a.w.IDs == nil {
		a.w.IDs = map[string]string{}
	}
	a.w.IDs[name], a.w.IDs[name+".kubeconfig"], a.w.IDs[name+".namespace"] = id, h.Kubeconfig, h.Namespace
	a.w.IDs[name+".provider"], a.w.IDs[name+".clusterId"] = h.Provider, h.ClusterID
	return nil
}

// open records the Workers workers lists and watches them from the list's
// version on.
func (p *attachedPool) open(ctx context.Context, workers dynamic.ResourceInterface) (watch.Interface, error) {
	list, err := workers.List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller names the pool
	}
	for i := range list.Items {
		p.record(&list.Items[i])
	}
	w, err := workers.Watch(ctx, metav1.ListOptions{ResourceVersion: list.GetResourceVersion()})
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller names the pool
	}
	p.mu.Lock()
	p.current = w
	p.mu.Unlock()
	return w, nil
}

// follow records each Worker the watch w sends, and lists and watches
// again whenever a watch ends, until ctx ends.
func (p *attachedPool) follow(ctx context.Context, workers dynamic.ResourceInterface, w watch.Interface) {
	defer close(p.done)
	for {
		for ev := range w.ResultChan() {
			if u, ok := ev.Object.(*unstructured.Unstructured); ok && (ev.Type == watch.Added || ev.Type == watch.Modified) {
				p.record(u)
			}
		}
		w.Stop()
		for {
			if ctx.Err() != nil {
				return
			}
			var err error
			if w, err = p.open(ctx, workers); err == nil {
				break
			}
			p.mu.Lock()
			p.err = err
			p.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
}

// record keeps the run a Worker of p is assigned, with the Worker's ID.
func (p *attachedPool) record(u *unstructured.Unstructured) {
	pool, _, _ := unstructured.NestedString(u.Object, "spec", "poolID")
	run, _, _ := unstructured.NestedString(u.Object, "status", "assignment", "runID")
	if run == "" || !strings.EqualFold(pool, p.id) {
		return
	}
	worker, _, _ := unstructured.NestedString(u.Object, "status", "workerID")
	p.mu.Lock()
	p.seen[strings.ToUpper(run)] = worker
	p.mu.Unlock()
}

// placed is the ID of the Worker of p seen assigned run, and whether one
// was.
func (p *attachedPool) placed(run string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	worker, ok := p.seen[strings.ToUpper(run)]
	return worker, ok
}

// stop ends p's watch and waits for it to return.
func (p *attachedPool) stop() {
	p.cancel()
	p.mu.Lock()
	if p.current != nil {
		p.current.Stop()
	}
	p.mu.Unlock()
	<-p.done
}

// stop ends every attached pool's watch.
func (a *attachedSteps) stop() {
	a.mu.Lock()
	pools := a.pools
	a.pools = map[string]*attachedPool{}
	a.mu.Unlock()
	for _, p := range pools {
		p.stop()
	}
}

// placement is one entry of PlacementsFile: the run, the pool and Worker
// that ran it, and that pool's worker pool cloud and cluster.
type placement struct {
	Run       string `json:"run"`
	Pool      string `json:"pool"`
	Worker    string `json:"worker"`
	Cloud     string `json:"cloud"`
	ClusterID string `json:"clusterId"`
}

// placementsMu serialises the scenarios' appends to PlacementsFile.
var placementsMu sync.Mutex

// ranOn checks that a Worker of the attached pool kept as pool was
// assigned the run kept as run and that no Worker of another attached
// pool was, and appends the placement to PlacementsFile.
func (a *attachedSteps) ranOn(run, pool string) error {
	id := a.w.IDs[run]
	a.mu.Lock()
	p := a.pools[pool]
	others := make(map[string]*attachedPool, len(a.pools))
	for name, o := range a.pools {
		if o != p && (p == nil || o.id != p.id) {
			others[name] = o
		}
	}
	a.mu.Unlock()
	if id == "" || p == nil {
		return fmt.Errorf("%w: no run %q or attached pool %q is kept", harness.ErrStep, run, pool)
	}
	for _, name := range slices.Sorted(maps.Keys(others)) {
		if worker, ok := others[name].placed(id); ok {
			return fmt.Errorf("%w: the run %s ran on the worker %s of the pool %q, not of %q", harness.ErrStep, run, worker, name, pool)
		}
	}
	worker, ok := p.placed(id)
	if !ok {
		p.mu.Lock()
		err := p.err
		p.mu.Unlock()
		return fmt.Errorf("%w: no Worker of the pool %q was seen assigned the run %s (%s); the watch's last error: %w",
			harness.ErrStep, pool, run, id, err)
	}
	return a.appendPlacement(placement{Run: id, Pool: p.id, Worker: worker, Cloud: p.hosting.Provider, ClusterID: p.hosting.ClusterID})
}

// appendPlacement appends entry to PlacementsFile in the suite's evidence
// directory.
func (a *attachedSteps) appendPlacement(entry placement) error {
	if a.w.Suite == nil || a.w.Suite.Out == "" {
		return fmt.Errorf("%w: the suite has no evidence directory for %s", harness.ErrStep, PlacementsFile)
	}
	placementsMu.Lock()
	defer placementsMu.Unlock()
	file := filepath.Join(a.w.Suite.Out, PlacementsFile)
	var all []placement
	raw, err := os.ReadFile(file) //nolint:gosec,forbidigo // the suite's evidence directory, not a repository file
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return fmt.Errorf("read %s: %w", file, err)
	case json.Unmarshal(raw, &all) != nil:
		return fmt.Errorf("%w: %s holds no placements", harness.ErrStep, file)
	}
	out, err := json.MarshalIndent(append(all, entry), "", "  ")
	if err != nil {
		return fmt.Errorf("placements: %w", err)
	}
	if err := os.MkdirAll(a.w.Suite.Out, 0o750); err != nil {
		return fmt.Errorf("evidence directory: %w", err)
	}
	if err := os.WriteFile(file, append(out, '\n'), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", file, err)
	}
	return nil
}

// running are the states of a run a worker executes, from its claim's
// preparation to its apply.
var running = []kernel.RunState{
	kernel.RunStatePreparing, kernel.RunStateInitializing, kernel.RunStatePlanning, kernel.RunStateConfirmed,
	kernel.RunStatePreparingApply, kernel.RunStateApplying,
}

// allRunning waits until one poll reads every run kept as runs in a
// running state, through the home key's client; a run that has ended
// fails it at once.
func (a *attachedSteps) allRunning(ctx context.Context, r1, r2, r3, r4 string) error {
	runs := []string{r1, r2, r3, r4}
	if a.w.API == nil {
		return fmt.Errorf("%w: the scenario holds no API client", harness.ErrStep)
	}
	return deps.Eventually(ctx, "the runs "+strings.Join(runs, ", ")+" to run at one moment", func(ctx context.Context) (bool, error) {
		all := true
		for _, run := range runs {
			resp, err := a.w.API.Do(ctx, http.MethodGet, "/api/v1/runs/"+a.w.IDs[run], nil)
			if resp == nil {
				return false, err //nolint:wrapcheck // Eventually names what it waited for
			}
			var read struct {
				State kernel.RunState `json:"state"`
			}
			if resp.Status == http.StatusNotFound {
				return false, fmt.Errorf("%w: %w: no run %s is found", deps.ErrPermanent, harness.ErrStep, run)
			}
			if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &read) != nil {
				return false, fmt.Errorf("%w: the run %s answered %d %s", harness.ErrStep, run, resp.Status, resp.Body)
			}
			if read.State.Terminal() {
				return false, fmt.Errorf("%w: %w: the run %s ended %s before the others ran", deps.ErrPermanent, harness.ErrStep, run, read.State)
			}
			all = all && slices.Contains(running, read.State)
		}
		return all, nil
	})
}

// connected waits until the pool name keeps reads want workers through
// replica with token.
func (a *attachedSteps) connected(ctx context.Context, token string, want int, name, replica string) error {
	pool, ok := a.w.IDs[name]
	if !ok {
		return fmt.Errorf("%w: no pool %q is kept", harness.ErrStep, name)
	}
	path := "/api/v1/worker-pools/" + pool
	return deps.Eventually(ctx, "the pool "+name+" to read "+strconv.Itoa(want)+" connected workers",
		func(ctx context.Context) (bool, error) {
			r, err := a.w.Do(ctx, replica, token, http.MethodGet, path, nil)
			if err != nil {
				return false, err //nolint:wrapcheck // the harness names the request
			}
			var read struct {
				WorkersCount *int `json:"workersCount"`
			}
			if r.Status != http.StatusOK || json.Unmarshal(r.Body, &read) != nil || read.WorkersCount == nil {
				return false, nil
			}
			return *read.WorkersCount == want, nil
		})
}

// controllerSelector is the label the chart gives its controller Pods.
const controllerSelector = "app.kubernetes.io/component=worker-controller"

// controllerBound bounds one wait on a cluster's controller: its Pods
// gone after a scale to zero, or its Deployments Available again, which
// takes an image pull and the controller's registration.
const controllerBound = 5 * time.Minute

// stoppedController is a worker pool cloud's controller the scenario
// scaled to zero: its workers entry and each Deployment's replica count
// before the stop.
type stoppedController struct {
	hosting  deployment.WorkerHosting
	replicas map[string]int
}

// hostingOf is the workers entry of cloud, which must name a kubeconfig.
func (a *attachedSteps) hostingOf(cloud string) (deployment.WorkerHosting, error) {
	hosting, err := a.w.Suite.Deployment.WorkerHosting()
	if err != nil {
		return deployment.WorkerHosting{}, fmt.Errorf("%w: the worker controller on %s: %w", harness.ErrStep, cloud, err)
	}
	i := slices.IndexFunc(hosting, func(h deployment.WorkerHosting) bool { return h.Provider == cloud })
	switch {
	case i < 0:
		return deployment.WorkerHosting{}, fmt.Errorf("%w: the run attached no pool on the worker pool cloud %s", harness.ErrStep, cloud)
	case hosting[i].Kubeconfig == "":
		return deployment.WorkerHosting{}, fmt.Errorf("%w: the workers entry of the worker pool cloud %s names no kubeconfig", harness.ErrStep, cloud)
	}
	return hosting[i], nil
}

// kubectlRun runs kubectl, as PATH finds it, against h's cluster and namespace with args. It
// passes the kubeconfig by its path; neither the command nor its error
// carries the kubeconfig's content.
func (a *attachedSteps) kubectlRun(ctx context.Context, h deployment.WorkerHosting, args ...string) (string, error) {
	all := append([]string{"--kubeconfig", h.Kubeconfig, "-n", h.Namespace}, args...)
	cmd := exec.CommandContext(ctx, "kubectl", all...)
	cmd.Env = kubectlEnviron(os.Environ())
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("kubectl %s on %s: %w: %s", strings.Join(args, " "), h.Provider, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// kubectlEnviron is environ without GOFIPS140 and without GODEBUG's
// fips140 setting, its other settings kept. The test binary runs with
// fips140=only, and kubectl is no binary a FIPS run proves: a kubectl
// whose toolchain hands FIPS mode to OpenSSL panics at start under it
// when the runner's OpenSSL has no FIPS provider.
func kubectlEnviron(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		key, value, _ := strings.Cut(kv, "=")
		switch key {
		case "GOFIPS140":
			continue
		case "GODEBUG":
			kept := slices.DeleteFunc(strings.Split(value, ","), func(s string) bool {
				name, _, _ := strings.Cut(s, "=")
				return s == "" || strings.TrimSpace(name) == "fips140"
			})
			if len(kept) == 0 {
				continue
			}
			kv = key + "=" + strings.Join(kept, ",")
		}
		out = append(out, kv)
	}
	return out
}

// stopController scales every Deployment of cloud's workers namespace,
// which holds only the run's controller, to zero and waits until no
// controller Pod remains. It records each Deployment's replica count
// first, once a scenario, which startController and the After hook
// restore.
func (a *attachedSteps) stopController(ctx context.Context, cloud string) error {
	h, err := a.hostingOf(cloud)
	if err != nil {
		return err
	}
	out, err := a.kubectlRun(ctx, h, "get", "deployments", "-o", `jsonpath={range .items[*]}{.metadata.name}={.spec.replicas}{"\n"}{end}`)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	replicas := map[string]int{}
	for line := range strings.Lines(out) {
		name, count, ok := strings.Cut(strings.TrimSpace(line), "=")
		if n, err := strconv.Atoi(count); ok && err == nil && name != "" {
			replicas[name] = n
		}
	}
	if len(replicas) == 0 {
		return fmt.Errorf("%w: the workers namespace %s on %s holds no controller Deployment", harness.ErrStep, h.Namespace, cloud)
	}
	a.mu.Lock()
	if a.stopped == nil {
		a.stopped = map[string]*stoppedController{}
	}
	if a.stopped[cloud] == nil {
		a.stopped[cloud] = &stoppedController{hosting: h, replicas: replicas}
	}
	a.mu.Unlock()
	if _, err := a.kubectlRun(ctx, h, "scale", "deployment", "--all", "--replicas=0"); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	wctx, cancel := context.WithTimeout(ctx, controllerBound)
	defer cancel()
	if err := deps.Eventually(wctx, "the worker controller on "+cloud+" to stop", func(ctx context.Context) (bool, error) {
		pods, err := a.kubectlRun(ctx, h, "get", "pods", "-l", controllerSelector, "-o", "name")
		return strings.TrimSpace(pods) == "", err
	}); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	return nil
}

// startController scales cloud's stopped controller back to the replica
// counts its stop recorded and waits for each Deployment to be
// Available.
func (a *attachedSteps) startController(ctx context.Context, cloud string) error {
	a.mu.Lock()
	s := a.stopped[cloud]
	a.mu.Unlock()
	if s == nil {
		return fmt.Errorf("%w: the worker controller on %s was not stopped", harness.ErrStep, cloud)
	}
	if err := a.restore(ctx, s); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	a.mu.Lock()
	delete(a.stopped, cloud)
	a.mu.Unlock()
	return nil
}

// restore scales each Deployment s recorded to its replica count and
// waits until it is Available.
func (a *attachedSteps) restore(ctx context.Context, s *stoppedController) error {
	for _, name := range slices.Sorted(maps.Keys(s.replicas)) {
		if _, err := a.kubectlRun(ctx, s.hosting, "scale", "deployment", name, "--replicas="+strconv.Itoa(s.replicas[name])); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.replicas)) {
		if _, err := a.kubectlRun(ctx, s.hosting, "wait", "--for=condition=Available", "deployment/"+name,
			"--timeout="+controllerBound.String()); err != nil {
			return err
		}
	}
	return nil
}

// restoreAll starts every controller the scenario left stopped, whatever
// its outcome, on a context the scenario's end does not cancel.
func (a *attachedSteps) restoreAll(ctx context.Context) error {
	a.mu.Lock()
	stopped := a.stopped
	a.stopped = nil
	a.mu.Unlock()
	var errs []error
	for _, cloud := range slices.Sorted(maps.Keys(stopped)) {
		if err := a.restore(context.WithoutCancel(ctx), stopped[cloud]); err != nil {
			errs = append(errs, fmt.Errorf("start the worker controller on %s again: %w", cloud, err))
		}
	}
	return errors.Join(errs...)
}

// waiting are the states of a run no worker has claimed: queued behind
// its stack's other runs, or ready for its pool's next idle worker.
var waiting = []kernel.RunState{kernel.RunStateQueued, kernel.RunStateReady}

// unclaimed reads the run kept as run through the home key's client every
// second for seconds and fails at the first read in a state a worker
// holds or ends it in, or at the first moment an attached pool's Worker
// is seen assigned it. The watches of the attached pools read each
// cluster's API server, so they keep reading while a controller is
// scaled to zero.
func (a *attachedSteps) unclaimed(ctx context.Context, run string, seconds int) error {
	id := a.w.IDs[run]
	if id == "" || a.w.API == nil {
		return fmt.Errorf("%w: no run %q or API client is kept", harness.ErrStep, run)
	}
	end := time.Now().Add(time.Duration(seconds) * time.Second)
	for {
		resp, err := a.w.API.Do(ctx, http.MethodGet, "/api/v1/runs/"+id, nil)
		if resp == nil {
			return fmt.Errorf("%w: read the run %s: %w", harness.ErrStep, run, err)
		}
		var read struct {
			State kernel.RunState `json:"state"`
		}
		if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &read) != nil {
			return fmt.Errorf("%w: the run %s answered %d %s", harness.ErrStep, run, resp.Status, resp.Body)
		}
		if !slices.Contains(waiting, read.State) {
			return fmt.Errorf("%w: the run %s is %s, not waiting for a worker", harness.ErrStep, run, read.State)
		}
		a.mu.Lock()
		pools := maps.Clone(a.pools)
		a.mu.Unlock()
		for _, name := range slices.Sorted(maps.Keys(pools)) {
			if worker, ok := pools[name].placed(id); ok {
				return fmt.Errorf("%w: the run %s was assigned the worker %s of the pool %q", harness.ErrStep, run, worker, name)
			}
		}
		if !time.Now().Before(end) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("read the run %s: %w", run, ctx.Err())
		case <-time.After(time.Second):
		}
	}
}
