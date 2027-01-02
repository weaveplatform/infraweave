package managedcloudplatform

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// withCoverage makes the harness's run a coverage run on the controls'
// published -cover images.
func (h *wholeRunHarness) withCoverage() {
	h.inv.platform.Settings.Coverage = true
	h.inv.platform.Settings.CoverImages = h.env.coverImages
}

// stageVariables are the variables the run's stage of role on cloud was
// applied with, decoded into v, which names only the variables the test
// reads.
func (h *wholeRunHarness) stageVariables(t *testing.T, cloud string, role capabilityprofile.RootRole, v any) {
	t.Helper()
	file := filepath.Join(h.inv.run.Directory, filepath.FromSlash(runstate.StagePath(cloud, string(role))), terraform.VariablesFile)
	raw, err := repofiles.Read(t, file)
	if err == nil {
		err = json.Unmarshal(raw, v)
	}
	if err != nil {
		t.Error(err)
	}
}

// deployed is what the run applied: the hosting deployment's image and
// whether each stage was given the coverage variable, and each worker
// pool cloud's controller image.
type deployed struct {
	serverImage      string
	hostingCoverage  *bool
	controllerImages map[string]string
	poolCoverage     map[string]*bool
}

func (h *wholeRunHarness) deployed(t *testing.T) deployed {
	t.Helper()
	var hosting struct {
		Image    string `json:"image"`
		Coverage *bool  `json:"coverage"`
	}
	h.stageVariables(t, "", capabilityprofile.RootHostingDeployment, &hosting)
	d := deployed{serverImage: hosting.Image, hostingCoverage: hosting.Coverage, controllerImages: map[string]string{}, poolCoverage: map[string]*bool{}}
	for _, cloud := range h.env.env.ManagedCloudPlatform.WorkerPoolClouds {
		var pool struct {
			Coverage  *bool `json:"coverage"`
			Artifacts struct {
				ControllerImage string `json:"controller_image"` //nolint:tagliatelle // the root's variable
			} `json:"artifacts"`
		}
		h.stageVariables(t, cloud, capabilityprofile.RootWorkerPoolDeployment, &pool)
		d.controllerImages[cloud], d.poolCoverage[cloud] = pool.Artifacts.ControllerImage, pool.Coverage
	}
	return d
}

// coverageFiles are the coverage files at and below dir, relative and
// slash-separated.
func coverageFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && (strings.HasPrefix(d.Name(), "covmeta.") || strings.HasPrefix(d.Name(), "covcounters.")) {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

func TestUnitCoverageIsFlushedAndFetchedAfterEachCapabilityProfile(t *testing.T) {
	h := newWholeRun(t, map[string]string{"second": fail})
	h.withCoverage()
	var mu sync.Mutex
	seen := map[string][]string{}
	var during deployed
	h.profiles.started = func(name string) {
		mu.Lock()
		defer mu.Unlock()
		if name == first {
			during = h.deployed(t)
		}
		for _, other := range standInProfiles {
			if len(coverageFiles(t, filepath.Join(h.inv.run.Directory, CoverArtifactPrefix+"aws-"+other))) > 0 {
				seen[name] = append(seen[name], other)
			}
		}
	}
	r, err := h.run(t)
	if !errors.Is(err, acceptancerun.ErrFailed) || r.Passed {
		t.Fatalf("run = %v", err)
	}
	if got := phases(r); !slices.Equal(got, []string{first + " passed", "second failed", "third passed"}) {
		t.Errorf("phases %v", got)
	}
	if want := map[string][]string{"second": {first}, "third": {first, "second"}}; len(seen[first]) != 0 ||
		!slices.Equal(seen["second"], want["second"]) || !slices.Equal(seen["third"], want["third"]) {
		t.Errorf("coverage merged before each capability profile started: %v", seen)
	}
	if during.serverImage != controlsServerCoverImage || during.hostingCoverage == nil || !*during.hostingCoverage {
		t.Errorf("the hosting deployment ran %s, coverage %v", during.serverImage, during.hostingCoverage)
	}
	for cloud, image := range during.controllerImages {
		if image != controlsWorkerCoverImage || during.poolCoverage[cloud] == nil || !*during.poolCoverage[cloud] {
			t.Errorf("%s's pools ran %s, coverage %v", cloud, image, during.poolCoverage[cloud])
		}
	}
	fixture := fake.CoverageFixture()
	for _, name := range standInProfiles {
		cover := filepath.Join(h.inv.run.Directory, ProfilesDirectory, name, acceptancerun.CoverProvisioned)
		want := make([]string, 0, len(fixture)*(len(h.env.env.ManagedCloudPlatform.WorkerPoolClouds)+1))
		for _, cloud := range h.env.env.ManagedCloudPlatform.WorkerPoolClouds {
			for file := range fixture {
				want = append(want, WorkerCoveragePrefix+cloud+"/"+standInControllerPod+"/"+file)
			}
		}
		for file := range fixture {
			want = append(want, ServerCoverage+"/"+fake.CoverageHost+"/"+file)
		}
		slices.Sort(want)
		if got := coverageFiles(t, cover); !slices.Equal(got, want) {
			t.Errorf("%s's coverage is %v, want %v", name, got, want)
		}
		merged := coverageFiles(t, filepath.Join(h.inv.run.Directory, CoverArtifactPrefix+"aws-"+name))
		if len(merged) != 2 || !strings.HasPrefix(merged[0], "covcounters.") || !strings.HasPrefix(merged[1], "covmeta.") {
			t.Errorf("%s merged into %v, want one meta and one counters file", name, merged)
		}
	}
	if keys, err := h.env.fakes.Clouds["aws"].Objects(h.inv.run.Owner, provider.CoveragePrefix); err != nil || len(keys) != 0 {
		t.Errorf("the deployment's bucket still holds %v, %v", keys, err)
	}
	h.absent(t)
}

// unwired is a fake provider whose server runtime collects no coverage.
type unwired struct{ *fake.Provider }

func (unwired) FlushCoverage(context.Context, provider.Deployment) error {
	return provider.ErrCoverageNotWired
}

func TestUnitACoverageRunFailsInPreflightOnAnUnwiredAdapter(t *testing.T) {
	h := newWholeRun(t, nil)
	h.withCoverage()
	registry := &provider.Registry{}
	for _, cloud := range h.env.env.ManagedCloudPlatform.WorkerPoolClouds {
		var pr provider.Provider = h.env.fakes.Providers[cloud]
		if cloud == "aws" {
			pr = unwired{h.env.fakes.Providers[cloud]}
		}
		registry.Register(pr)
	}
	h.inv.platform.Providers = registry
	r, err := h.run(t)
	if !errors.Is(err, ErrPreflight) || r.Passed {
		t.Fatalf("run = %v", err)
	}
	var rv Review
	if err := journal.ReadJSON(filepath.Join(h.inv.run.Directory, ReviewFile), &rv); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(rv.Problems, func(p string) bool {
		return strings.Contains(p, "aws provider cannot collect it") && strings.Contains(p, provider.ErrCoverageNotWired.Error())
	}) {
		t.Errorf("review problems %v name no unwired provider", rv.Problems)
	}
	if _, err := os.Stat(filepath.Join(h.inv.run.Directory, journal.File)); !errors.Is(err, os.ErrNotExist) || h.count("hosting apply") != 0 {
		t.Errorf("a refused coverage run provisioned: %v", err)
	}
	h.inv.platform.Settings.Coverage = false
	h.inv.platform.Settings.CoverImages = nil
	if rv, _ := h.inv.platform.review(t.Context(), h.inv.run); slices.ContainsFunc(rv.Problems, func(p string) bool { return strings.Contains(p, "coverage") }) {
		t.Errorf("a run without coverage is refused on the unwired provider: %v", rv.Problems)
	}
}

func TestUnitACoverageRunFailsInPreflightWithoutThePublishedCoverImages(t *testing.T) {
	serverOnly := filepath.Join(t.TempDir(), "images.json")
	if err := (image.Images{Schema: image.ImagesSchema, Images: map[string]string{
		image.TargetServer: controlsServerImage, image.TargetServerCover: controlsServerCoverImage,
	}}).Write(serverOnly); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		files   []string
		missing []string
	}{
		"no --cover-images":             {nil, []string{image.TargetServerCover, image.TargetWorkerCover}},
		"the server's images.json only": {[]string{serverOnly}, []string{image.TargetWorkerCover}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newWholeRun(t, nil)
			h.withCoverage()
			h.inv.platform.Settings.CoverImages = tt.files
			r, err := h.run(t)
			if !errors.Is(err, ErrPreflight) || r.Passed {
				t.Fatalf("run = %v", err)
			}
			var rv Review
			if err := journal.ReadJSON(filepath.Join(h.inv.run.Directory, ReviewFile), &rv); err != nil {
				t.Fatal(err)
			}
			problems := strings.Join(rv.Release.Problems, "\n")
			for _, target := range tt.missing {
				if !strings.Contains(problems, "images.json holds no "+target) {
					t.Errorf("release problems %q do not name %s", problems, target)
				}
			}
			if !strings.Contains(problems, "dispatch server-image.yml and worker-artifacts.yml on main for this commit") {
				t.Errorf("release problems %q say nothing of the publications", problems)
			}
			if _, err := os.Stat(filepath.Join(h.inv.run.Directory, journal.File)); !errors.Is(err, os.ErrNotExist) || h.count("hosting apply") != 0 {
				t.Errorf("a coverage run without its images provisioned: %v", err)
			}
		})
	}
}

func TestUnitARunWithoutCoverageUsesTheReleasedDigests(t *testing.T) {
	h := newWholeRun(t, nil)
	h.inv.platform.Settings.CoverImages = h.env.coverImages
	var during deployed
	h.profiles.started = func(name string) {
		if name == first {
			during = h.deployed(t)
		}
	}
	if r, err := h.run(t); err != nil || !r.Passed {
		t.Fatalf("run = %+v, %v", r, err)
	}
	var released map[string]json.RawMessage
	if err := journal.ReadJSON(h.env.artifacts, &released); err != nil {
		t.Fatal(err)
	}
	var controller string
	_ = json.Unmarshal(released["controller_image"], &controller)
	if during.serverImage != controlsServerImage || during.hostingCoverage != nil {
		t.Errorf("the hosting deployment ran %s, coverage %v", during.serverImage, during.hostingCoverage)
	}
	for cloud, image := range during.controllerImages {
		if image != controller || during.poolCoverage[cloud] != nil {
			t.Errorf("%s's pools ran %s, coverage %v", cloud, image, during.poolCoverage[cloud])
		}
	}
	entries, err := os.ReadDir(h.inv.run.Directory)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), CoverArtifactPrefix) {
			t.Errorf("a run without coverage merged %s", e.Name())
		}
	}
	for _, name := range standInProfiles {
		if files := coverageFiles(t, filepath.Join(h.inv.run.Directory, ProfilesDirectory, name)); len(files) != 0 {
			t.Errorf("%s collected %v without coverage", name, files)
		}
	}
}

func TestUnitAFailedCoverageCollectionFailsTheCapabilityProfile(t *testing.T) {
	h := newWholeRun(t, nil)
	h.withCoverage()
	h.profiles.started = func(name string) {
		if name == "second" {
			h.env.fakes.Providers["aws"].Unavailable("FetchCoverage")
		}
	}
	r, err := h.run(t)
	if !errors.Is(err, acceptancerun.ErrFailed) || r.Passed {
		t.Fatalf("run = %v", err)
	}
	if got := phases(r); !slices.Equal(got, []string{first + " passed", "second failed", "third passed"}) {
		t.Errorf("phases %v", got)
	}
	if !strings.Contains(r.Phases[1].Error, "fetch the server's") {
		t.Errorf("second's error %q names no fetch", r.Phases[1].Error)
	}
	h.absent(t)
}

// controllerCluster stands in for kubectl against a cluster whose worker
// controller Deployment runs pods: get pods lists them, get pod of a
// restart count answers the controller's restarts, exec of archive
// answers archive and, when restart is set, restarts the controller, and
// wait answers waitCode. err fails every start, and the code of a verb
// makes it exit so. It records every call's arguments after the
// kubeconfig.
type controllerCluster struct {
	err                                     error
	pods, archive                           string
	listCode, countCode, execCode, waitCode int
	restart                                 bool
	count                                   string

	mu       sync.Mutex
	calls    [][]string
	restarts map[string]int
}

func (k *controllerCluster) Start(s command.Spec) (command.Process, error) {
	if k.err != nil {
		return nil, k.err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	args := s.Args[2:]
	k.calls = append(k.calls, args)
	var out string
	var code int
	switch {
	case slices.Contains(args, "pods"):
		out, code = k.pods, k.listCode
	case slices.Contains(args, "pod"):
		out, code = strconv.Itoa(k.restarts[args[4]]), k.countCode
		if k.count != "" {
			out = k.count
		}
	case slices.Contains(args, "exec"):
		out, code = k.archive, k.execCode
		if k.restart {
			if k.restarts == nil {
				k.restarts = map[string]int{}
			}
			k.restarts[args[3]]++
		}
	case slices.Contains(args, "wait"):
		code = k.waitCode
	}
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

// fixtureArchive is a tar of the fake cloud's coverage fixture, as archive
// writes it.
func fixtureArchive(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	tw := tar.NewWriter(&b)
	for name, raw := range fake.CoverageFixture() {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(raw)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// coverageWorkers is a gcp workers entry of a manifest, and a Platform
// that reaches it through kube.
func coverageWorkers(t *testing.T, kube command.Runner) (*Platform, deployment.WorkerHosting) {
	t.Helper()
	registry := &provider.Registry{}
	registry.Register(fake.New("gcp", &fake.Cloud{Directory: t.TempDir()}))
	p := &Platform{Providers: registry, Kube: kube, Environ: func() []string { return nil }}
	return p, deployment.WorkerHosting{Provider: "gcp", Namespace: "iw-workers", Kubeconfig: filepath.Join(t.TempDir(), "kubeconfig")}
}

// Each controller Pod is archived in turn through kubectl exec in its
// coverage sidecar, its coverage unpacked into a directory of its own,
// and the next Pod is archived only after the controller restarted and
// the Deployment is Available again.
func TestUnitWorkerCoverageIsArchivedFromEveryControllerPod(t *testing.T) {
	k := &controllerCluster{pods: "controller-a controller-b", archive: fixtureArchive(t), restart: true}
	p, workers := coverageWorkers(t, k)
	dir := t.TempDir()
	if err := p.workerCoverage(t.Context(), workers, dir); err != nil {
		t.Fatal(err)
	}
	for _, pod := range []string{"controller-a", "controller-b"} {
		if got := coverageFiles(t, filepath.Join(dir, pod)); len(got) != len(fake.CoverageFixture()) {
			t.Errorf("%s unpacked %v", pod, got)
		}
	}
	steps := make([]string, 0, len(k.calls))
	for _, c := range k.calls {
		switch {
		case slices.Contains(c, "pods"):
			steps = append(steps, "list")
		case slices.Contains(c, "exec"):
			if !slices.Equal(c, []string{
				"-n", "iw-workers", "exec", c[3], "-c", "coverage", "--",
				"/usr/local/bin/infraweave-coverflush", "archive", "--dir", "/coverage", "--process", "infraweave",
			}) {
				t.Errorf("exec %v", c)
			}
			steps = append(steps, "archive "+c[3])
		case slices.Contains(c, "pod"):
			steps = append(steps, "restarts "+c[4])
		case slices.Contains(c, "wait"):
			if !slices.Contains(c, "--for=condition=Available") || !slices.Contains(c, "app.kubernetes.io/component=worker-controller") {
				t.Errorf("wait %v", c)
			}
			steps = append(steps, "available")
		}
	}
	want := []string{
		"list",
		"restarts controller-a", "archive controller-a", "restarts controller-a", "available",
		"restarts controller-b", "archive controller-b", "restarts controller-b", "available",
	}
	if !slices.Equal(steps, want) {
		t.Errorf("kubectl ran %v; want %v", steps, want)
	}
}

// A worker controller Pod whose coverage cannot be listed, archived or
// unpacked, or whose controller does not come back, fails the
// collection, naming the worker pool cloud.
func TestUnitWorkerCoverageNamesWhatFailed(t *testing.T) {
	archive := fixtureArchive(t)
	for name, tc := range map[string]struct {
		kube *controllerCluster
		want string
	}{
		"kubectl does not start": {&controllerCluster{err: errors.New("no kubectl")}, "list the controller Pods"},
		"get pods fails":         {&controllerCluster{listCode: 1}, "kubectl get pods exited 1"},
		"no controller runs":     {&controllerCluster{}, "no controller Pod runs in iw-workers"},
		"no restart count":       {&controllerCluster{pods: "c-0", count: "unknown"}, `c-0's restart count reads "unknown"`},
		"archive fails":          {&controllerCluster{pods: "c-0", execCode: 1}, "archive c-0 exited 1"},
		"archive is no tar":      {&controllerCluster{pods: "c-0", archive: "not a tar"}, "gcp: c-0"},
		"no restart":             {&controllerCluster{pods: "c-0", archive: archive}, "c-0's controller did not restart"},
		"never Available":        {&controllerCluster{pods: "c-0", archive: archive, restart: true, waitCode: 1}, "is not Available"},
	} {
		t.Run(name, func(t *testing.T) {
			p, workers := coverageWorkers(t, tc.kube)
			start := time.Now()
			calls := 0
			p.Now = func() time.Time { calls++; return start.Add(time.Duration(calls) * restartBound) }
			err := p.workerCoverage(t.Context(), workers, t.TempDir())
			if !errors.Is(err, ErrCoverage) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "gcp") {
				t.Errorf("workerCoverage = %v; want %q", err, tc.want)
			}
		})
	}
	p, workers := coverageWorkers(t, &controllerCluster{})
	workers.Provider = "unknown"
	if err := p.workerCoverage(t.Context(), workers, t.TempDir()); !errors.Is(err, ErrCoverage) {
		t.Errorf("workerCoverage of an unregistered cloud = %v", err)
	}
}

// A capability profile whose coverage directory holds no meta file, or
// whose merge fails, fails its collection.
func TestUnitMergingNoCoverageFails(t *testing.T) {
	w := &wholeRun{p: &Platform{}, l: acceptancerun.Lab{Go: "go", Commands: command.Exec{}}, o: acceptancerun.Options{Directory: t.TempDir()}}
	empty := t.TempDir()
	if err := w.mergeCoverage(t.Context(), empty, filepath.Join(t.TempDir(), "out")); !errors.Is(err, ErrCoverage) || !strings.Contains(err.Error(), "holds no coverage") {
		t.Errorf("merge of an empty directory = %v", err)
	}
	if err := w.mergeCoverage(t.Context(), filepath.Join(empty, "missing"), filepath.Join(t.TempDir(), "out")); !errors.Is(err, ErrCoverage) {
		t.Errorf("merge of a missing directory = %v", err)
	}
	corrupt := t.TempDir()
	if err := os.WriteFile(filepath.Join(corrupt, "covmeta.0123"), []byte("not coverage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.mergeCoverage(t.Context(), corrupt, filepath.Join(t.TempDir(), "out")); !errors.Is(err, ErrCoverage) || !strings.Contains(err.Error(), "merge") {
		t.Errorf("merge of a corrupt meta file = %v", err)
	}
}
