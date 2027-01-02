package managedcloudplatform_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

const (
	owner = "iw-lab-0123456789abcdef0123456789abcdef"
	// derivedCluster is the worker cluster a create-mode run of owner
	// derives.
	derivedCluster = "iw-workers-4f27ed7b8e"
	revision       = "0123456789abcdef0123456789abcdef01234567"
	serverImage    = "ghcr.io/weaveplatform/infraweave@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	inputsTestdata = "internal/devtools/lab/managedcloudplatform/inputs/testdata"
	labZone        = "zone.example.test"
)

// account is the made-up account of cloud, which review.json never shows.
func account(cloud string) string { return "fake-" + cloud + "-account-7311" }

// runner answers terraform version -json with version and git rev-parse
// with revision.
type runner struct{ version string }

func (r runner) Start(s command.Spec) (command.Process, error) {
	switch {
	case filepath.Base(s.Path) == "terraform" && s.Stdout != nil:
		_, _ = fmt.Fprintf(s.Stdout, `{"terraform_version": %q}`, r.version)
	case slices.Contains(s.Args, "rev-parse") && s.Stdout != nil:
		_, _ = fmt.Fprintln(s.Stdout, revision)
	}
	return exited{}, nil
}

// exited is a process that has exited 0.
type exited struct{}

func (exited) Done() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}
func (exited) Wait() error                                  { return nil }
func (exited) Terminate(time.Duration, time.Duration) error { return nil }

// resolver answers every zone with ns, or fails with err.
type resolver struct {
	ns    []*net.NS
	err   error
	asked []string
}

func (r *resolver) LookupNS(_ context.Context, name string) ([]*net.NS, error) {
	r.asked = append(r.asked, name)
	return r.ns, r.err
}

// store is a run state store that refuses with err.
type store struct {
	err    error
	probed []string
}

func (s *store) Probe(_ context.Context, owner string) error {
	s.probed = append(s.probed, owner)
	return s.err
}

// stub is a prerequisite that fails with err.
type stub struct {
	err    error
	called *int
}

func (s stub) Check(context.Context, func(string) string) error {
	*s.called++
	return s.err
}

// tooled is a fake provider that runs tools.
type tooled struct {
	*fake.Provider
	tools []string
}

func (t tooled) Tools() []string { return t.tools }

// preflightPlatform is a managed cloud platform whose every check passes until a test
// breaks one.
type preflightPlatform struct {
	platform  *managedcloudplatform.Platform
	env       capabilityprofile.Environment
	fakes     map[string]*fake.Provider
	clouds    map[string]*fake.Cloud
	files     map[string][]byte
	resolver  *resolver
	store     *store
	calls     int
	run       testinfrastructure.Run
	progress  *bytes.Buffer
	variables map[string]string
}

func newLab(t *testing.T) *preflightPlatform {
	t.Helper()
	t.Setenv(ciidentity.RequestURLVariable, "")
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	e, err := c.Environment("aws")
	if err != nil {
		t.Fatal(err)
	}
	l := &preflightPlatform{
		env: fake.Environment(e), fakes: map[string]*fake.Provider{}, clouds: map[string]*fake.Cloud{}, files: map[string][]byte{},
		resolver: &resolver{ns: []*net.NS{{Host: "ns1.example.test."}}}, store: &store{}, progress: &bytes.Buffer{},
		variables: map[string]string{
			"LAB_GITHUB_ORGANIZATION": "private-organization", "LAB_GITLAB_GROUP": "private-run-group",
			"LAB_GITHUB_HOOK_PARKED_URL": "https://private-parked.example.test/hook",
		},
	}
	root := t.TempDir()
	for _, r := range l.env.ManagedCloudPlatform.Roots {
		dir := filepath.Join(root, filepath.FromSlash(r.Path))
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"versions.tf", ".terraform.lock.hcl"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("# pinned\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	artifacts, err := repofiles.Read(t, inputsTestdata+"/worker-artifacts.json")
	if err != nil {
		t.Fatal(err)
	}
	artifactsPath := filepath.Join(t.TempDir(), "worker-artifacts.json")
	if err := os.WriteFile(artifactsPath, artifacts, 0o600); err != nil {
		t.Fatal(err)
	}
	registry := &provider.Registry{}
	inputsDir := t.TempDir()
	cloudInputs := make([]string, 0, len(l.env.ManagedCloudPlatform.WorkerPoolClouds))
	for _, cloud := range l.env.ManagedCloudPlatform.WorkerPoolClouds {
		l.clouds[cloud] = &fake.Cloud{Directory: t.TempDir()}
		f := fake.New(cloud, l.clouds[cloud])
		f.SignIn(provider.Identifiers{fake.AccountKey: account(cloud)})
		f.VCPUs(l.env.ManagedCloudPlatform.Bounds.VCPUs, 0)
		l.fakes[cloud] = f
		registry.Register(f)
		path := filepath.Join(inputsDir, cloud+".json")
		l.files[path] = cloudFile(t, cloud, cloud == "aws", identities(cloud))
		cloudInputs = append(cloudInputs, cloud+"="+path)
	}
	l.platform = &managedcloudplatform.Platform{
		Root: root, Terraform: "terraform", Git: "git", Commands: runner{version: deps.Terraform.Version},
		Providers: registry,
		Settings: managedcloudplatform.Settings{
			CloudInputs: cloudInputs, WorkerArtifacts: artifactsPath, ServerImage: serverImage, JobTimeoutMinutes: 300,
		},
		Environment: func(name string) (capabilityprofile.Environment, error) {
			if name != l.env.Name {
				return capabilityprofile.Environment{}, errors.New("no such hosting environment")
			}
			return l.env, nil
		},
		ReadInputs: func(path, cloud string, hosting bool, keys []provider.Key) (inputs.Cloud, error) {
			raw, ok := l.files[path]
			if !ok {
				return inputs.Cloud{}, errors.New("the inputs file is not readable")
			}
			return inputs.Parse(raw, cloud, hosting, keys)
		},
		Resolver: l.resolver,
		Store:    func(context.Context) (managedcloudplatform.StateProbe, error) { return l.store, nil },
		Lookup:   func(name string) (string, error) { return "/usr/bin/" + name, nil },
		Prerequisites: map[string]managedcloudplatform.Prerequisite{
			capabilityprofile.PrerequisiteGitHubApp:             stub{called: &l.calls},
			capabilityprofile.PrerequisiteGitLabToken:           stub{called: new(int)},
			capabilityprofile.PrerequisiteServerCloudTrust:      managedcloudplatform.Registered()[capabilityprofile.PrerequisiteServerCloudTrust],
			capabilityprofile.PrerequisiteLauncherCloudIdentity: managedcloudplatform.Registered()[capabilityprofile.PrerequisiteLauncherCloudIdentity],
		},
		Getenv: func(name string) string { return l.variables[name] },
	}
	l.run = testinfrastructure.Run{
		Suite: capabilityprofile.Definition{HostingEnvironment: "aws"}, Directory: t.TempDir(), Owner: owner,
		Progress: evidence.NewProgress(l.progress, nil),
	}
	l.platform.VersionControlProviders = cloudVersionControlProviders()
	for _, name := range cloudVersionControlProviders().Registry.Names() {
		pv, _ := cloudVersionControlProviders().Registry.Lookup(name)
		if a, ok := pv.(hostedvcsproviders.Attachable); ok {
			pv = a.Attached()
		}
		for _, q := range pv.Spec().Prerequisites {
			l.variables[q.Env] = "set"
		}
	}
	return l
}

// cloudFile is the inputs file of cloud: testdata/hosting.json with the
// fake's identifiers, hosting only on the hosting cloud unless a test
// adds it, changed by
// mutate.
func cloudFile(t *testing.T, cloud string, hosting bool, mutate func(map[string]any)) []byte {
	t.Helper()
	raw, err := repofiles.Read(t, inputsTestdata+"/hosting.json")
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	v["cloud"] = map[string]any{fake.AccountKey: account(cloud), fake.LocationKey: "eu-west-1"}
	v["setup"].(map[string]any)["pool_credentials"].(map[string]any)["public"] = filepath.Join(t.TempDir(), "public.json") //nolint:forcetypeassert // the fixture's shape
	if hosting {
		v["hosting"].(map[string]any)["zone_name"] = labZone //nolint:forcetypeassert // the fixture's shape
	} else {
		delete(v, "hosting")
	}
	if mutate != nil {
		mutate(v)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (l *preflightPlatform) review(t *testing.T) managedcloudplatform.Review {
	t.Helper()
	rv, err := l.platform.Review(t.Context(), l.run)
	if err != nil {
		t.Fatal(err)
	}
	return rv
}

// existing makes cloud's inputs adopt the cluster name.
func (l *preflightPlatform) existing(t *testing.T, cloud, name string) {
	t.Helper()
	for path := range l.files {
		if filepath.Base(path) == cloud+".json" {
			l.files[path] = cloudFile(t, cloud, cloud == "aws", func(v map[string]any) {
				for _, stage := range []string{"cluster", "deployment"} {
					v[stage].(map[string]any)["cluster"] = map[string]any{
						"mode":        "existing",
						"name":        name,
						"existing_id": "cluster-" + name,
					} //nolint:forcetypeassert // the fixture's shape
				}
			})
		}
	}
}

// putCluster records a cluster of name in cloud, ready or creating.
func (l *preflightPlatform) putCluster(t *testing.T, cloud, name string, ready bool) {
	t.Helper()
	state := "creating"
	if ready {
		state = fake.ClusterReadyState
	}
	id := l.fakes[cloud].ClusterID(provider.Identifiers{fake.AccountKey: account(cloud)}, name)
	if err := l.clouds[cloud].Put(fake.Record{Kind: fake.KindCluster, ID: id, Scope: "region", State: state}); err != nil {
		t.Fatal(err)
	}
}

func clouds(rv managedcloudplatform.Review) []string {
	out := make([]string, 0, len(rv.Clouds))
	for c := range rv.Clouds {
		out = append(out, c)
	}
	slices.Sort(out)
	return out
}

func mentions(rv managedcloudplatform.Review, want string) bool {
	return slices.ContainsFunc(rv.Lines(), func(l string) bool { return strings.Contains(l, want) })
}

func TestUnitPreflightPassesWhenEveryCheckPasses(t *testing.T) {
	l := newLab(t)
	got, err := l.platform.Preflight(t.Context(), l.run)
	if err != nil {
		t.Fatalf("Preflight = %v; progress:\n%s", err, l.progress)
	}
	if got.TerraformVersion != deps.Terraform.Version {
		t.Errorf("Preflight found Terraform %q; want %q", got.TerraformVersion, deps.Terraform.Version)
	}
	raw, err := repofiles.Read(t, filepath.Join(l.run.Directory, managedcloudplatform.ReviewFile))
	if err != nil {
		t.Fatal(err)
	}
	var rv managedcloudplatform.Review
	if err := json.Unmarshal(raw, &rv); err != nil {
		t.Fatal(err)
	}
	if !rv.Passed || rv.Schema != 1 || rv.HostingEnvironment != "aws" || rv.DefinitionSHA256 != l.env.Digest ||
		rv.Bounds.VCPUs != l.env.ManagedCloudPlatform.Bounds.VCPUs || rv.Release.ModuleRevision != revision ||
		rv.Release.ArtifactsRevision != revision || rv.Release.ServerImage != serverImage {
		t.Errorf("review.json = %s", raw)
	}
	if want := l.env.ManagedCloudPlatform.WorkerPoolClouds; !slices.Equal(clouds(rv), want) {
		t.Errorf("review.json clouds = %v; want %v", clouds(rv), want)
	}
	for cloud, c := range rv.Clouds {
		for name, v := range map[string]string{"roots": c.Roots, "inputs": c.Inputs, "credentials": c.Credentials, "quota": c.Quota, "cluster": c.Cluster} {
			if v != managedcloudplatform.OK {
				t.Errorf("%s %s = %q", cloud, name, v)
			}
		}
	}
	if rv.RunState != managedcloudplatform.OK || rv.Zone != managedcloudplatform.OK || rv.Prerequisites["github-app"] != managedcloudplatform.OK {
		t.Errorf("run state %q, zone %q, prerequisites %v", rv.RunState, rv.Zone, rv.Prerequisites)
	}
	if !slices.Equal(l.store.probed, []string{owner}) || !slices.Equal(l.resolver.asked, []string{labZone}) {
		t.Errorf("probed %v and resolved %v", l.store.probed, l.resolver.asked)
	}
	if l.progress.Len() != 0 {
		t.Errorf("a passing preflight printed %q", l.progress)
	}
}

// Every worker pool cloud is reported, and each is checked as far as its
// own inputs allow, whatever another cloud found.
func TestUnitPreflightReportsEveryCloudAndNeverSkipsOne(t *testing.T) {
	l := newLab(t)
	l.platform.Settings.CloudInputs = nil
	rv := l.review(t)
	if rv.Passed {
		t.Fatal("a run without inputs passed")
	}
	if want := l.env.ManagedCloudPlatform.WorkerPoolClouds; !slices.Equal(clouds(rv), want) {
		t.Fatalf("clouds = %v; want every worker pool cloud %v", clouds(rv), want)
	}
	for cloud, c := range rv.Clouds {
		if c.Inputs != "no private inputs file was supplied" || c.Credentials != managedcloudplatform.NotChecked {
			t.Errorf("%s = %+v", cloud, c)
		}
	}
	l = newLab(t)
	l.fakes["aws"].Unavailable("Refresh")
	rv = l.review(t)
	if rv.Clouds["aws"].Credentials == managedcloudplatform.OK || rv.Clouds["azure"].Cluster != managedcloudplatform.OK || rv.Clouds["gcp"].Cluster != managedcloudplatform.OK {
		t.Errorf("one cloud's failure skipped another: %+v", rv.Clouds)
	}
}

// The two aws nodes a run starts have 2 vCPUs each, and azure's cluster
// declares all its nodes, so only aws starts below the bound.
func TestUnitPreflightNeedsFourVCPUsOnAWSAndTheBoundOnTheOtherClouds(t *testing.T) {
	const bound = "the vCPU quota headroom is %d, below the %d a run needs"
	for _, tc := range []struct {
		cloud     string
		available int
		want      string
	}{
		{"aws", 8, managedcloudplatform.OK},
		{"aws", 4, managedcloudplatform.OK},
		{"aws", 3, fmt.Sprintf(bound, 3, 4)},
		{"azure", 8, fmt.Sprintf(bound, 8, 16)},
		{"gcp", 8, fmt.Sprintf(bound, 8, 16)},
	} {
		l := newLab(t)
		l.fakes[tc.cloud].VCPUs(tc.available, 0)
		if got := l.review(t).Clouds[tc.cloud].Quota; got != tc.want {
			t.Errorf("%s with %d vCPUs: quota = %q, want %q", tc.cloud, tc.available, got, tc.want)
		}
	}
}

func TestUnitPreflightReportsMissingCredentialsQuotaAndClusters(t *testing.T) {
	l := newLab(t)
	l.fakes["azure"].SignIn(provider.Identifiers{fake.AccountKey: "other-account-0001"})
	l.fakes["gcp"].VCPUs(l.env.ManagedCloudPlatform.Bounds.VCPUs-1, 0)
	l.putCluster(t, "aws", derivedCluster, true)
	rv := l.review(t)
	if c := rv.Clouds["azure"]; !strings.HasPrefix(c.Credentials, "the credentials are missing or resolve to another account") {
		t.Errorf("azure credentials = %q", c.Credentials)
	}
	if c := rv.Clouds["gcp"]; !strings.Contains(c.Quota, "below the 16 a run needs") || c.Cluster != managedcloudplatform.OK {
		t.Errorf("gcp = %+v", c)
	}
	if c := rv.Clouds["aws"]; c.Cluster != "a cluster of the run's derived name already exists" {
		t.Errorf("aws cluster = %q", c.Cluster)
	}
	l = newLab(t)
	l.existing(t, "gcp", "iw-lab-shared")
	l.existing(t, "azure", "iw-lab-creating")
	l.putCluster(t, "azure", "iw-lab-creating", false)
	rv = l.review(t)
	if c := rv.Clouds["gcp"]; c.Cluster != "the existing cluster the inputs name is not accessible and ready" {
		t.Errorf("an absent existing cluster = %q", c.Cluster)
	}
	if c := rv.Clouds["azure"]; c.Cluster != "the existing cluster the inputs name is not accessible and ready" {
		t.Errorf("an existing cluster that is not ready = %q", c.Cluster)
	}
	l.putCluster(t, "gcp", "iw-lab-shared", true)
	if c := l.review(t).Clouds["gcp"]; c.Cluster != managedcloudplatform.OK {
		t.Errorf("a ready existing cluster = %q", c.Cluster)
	}
}

func TestUnitPreflightReportsEveryProblemAtOnce(t *testing.T) {
	l := newLab(t)
	l.platform.Commands = runner{version: "1.0.0"}
	l.platform.Settings.ServerImage = ""
	l.fakes["gcp"].VCPUs(0, 0)
	l.resolver.err = errors.New("no such host")
	l.store.err = errors.New("access denied")
	l.platform.Prerequisites[capabilityprofile.PrerequisiteGitHubApp] = stub{err: errors.New("the App is not installed"), called: &l.calls}
	rv := l.review(t)
	for _, want := range []string{
		"tools: Terraform 1.0.0 is on PATH", "release: ", "--server-image", "gcp: the vCPU quota headroom is 0",
		"zone: the DNS zone " + labZone + " does not resolve", "run state: the run state store refused", "github-app: the App is not installed",
	} {
		if !mentions(rv, want) {
			t.Errorf("the review does not mention %q: %q", want, rv.Lines())
		}
	}
	err := func() error { _, err := l.platform.Preflight(t.Context(), l.run); return err }()
	if !errors.Is(err, managedcloudplatform.ErrPreflight) || !strings.Contains(err.Error(), fmt.Sprintf("%d problems", len(rv.Lines()))) {
		t.Errorf("Preflight = %v; want ErrPreflight stating %d problems", err, len(rv.Lines()))
	}
	for _, line := range rv.Lines() {
		if !strings.Contains(l.progress.String(), line) {
			t.Errorf("Preflight did not print %q", line)
		}
	}

	l = newLab(t)
	l.run.Suite.HostingEnvironment = "local-machine"
	l.env.Name = "local-machine"
	l.env.ManagedCloudPlatform = nil
	if rv := l.review(t); rv.Passed || !mentions(rv, "describes no managed cloud platform") {
		t.Errorf("an environment without a managed cloud platform = %q", rv.Lines())
	}
	l = newLab(t)
	l.platform.Providers = &provider.Registry{}
	rv = l.review(t)
	if !mentions(rv, "no provider is registered for the hosting environment's cloud") || rv.Clouds["azure"].Inputs != "no provider is registered for the cloud" {
		t.Errorf("an empty registry = %q", rv.Lines())
	}
	l = newLab(t)
	l.store.err = nil
	l.platform.Store = func(context.Context) (managedcloudplatform.StateProbe, error) { return nil, errors.New("no bucket") }
	if rv := l.review(t); !strings.HasPrefix(rv.RunState, "the run state store could not be opened") {
		t.Errorf("an unopened store = %q", rv.RunState)
	}
}

func TestUnitPreflightNeverPassesAnUnavailableCloud(t *testing.T) {
	for method, field := range map[string]func(managedcloudplatform.CloudReview) string{
		"Refresh":        func(c managedcloudplatform.CloudReview) string { return c.Credentials },
		"VerifyIdentity": func(c managedcloudplatform.CloudReview) string { return c.Credentials },
		"AvailableVCPUs": func(c managedcloudplatform.CloudReview) string { return c.Quota },
		"Cluster":        func(c managedcloudplatform.CloudReview) string { return c.Cluster },
	} {
		l := newLab(t)
		l.fakes["azure"].Unavailable(method)
		rv := l.review(t)
		if rv.Passed || field(rv.Clouds["azure"]) == managedcloudplatform.OK || len(rv.Clouds["azure"].Problems) == 0 {
			t.Errorf("an unavailable %s passed: %+v", method, rv.Clouds["azure"])
		}
	}
}

func TestUnitPreflightRequiresCommittedLockFiles(t *testing.T) {
	for _, tc := range []struct{ role, cloud, file, reported string }{
		{"worker-cluster", "gcp", ".terraform.lock.hcl", "gcp"},
		{"worker-pool-deployment", "azure", "versions.tf", "azure"},
		{"runner-services", "", "versions.tf", "aws"},
	} {
		l := newLab(t)
		root, ok := l.env.ManagedCloudPlatform.Root(capabilityprofile.RootRole(tc.role), tc.cloud)
		if !ok {
			t.Fatalf("no %s root of %q", tc.role, tc.cloud)
		}
		if err := os.Remove(filepath.Join(l.platform.Root, filepath.FromSlash(root.Path), tc.file)); err != nil {
			t.Fatal(err)
		}
		rv := l.review(t)
		want := "the committed roots lack " + root.Path + "/" + tc.file
		if rv.Passed || rv.Clouds[tc.reported].Roots != want {
			t.Errorf("without %s/%s: %s roots = %q", root.Path, tc.file, tc.reported, rv.Clouds[tc.reported].Roots)
		}
	}
}

func TestUnitPreflightRequiresThePinnedTerraform(t *testing.T) {
	l := newLab(t)
	l.platform.Commands = runner{version: "1.0.0"}
	rv := l.review(t)
	want := "Terraform 1.0.0 is on PATH; test/deps pins " + deps.Terraform.Version
	if rv.Passed || !slices.Equal(rv.Tools, []string{want}) {
		t.Errorf("tools = %q; want %q", rv.Tools, want)
	}
	l.platform.Commands = runner{version: "1.0.0-beta1"}
	if rv := l.review(t); rv.Passed || len(rv.Tools) != 1 || !strings.Contains(rv.Tools[0], "could not be run") {
		t.Errorf("an unstable Terraform: %q", rv.Tools)
	}
}

func TestUnitPreflightRequiresEveryProvidersTools(t *testing.T) {
	l := newLab(t)
	l.platform.Providers.Register(tooled{Provider: l.fakes["azure"], tools: []string{"az", "kubectl"}})
	l.platform.Providers.Register(tooled{Provider: l.fakes["gcp"], tools: []string{"gcloud", "kubectl"}})
	l.platform.Lookup = func(name string) (string, error) {
		if name == "kubectl" {
			return "/usr/bin/kubectl", nil
		}
		return "", errors.New("not found")
	}
	rv := l.review(t)
	want := []string{"az, which the azure provider runs, is not on PATH", "gcloud, which the gcp provider runs, is not on PATH"}
	if rv.Passed || !slices.Equal(rv.Tools, want) {
		t.Errorf("tools = %q; want %q", rv.Tools, want)
	}
}

func TestUnitPreflightRefusesInputsForACloudOutsideTheEnvironment(t *testing.T) {
	l := newLab(t)
	path := filepath.Join(t.TempDir(), "elsewhere.json")
	l.platform.Settings.CloudInputs = append(l.platform.Settings.CloudInputs, "elsewhere="+path, "elsewhere="+path)
	rv := l.review(t)
	if rv.Passed || !slices.Equal(rv.Clouds["elsewhere"].Problems, []string{"inputs name a cloud the hosting environment does not use"}) {
		t.Errorf("inputs outside the environment = %+v", rv.Clouds["elsewhere"])
	}
	l = newLab(t)
	l.platform.Settings.CloudInputs = append(l.platform.Settings.CloudInputs, "azure=relative.json")
	if rv := l.review(t); rv.Passed || !mentions(rv, "aws: ") || rv.Clouds["azure"].Inputs == managedcloudplatform.OK {
		t.Errorf("a cloud named twice = %q", rv.Lines())
	}
	l = newLab(t)
	for path := range l.files {
		if filepath.Base(path) == "gcp.json" {
			l.files[path] = cloudFile(t, "gcp", true, nil)
		}
	}
	if rv := l.review(t); rv.Clouds["gcp"].Inputs != managedcloudplatform.OK {
		t.Errorf("a worker cloud's file carrying a valid hosting section: inputs = %q", rv.Clouds["gcp"].Inputs)
	}
	l = newLab(t)
	for path := range l.files {
		if filepath.Base(path) == "gcp.json" {
			l.files[path] = cloudFile(t, "gcp", true, func(v map[string]any) { delete(v["hosting"].(map[string]any), "zone_name") }) //nolint:forcetypeassert // the fixture's shape
		}
	}
	if rv := l.review(t); rv.Passed || !strings.Contains(rv.Clouds["gcp"].Inputs, "hosting names no DNS zone") {
		t.Errorf("a worker cloud's file carrying an invalid hosting section: inputs = %q", rv.Clouds["gcp"].Inputs)
	}
}

func TestUnitPreflightRequiresTheLabZoneToResolve(t *testing.T) {
	l := newLab(t)
	l.resolver.ns = nil
	if rv := l.review(t); rv.Passed || rv.Zone != "the DNS zone "+labZone+" has no name server" {
		t.Errorf("a zone without name servers = %q", rv.Zone)
	}
	l.resolver.err = errors.New("no such host")
	if rv := l.review(t); rv.Passed || !strings.HasPrefix(rv.Zone, "the DNS zone "+labZone+" does not resolve") {
		t.Errorf("an unresolved zone = %q", rv.Zone)
	}
	l = newLab(t)
	for path := range l.files {
		if filepath.Base(path) == "aws.json" {
			delete(l.files, path)
		}
	}
	if rv := l.review(t); rv.Passed || rv.Zone != "the DNS zone is unknown until the hosting cloud's inputs pass" || len(l.resolver.asked) != 0 {
		t.Errorf("a zone without the hosting cloud's inputs = %q", rv.Zone)
	}
}

func TestUnitPreflightProbesTheRunState(t *testing.T) {
	l := newLab(t)
	l.store.err = errors.New("access denied")
	rv := l.review(t)
	if rv.Passed || !strings.HasPrefix(rv.RunState, "the run state store refused runs/<owner>/preflight") || !slices.Equal(l.store.probed, []string{owner}) {
		t.Errorf("run state = %q after probing %v", rv.RunState, l.store.probed)
	}
	l = newLab(t)
	l.platform.Store = nil
	if rv := l.review(t); rv.RunState != managedcloudplatform.OK {
		t.Errorf("no store configured: run state = %q", rv.RunState)
	}
}

// A review whose every problem quotes an account, an organization, a
// group and a hook URL writes none of them.
func TestUnitReviewCarriesNoIdentifier(t *testing.T) {
	l := newLab(t)
	l.fakes["azure"].SignIn(provider.Identifiers{fake.AccountKey: "other-account-0001"})
	leak := fmt.Sprintf("%s in %s, %s and %s", account("aws"), l.variables["LAB_GITHUB_ORGANIZATION"],
		l.variables["LAB_GITLAB_GROUP"], l.variables["LAB_GITHUB_HOOK_PARKED_URL"])
	l.platform.Prerequisites[capabilityprofile.PrerequisiteGitHubApp] = stub{err: errors.New(leak), called: &l.calls}
	l.store.err = errors.New(account("gcp") + " refused")
	if _, err := l.platform.Preflight(t.Context(), l.run); !errors.Is(err, managedcloudplatform.ErrPreflight) {
		t.Fatalf("Preflight = %v", err)
	}
	raw, err := repofiles.Read(t, filepath.Join(l.run.Directory, managedcloudplatform.ReviewFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{
		account("aws"), account("azure"), account("gcp"), l.variables["LAB_GITHUB_ORGANIZATION"],
		l.variables["LAB_GITLAB_GROUP"], l.variables["LAB_GITHUB_HOOK_PARKED_URL"],
	} {
		if bytes.Contains(raw, []byte(private)) || strings.Contains(l.progress.String(), private) {
			t.Errorf("review.json or the progress carries %q", private)
		}
	}
	if !bytes.Contains(raw, []byte("[account] in [LAB_GITHUB_ORGANIZATION]")) {
		t.Errorf("review.json does not name what it redacted: %s", raw)
	}
}

func TestUnitPreflightChecksEveryRequiredPrerequisite(t *testing.T) {
	l := newLab(t)
	gitlab := 0
	l.platform.Prerequisites[capabilityprofile.PrerequisiteGitLabToken] = stub{err: errors.New("LAB_GITLAB_TOKEN is not set"), called: &gitlab}
	l.platform.Settings.CapabilityProfiles = []string{"vcs-provider-integration"}
	rv := l.review(t)
	if l.calls != 1 || gitlab != 1 || rv.Passed || rv.Prerequisites["github-app"] != managedcloudplatform.OK ||
		rv.Prerequisites["gitlab-token"] != "LAB_GITLAB_TOKEN is not set" {
		t.Errorf("prerequisites = %v after %d and %d checks", rv.Prerequisites, l.calls, gitlab)
	}
}

func TestUnitPreflightSkipsAPrerequisiteOfAnUnselectedCapabilityProfile(t *testing.T) {
	l := newLab(t)
	gitlab := 0
	l.platform.Prerequisites[capabilityprofile.PrerequisiteGitLabToken] = stub{err: errors.New("refused"), called: &gitlab}
	l.platform.Settings.CapabilityProfiles = []string{"cross-cloud-workers"}
	rv := l.review(t)
	if _, checked := rv.Prerequisites["gitlab-token"]; checked || gitlab != 0 || !rv.Passed {
		t.Errorf("an unselected profile's prerequisite was checked: %v", rv.Prerequisites)
	}
	l.platform.Settings.CapabilityProfiles = nil
	if rv := l.review(t); gitlab != 1 || rv.Passed {
		t.Errorf("a run of every profile skipped a prerequisite: %v", rv.Prerequisites)
	}
}

func TestUnitPreflightFailsOnAnUnregisteredPrerequisite(t *testing.T) {
	l := newLab(t)
	l.platform.Prerequisites = map[string]managedcloudplatform.Prerequisite{}
	if rv := l.review(t); rv.Passed || rv.Prerequisites["github-app"] != "no check is registered for it" {
		t.Errorf("an unregistered prerequisite = %v", rv.Prerequisites)
	}
	l.platform.Prerequisites = nil
	if rv := l.review(t); rv.Prerequisites["github-app"] == managedcloudplatform.OK || rv.Prerequisites["github-app"] == "no check is registered for it" {
		t.Errorf("the registered github-app without its variables = %q", rv.Prerequisites["github-app"])
	}
}

// setInputs replaces cloud's inputs file with one mutate changed.
func (l *preflightPlatform) setInputs(t *testing.T, cloud string, mutate func(map[string]any)) {
	t.Helper()
	for path := range l.files {
		if filepath.Base(path) == cloud+".json" {
			l.files[path] = cloudFile(t, cloud, cloud == "aws", mutate)
		}
	}
}

func TestUnitPreflightReportsEveryBoundProblemBesideTheOthers(t *testing.T) {
	l := newLab(t)
	b := l.env.ManagedCloudPlatform.Bounds
	l.setInputs(t, "azure", func(v map[string]any) {
		pools := v["deployment"].(map[string]any)["pools"].([]any) //nolint:forcetypeassert // the fixture's shape
		pools[0].(map[string]any)["capacity"] = b.PoolCapacity     //nolint:forcetypeassert // the fixture's shape
		v["cluster"].(map[string]any)["vcpus"] = b.VCPUs + 8       //nolint:forcetypeassert // the fixture's shape
	})
	l.setInputs(t, "gcp", func(v map[string]any) {
		v["cluster"].(map[string]any)["vcpus"] = b.VCPUs //nolint:forcetypeassert // the fixture's shape
	})
	l.platform.Settings.JobTimeoutMinutes = b.TTLMinutes - 30
	l.resolver.err = errors.New("no such host")
	rv := l.review(t)
	for _, want := range []string{
		"bounds: poolCapacity: azure's pools request a capacity of 6; the bound allows at most 4",
		"bounds: vcpus: azure's cluster declares 24 vCPUs; the bound allows at most 16",
		"bounds: ttlMinutes: the job's timeout is 270 minutes",
		"zone: the DNS zone " + labZone + " does not resolve",
	} {
		if !mentions(rv, want) {
			t.Errorf("the review does not mention %q: %q", want, rv.Lines())
		}
	}
	if mentions(rv, "gcp's cluster declares") || len(rv.Bounds.Problems) != 3 || rv.Passed {
		t.Errorf("bounds problems = %q", rv.Bounds.Problems)
	}
	req := rv.Bounds.Request
	if !maps.Equal(req.PoolCapacity, map[string]int{"aws": 3, "azure": 6, "gcp": 3}) ||
		!maps.Equal(req.DeclaredVCPUs, map[string]int{"azure": 24, "gcp": 16}) || req.JobTimeoutMinutes != 270 || req.InWorkflow ||
		!slices.Equal(req.WorkerPoolClouds, l.env.ManagedCloudPlatform.WorkerPoolClouds) || rv.Bounds.VCPUs != b.VCPUs {
		t.Errorf("bounds = %+v", rv.Bounds)
	}

	l = newLab(t)
	l.platform.Settings.JobTimeoutMinutes = 0
	l.variables[managedcloudplatform.EnvGitHubActions] = "true"
	l.fakes["gcp"].Unavailable("DeclaredVCPUs")
	rv = l.review(t)
	if !mentions(rv, "bounds: "+managedcloudplatform.ProblemJobTimeoutRequired) || !mentions(rv, "bounds: vcpus: gcp's declared vCPUs could not be read") ||
		rv.Passed || !rv.Bounds.Request.InWorkflow {
		t.Errorf("a workflow job without a timeout and an unreadable declaration = %q", rv.Lines())
	}
}

func TestUnitReviewStatesTheConcurrentTotal(t *testing.T) {
	l := newLab(t)
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	l.platform.Environment = func(name string) (capabilityprofile.Environment, error) {
		if name == l.env.Name {
			return l.env, nil
		}
		return c.Environment(name) //nolint:wrapcheck // the catalogue names the environment
	}
	if _, err := l.platform.Preflight(t.Context(), l.run); err != nil {
		t.Fatalf("Preflight = %v; the concurrent total is never a problem; progress:\n%s", err, l.progress)
	}
	raw, err := repofiles.Read(t, filepath.Join(l.run.Directory, managedcloudplatform.ReviewFile))
	if err != nil {
		t.Fatal(err)
	}
	var rv managedcloudplatform.Review
	if err := json.Unmarshal(raw, &rv); err != nil {
		t.Fatal(err)
	}
	if !sameTotal(rv.ConcurrentTotal, wantCommittedTotal()) || !rv.Passed {
		t.Errorf("review.json concurrentTotal = %+v; want %+v", rv.ConcurrentTotal, wantCommittedTotal())
	}
	for _, key := range []string{`"concurrentTotal"`, `"perCloud"`, `"workerClusters"`, `"request"`} {
		if !bytes.Contains(raw, []byte(key)) {
			t.Errorf("review.json lacks %s: %s", key, raw)
		}
	}
}

// fakeProjectNumber is the gcp federation project number the fake gcp
// cloud's identifiers carry, which the audience its relying parties
// expect of another cloud's launchers names.
const fakeProjectNumber = "000000000000"

// identities gives cloud's inputs file the server and launcher keys a
// run of every capability profile needs, and gcp's the federation
// project number.
func identities(cloud string) func(map[string]any) {
	return func(v map[string]any) {
		maps.Copy(v, serverInputs()[cloud])
		maps.Copy(v, launcherInputs()[cloud])
		if cloud == "gcp" {
			v["cloud"].(map[string]any)[provider.GCPFederationProjectNumberKey] = fakeProjectNumber //nolint:forcetypeassert // the fixture's shape
		}
	}
}

// withoutIdentities gives each cloud's inputs file none of the server and
// launcher keys identities adds.
func (l *preflightPlatform) withoutIdentities(t *testing.T) {
	t.Helper()
	for path := range l.files {
		c := strings.TrimSuffix(filepath.Base(path), ".json")
		l.files[path] = cloudFile(t, c, c == "aws", nil)
	}
}

// familyQuota is a fake provider whose virtual machine families' quotas
// answer err.
type familyQuota struct {
	*fake.Provider
	err error
}

func (f familyQuota) FamilyQuota(context.Context, provider.Identifiers, map[string]json.RawMessage) error {
	return f.err
}

// A provider that checks the quota of its node sizes' families fails the
// cloud's quota with what it finds short, though the region's total
// headroom meets the bound, and passes it once nothing is short.
func TestUnitPreflightFailsAQuotaItsNodeSizesFamilyLacks(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{
			errors.New("the standardDDSv5Family vCPU quota headroom is 0, below the 16 vCPUs the node pools declare in it"),
			"the standardDDSv5Family vCPU quota headroom is 0, below the 16 vCPUs the node pools declare in it",
		},
		{nil, managedcloudplatform.OK},
	} {
		l := newLab(t)
		registry := &provider.Registry{}
		for _, cloud := range l.env.ManagedCloudPlatform.WorkerPoolClouds {
			if cloud == "azure" {
				registry.Register(familyQuota{Provider: l.fakes[cloud], err: tc.err})
				continue
			}
			registry.Register(l.fakes[cloud])
		}
		l.platform.Providers = registry
		rv := l.review(t)
		if got := rv.Clouds["azure"].Quota; got != tc.want {
			t.Errorf("azure's quota = %q, want %q", got, tc.want)
		}
		if got := rv.Clouds["aws"].Quota; got != managedcloudplatform.OK {
			t.Errorf("aws's quota = %q", got)
		}
	}
}
