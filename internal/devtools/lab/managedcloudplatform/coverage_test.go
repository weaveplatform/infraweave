package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/repofiles"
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

// kubeAnswers answers kubectl get pods with pods and kubectl exec with
// archive, exiting with the codes given, or fails to start with err.
type kubeAnswers struct {
	err               error
	pods, archive     string
	getCode, execCode int
}

func (k kubeAnswers) Start(s command.Spec) (command.Process, error) {
	if k.err != nil {
		return nil, k.err
	}
	out, code := k.pods, k.getCode
	if slices.Contains(s.Args, "exec") {
		out, code = k.archive, k.execCode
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

// A worker controller Pod whose coverage cannot be listed, archived or
// unpacked fails the collection, naming the worker pool cloud.
func TestUnitWorkerCoverageNamesWhatFailed(t *testing.T) {
	registry := &provider.Registry{}
	registry.Register(fake.New("gcp", &fake.Cloud{Directory: t.TempDir()}))
	workers := deployment.WorkerHosting{Provider: "gcp", Namespace: "iw-workers", Kubeconfig: filepath.Join(t.TempDir(), "kubeconfig")}
	for name, tc := range map[string]struct {
		kube kubeAnswers
		want string
	}{
		"kubectl does not start": {kubeAnswers{err: errors.New("no kubectl")}, "list the controller Pods"},
		"get pods fails":         {kubeAnswers{getCode: 1}, "kubectl get pods exited 1"},
		"no controller runs":     {kubeAnswers{}, "no controller Pod runs in iw-workers"},
		"archive fails":          {kubeAnswers{pods: "c-0", execCode: 1}, "archive c-0 exited 1"},
		"archive is no tar":      {kubeAnswers{pods: "c-0", archive: "not a tar"}, "gcp: c-0"},
	} {
		t.Run(name, func(t *testing.T) {
			p := &Platform{Providers: registry, Kube: tc.kube, Environ: func() []string { return nil }}
			err := p.workerCoverage(t.Context(), workers, t.TempDir())
			if !errors.Is(err, ErrCoverage) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "gcp") {
				t.Errorf("workerCoverage = %v; want %q", err, tc.want)
			}
		})
	}
	unknown := workers
	unknown.Provider = "unknown"
	if err := (&Platform{Providers: registry}).workerCoverage(t.Context(), unknown, t.TempDir()); !errors.Is(err, ErrCoverage) {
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
