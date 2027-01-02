package lab

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localtestcontainers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// services is a local-docker-services infrastructure that writes a journal, hands over
// a services manifest and cleans up, failing the step fail names.
type services struct {
	fail  string
	steps []string
	// settings are the settings the registry was built with.
	settings *Config
	run      testinfrastructure.Run
}

var errStep = errors.New("the platform step failed")

func (s *services) step(name string) error {
	s.steps = append(s.steps, name)
	if s.fail == name {
		return errStep
	}
	return nil
}

func (s *services) Preflight(context.Context, testinfrastructure.Run) (testinfrastructure.Prerequisites, error) {
	return testinfrastructure.Prerequisites{TerraformVersion: deps.Terraform.Version}, s.step("preflight")
}

func (s *services) Up(_ context.Context, r testinfrastructure.Run) (journal.Deployment, error) {
	s.run = r
	j := journal.Deployment{
		Schema: journal.Schema, Owner: r.Owner, HostingEnvironment: r.Suite.HostingEnvironment, CapabilityProfile: r.Suite.ID(), Terraform: "terraform",
	}
	if err := journal.Write(r.Directory, &j); err != nil {
		return journal.Deployment{}, err
	}
	return j, s.step("up")
}

func (s *services) Attach(_ context.Context, _ testinfrastructure.Run, j journal.Deployment) (deployment.Manifest, error) {
	return localdockerservices.Manifest(localdockerservices.Services{
		Owner: j.Owner, CapabilityProfile: j.CapabilityProfile,
		Postgres:    deployment.Postgres{Container: strings.Repeat("a", 64), DSN: "postgres://infraweave@127.0.0.1:5432/infraweave"},
		ObjectStore: deployment.ObjectStore{Container: strings.Repeat("b", 64), Endpoint: "http://127.0.0.1:9000"},
		Gitea:       deployment.Gitea{Container: strings.Repeat("c", 64), URL: "https://127.0.0.1:3000", CAFile: "/run/pki/gitea-ca.pem"},
	}, capabilityprofile.InfrastructureLocalDockerServices), s.step("attach")
}

func (s *services) Diagnostics(context.Context, testinfrastructure.Run) error {
	return s.step("diagnostics")
}

func (s *services) Down(_ context.Context, r testinfrastructure.Run) (journal.Cleanup, error) {
	j, err := journal.Read(r.Directory)
	if err != nil {
		return journal.Cleanup{}, err
	}
	return journal.Cleanup{Owner: j.Owner, Passed: s.fail != "down"}, s.step("down")
}

func deploymentTools(t *testing.T, p *services) tools {
	t.Helper()
	tl, _ := labTools(t, repository(t))
	tl.platforms = func(c *Config, _ string) *testinfrastructure.Registry {
		p.settings = c
		var r testinfrastructure.Registry
		r.Register(capabilityprofile.InfrastructureLocalTestcontainers, localtestcontainers.Provisioner{})
		r.Register(capabilityprofile.InfrastructureLocalDockerServices, p)
		return &r
	}
	return tl
}

func TestUnitUpWritesTheManifestAndDownRemovesIt(t *testing.T) {
	p := &services{}
	tl := deploymentTools(t, p)
	dir := filepath.Join(t.TempDir(), "policies")
	out, errOut, code := runWith(
		t,
		tl,
		"up",
		"--hosting-environment",
		"local-machine",
		"--capability-profile",
		"policy-workflows",
		"--directory",
		dir,
		"--root",
		"roots/services",
		"--terraform",
		"/bin/terraform",
	)
	if code != 0 || !strings.Contains(out, `"capabilityProfile":"local-machine/policy-workflows"`) {
		t.Fatalf("up: %d\n%s\n%s", code, out, errOut)
	}
	if p.settings.Run.Root != "roots/services" || p.settings.Run.Terraform != "/bin/terraform" {
		t.Errorf("settings %+v", p.settings.Run)
	}
	if _, err := deployment.Read(filepath.Join(dir, acceptancerun.ManifestFile)); err != nil && !errors.Is(err, deployment.ErrManifest) {
		t.Errorf("acceptance.json: %v", err)
	}
	if p.run.Platform != capabilityprofile.InfrastructureLocalDockerServices || p.run.Directory != dir {
		t.Errorf("up ran %+v", p.run)
	}
	out, errOut, code = runWith(t, tl, "down", "--directory", dir)
	if code != 0 || !strings.Contains(out, `"passed":true`) || !strings.Contains(out, p.run.Owner) {
		t.Fatalf("down: %d\n%s\n%s", code, out, errOut)
	}
	if !slices.Equal(p.steps, []string{"preflight", "up", "attach", "down"}) {
		t.Errorf("steps %v", p.steps)
	}
}

func TestUnitAFailedUpRetainsDiagnosticsAndRemovesWhatItApplied(t *testing.T) {
	for _, tc := range []struct {
		fail  string
		steps []string
	}{
		{"preflight", []string{"preflight"}},
		{"up", []string{"preflight", "up", "diagnostics", "down"}},
		{"attach", []string{"preflight", "up", "attach", "diagnostics", "down"}},
	} {
		p := &services{fail: tc.fail}
		_, errOut, code := runWith(
			t,
			deploymentTools(t, p),
			"up",
			"--hosting-environment",
			"local-machine",
			"--capability-profile",
			"policy-workflows",
			"--directory",
			filepath.Join(t.TempDir(), "new"),
		)
		if code != 1 || !strings.Contains(errOut, errStep.Error()) || !slices.Equal(p.steps, tc.steps) {
			t.Errorf("%s failing: %d %s; steps %v, want %v", tc.fail, code, errOut, p.steps, tc.steps)
		}
	}
}

func TestUnitUpRefusesWhatItCannotProvision(t *testing.T) {
	used := filepath.Join(t.TempDir(), "used")
	if err := os.MkdirAll(filepath.Join(used, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"up", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows"}, "--directory is required"},
		{[]string{"up", "--hosting-environment", "local-machine", "--capability-profile", "missing", "--directory", t.TempDir()}, "missing"},
		{[]string{"up", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows", "--provisioned-test-infrastructure", "moon", "--directory", t.TempDir()}, `provisioned test infrastructure "moon" is not one of`},
		{[]string{"up", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows", "--provisioned-test-infrastructure", "managed-cloud-platform", "--cloud-inputs", "aws=aws.json", "--worker-artifacts", "worker-artifacts.json", "--server-image", "x@sha256:" + strings.Repeat("a", 64), "--directory", t.TempDir()}, "--run-state is required for managed-cloud-platform"},
		{[]string{"up", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows", "--provisioned-test-infrastructure", "managed-cloud-platform", "--cloud-inputs", "aws=aws.json", "--worker-artifacts", "worker-artifacts.json", "--server-image", "x@sha256:" + strings.Repeat("a", 64), "--directory", t.TempDir(), "--run-state", "s3://iw-lab-state-fixture"}, "not available to infraweave-lab"},
		{[]string{"up", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows", "--provisioned-test-infrastructure", "managed-cloud-platform", "--cloud-inputs", "aws=aws.json", "--worker-artifacts", "worker-artifacts.json", "--server-image", "x@sha256:" + strings.Repeat("a", 64), "--directory", t.TempDir(), "--run-state", "s3://iw-lab-state-fixture", "--run-state-region", "Europe"}, "invalid run-state URI"},
		{[]string{"down", "--directory", t.TempDir(), "--run-state", "gs://iw-lab-state-fixture"}, "invalid run-state URI"},
		{[]string{"up", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance", "--directory", t.TempDir()}, "infrastructure local-testcontainers provisions nothing"},
		{[]string{"up", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows", "--directory", used}, "is not empty"},
		{[]string{"up", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows", "--worker-artifacts", "worker-artifacts.json", "--directory", t.TempDir()}, "--worker-artifacts is for a run on managed-cloud-platform; local-docker-services reads none of it"},
		{[]string{"up", "--hosting-environment", "local-machine", "--capability-profile", "deployed-server-journeys", "--directory", t.TempDir()}, "runs a deployed server, whose front lives only as long as the run; use infraweave-lab run"},
	} {
		p := &services{}
		if _, errOut, code := runWith(t, deploymentTools(t, p), tc.args...); code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.args, code, errOut, tc.want)
		}
	}
}

// A cloud hosting environment's run needs every input a managed cloud
// platform reads, and up names each one missing before it touches
// anything.
func TestUnitUpRequiresTheCloudFlagsForACloudHostingEnvironment(t *testing.T) {
	image := "x@sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		flags []string
		want  string
	}{
		{nil, "--cloud-inputs, --worker-artifacts, --server-image, --run-state are required for managed-cloud-platform"},
		{[]string{"--cloud-inputs", "aws=aws.json", "--server-image", image}, "--worker-artifacts, --run-state are required for managed-cloud-platform"},
		{
			[]string{"--cloud-inputs", "aws=aws.json", "--worker-artifacts", "worker-artifacts.json", "--server-image", image},
			"--run-state is required for managed-cloud-platform",
		},
		{
			[]string{"--worker-artifacts", "worker-artifacts.json", "--server-image", image, "--run-state", "s3://iw-lab-state-fixture"},
			"--cloud-inputs is required for managed-cloud-platform",
		},
	} {
		p := &services{}
		dir := t.TempDir()
		args := append([]string{"up", "--hosting-environment", "aws", "--capability-profile", "cross-cloud-workers", "--directory", dir}, tc.flags...)
		if _, errOut, code := runWith(t, deploymentTools(t, p), args...); code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.flags, code, errOut, tc.want)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("%v: up wrote %v before refusing", tc.flags, entries)
		}
	}
}

func TestUnitUpOutsideTheRepositoryFails(t *testing.T) {
	tl := deploymentTools(t, &services{})
	tl.dir = t.TempDir()
	if _, errOut, code := runWith(
		t,
		tl,
		"up",
		"--hosting-environment",
		"local-machine",
		"--capability-profile",
		"policy-workflows",
		"--directory",
		t.TempDir(),
	); code != 1 ||
		!strings.Contains(errOut, "go.mod") {
		t.Errorf("up: %d %s", code, errOut)
	}
}

func TestUnitDownRefusesWhatItDoesNotRemove(t *testing.T) {
	managed := t.TempDir()
	if err := journal.Write(
		managed,
		&journal.Deployment{Schema: journal.Schema, Kind: journal.KindManagedCloudPlatform, Owner: journal.NewOwner(), HostingEnvironment: "aws"},
	); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"down"}, "--directory is required"},
		{[]string{"down", "--directory", t.TempDir()}, "deployment.json"},
		{[]string{"down", "--directory", managed}, "--run-state is required for managed-cloud-platform"},
	} {
		if _, errOut, code := runWith(t, deploymentTools(t, &services{}), tc.args...); code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.args, code, errOut, tc.want)
		}
	}
}

// A run on a hosted service that stopped before its manifest existed still
// owns more than Docker services, so its journal alone names what removes it.
func TestUnitDownActsThroughTheHostedServiceOfTheJournal(t *testing.T) {
	for _, on := range []capabilityprofile.Infrastructure{capabilityprofile.InfrastructureHostedVCSProviders, capabilityprofile.InfrastructureHostedChatServices} {
		dir := t.TempDir()
		if err := journal.Write(dir, &journal.Deployment{
			Schema: journal.Schema, Owner: journal.NewOwner(), HostingEnvironment: "local-machine",
			CapabilityProfile: "local-machine/hosted", ProvisionedTestInfrastructure: string(on),
		}); err != nil {
			t.Fatal(err)
		}
		p := &services{}
		tl := deploymentTools(t, &services{fail: "down"})
		tl.platforms = func(*Config, string) *testinfrastructure.Registry {
			var r testinfrastructure.Registry
			r.Register(on, p)
			return &r
		}
		if _, errOut, code := runWith(t, tl, "down", "--directory", dir); code != 0 || !slices.Equal(p.steps, []string{"down"}) {
			t.Errorf("down of a run on %s: %d %s after %v", on, code, errOut, p.steps)
		}
	}
}

// The managed cloud platform's flags mean nothing to a local
// infrastructure, so up, down and verify refuse them there rather than
// ignore them.
func TestUnitCloudFlagsAreRefusedOnLocalInfrastructure(t *testing.T) {
	local := t.TempDir()
	if err := journal.Write(
		local,
		&journal.Deployment{Schema: journal.Schema, Owner: journal.NewOwner(), HostingEnvironment: "local-machine", CapabilityProfile: "local-machine/policy-workflows"},
	); err != nil {
		t.Fatal(err)
	}
	image := "x@sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{
			[]string{"up", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows", "--directory", t.TempDir(), "--cloud-inputs", "aws=aws.json"},
			"--cloud-inputs is for a run on managed-cloud-platform; local-docker-services reads none of it",
		},
		{[]string{"down", "--directory", local, "--server-image", image}, "--server-image is for a run on managed-cloud-platform; local-docker-services reads none of it"},
		{[]string{"down", "--directory", local, "--worker-artifacts", "worker-artifacts.json"}, "--worker-artifacts is for a run on managed-cloud-platform"},
		{[]string{"verify", "--directory", local, "--cloud-inputs", "aws=aws.json"}, "--cloud-inputs is for a run on managed-cloud-platform; local-docker-services reads none of it"},
		{[]string{"verify", "--directory", local, "--job-timeout-minutes", "30"}, "--job-timeout-minutes is for a run on managed-cloud-platform"},
		{[]string{"verify", "--directory", local, "--coverage"}, "--coverage is for a run on managed-cloud-platform"},
		{[]string{"down", "--directory", local, "--cover-images", "images.json"}, "--cover-images is for a run on managed-cloud-platform"},
	} {
		p := &services{}
		if _, errOut, code := runWith(t, deploymentTools(t, p), tc.args...); code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.args, code, errOut, tc.want)
		}
		if len(p.steps) != 0 {
			t.Errorf("%v: the platform ran %v", tc.args, p.steps)
		}
	}
	if _, err := journal.Read(local); err != nil {
		t.Errorf("a refused down removed the journal: %v", err)
	}
}

func TestUnitAFailedDownPrintsItsCleanupAndFails(t *testing.T) {
	dir := t.TempDir()
	owner := journal.NewOwner()
	if err := journal.Write(
		dir,
		&journal.Deployment{Schema: journal.Schema, Owner: owner, HostingEnvironment: "local-machine", CapabilityProfile: "local-machine/policy-workflows"},
	); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runWith(t, deploymentTools(t, &services{fail: "down"}), "down", "--directory", dir)
	if code != 1 || !strings.Contains(out, owner) || !strings.Contains(out, `"passed":false`) || !strings.Contains(errOut, errStep.Error()) {
		t.Errorf("down: %d\n%s\n%s", code, out, errOut)
	}
	tl := deploymentTools(t, &services{})
	tl.dir = t.TempDir()
	if _, errOut, code := runWith(t, tl, "down", "--directory", dir); code != 1 || !strings.Contains(errOut, "go.mod") {
		t.Errorf("down outside the repository: %d %s", code, errOut)
	}
}

func TestUnitDeploymentSettingsComeFromTheEnvironment(t *testing.T) {
	p := &services{}
	dir := filepath.Join(t.TempDir(), "env")
	t.Setenv("INFRAWEAVE_LAB_RUN_DIRECTORY", dir)
	t.Setenv("INFRAWEAVE_LAB_RUN_DOCKER", "/bin/docker")
	if _, errOut, code := runWith(t, deploymentTools(t, p), "up", "--hosting-environment", "local-machine", "--capability-profile", "policy-workflows"); code != 0 {
		t.Fatalf("up: %s", errOut)
	}
	if p.run.Directory != dir || p.settings.Run.Docker != "/bin/docker" {
		t.Errorf("up ran in %s with %+v", p.run.Directory, p.settings.Run)
	}
}

func (s *services) Verify(_ context.Context, r testinfrastructure.Run) (localdockerservices.Verification, error) {
	j, err := journal.Read(r.Directory)
	if err != nil {
		return localdockerservices.Verification{}, err
	}
	err = s.step("verify")
	return localdockerservices.Verification{Owner: j.Owner, Passed: err == nil}, err
}

func TestUnitVerifyPrintsItsControlsAndFailsWithThem(t *testing.T) {
	dir := t.TempDir()
	owner := journal.NewOwner()
	if err := journal.Write(
		dir,
		&journal.Deployment{Schema: journal.Schema, Owner: owner, HostingEnvironment: "local-machine", CapabilityProfile: "local-machine/policy-workflows"},
	); err != nil {
		t.Fatal(err)
	}
	p := &services{}
	out, errOut, code := runWith(t, deploymentTools(t, p), "verify", "--directory", dir, "--root", "roots/services")
	if code != 0 || !strings.Contains(out, owner) || !strings.Contains(out, `"passed":true`) || p.settings.Run.Root != "roots/services" {
		t.Errorf("verify: %d\n%s\n%s", code, out, errOut)
	}
	out, errOut, code = runWith(t, deploymentTools(t, &services{fail: "verify"}), "verify", "--directory", dir)
	if code != 1 || !strings.Contains(out, `"passed":false`) || !strings.Contains(errOut, errStep.Error()) {
		t.Errorf("a failing verify: %d\n%s\n%s", code, out, errOut)
	}
	if _, errOut, code := runWith(t, deploymentTools(t, p), "verify"); code != 1 || !strings.Contains(errOut, "--directory is required") {
		t.Errorf("verify without a directory: %d %s", code, errOut)
	}
	tl := deploymentTools(t, p)
	tl.platforms = func(*Config, string) *testinfrastructure.Registry {
		var r testinfrastructure.Registry
		r.Register(capabilityprofile.InfrastructureLocalDockerServices, localtestcontainers.Provisioner{})
		return &r
	}
	if _, errOut, code := runWith(t, tl, "verify", "--directory", dir); code != 1 || !strings.Contains(errOut, "no controls to verify") {
		t.Errorf("verify on a platform without controls: %d %s", code, errOut)
	}
}

// down --owner rebuilds the run from the run-state store into a new
// directory and tears it down there without offboarding: the run's own
// process, which reached the platform, is gone.
func TestUnitDownByOwnerResumesFromTheRunState(t *testing.T) {
	t.Setenv("LAB_GITHUB_ORGANIZATION", "")
	store := t.TempDir()
	owner := journal.NewOwner()
	seed := t.TempDir()
	if err := journal.Write(seed, &journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindManagedCloudPlatform, Owner: owner, HostingEnvironment: "aws",
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, filepath.Join(seed, journal.File))
	if err != nil {
		t.Fatal(err)
	}
	if err := runstate.Directory(store).Put(t.Context(), runstate.JournalKey(owner), raw); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "cleanup")
	out, errOut, code := runWith(t, deploymentTools(t, &services{}), "down", "--owner", owner, "--run-state", runStateURI(store), "--directory", dir)
	// No organization is set, so the run's source repository cannot be
	// read back and the cleanup fails, as it must, after the teardown.
	if code != 1 || !strings.Contains(out, `"offboarding":"skipped-resumed"`) || !strings.Contains(errOut, "LAB_GITHUB_ORGANIZATION is not set") {
		t.Errorf("down --owner: %d\n%s\n%s", code, out, errOut)
	}
	if _, err := journal.Read(dir); err != nil {
		t.Errorf("the run was not rebuilt: %v", err)
	}
	var c journal.Cleanup
	if err := journal.ReadJSON(filepath.Join(dir, journal.CleanupFile), &c); err != nil || c.Owner != owner {
		t.Errorf("cleanup.json %+v %v", c, err)
	}
	if _, _, code := runWith(t, deploymentTools(t, &services{}), "down", "--owner", owner, "--run-state", runStateURI(store), "--directory", dir); code != 1 {
		t.Error("down --owner adopted a directory with a run in it")
	}
	if _, errOut, code := runWith(
		t,
		deploymentTools(t, &services{}),
		"down",
		"--owner",
		journal.NewOwner(),
		"--run-state",
		runStateURI(store),
		"--directory",
		t.TempDir(),
	); code != 1 ||
		!strings.Contains(errOut, "keeps no journal for the owner") {
		t.Errorf("down --owner of an owner the store lacks: %d %s", code, errOut)
	}
}

func TestUnitDownByOwnerRequiresARunState(t *testing.T) {
	owner := journal.NewOwner()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"down", "--owner", owner, "--directory", t.TempDir()}, "--run-state is required for managed-cloud-platform"},
		{[]string{"down", "--owner", owner, "--run-state", runStateURI(t.TempDir())}, "--directory is required"},
		{[]string{"down", "--owner", "someone", "--run-state", runStateURI(t.TempDir()), "--directory", t.TempDir()}, "--owner"},
		{[]string{"down", "--owner", owner, "--run-state", "ftp://bucket", "--directory", t.TempDir()}, "invalid run-state URI"},
	} {
		if _, errOut, code := runWith(t, deploymentTools(t, &services{}), tc.args...); code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.args, code, errOut, tc.want)
		}
	}
	tl := deploymentTools(t, &services{})
	tl.dir = t.TempDir()
	if _, errOut, code := runWith(
		t,
		tl,
		"down",
		"--owner",
		owner,
		"--run-state",
		runStateURI(t.TempDir()),
		"--directory",
		t.TempDir(),
	); code != 1 ||
		!strings.Contains(errOut, "go.mod") {
		t.Errorf("down --owner outside the repository: %d %s", code, errOut)
	}
}

// down on a managed-cloud-platform run directory tears it down through
// the run-state store, with the cloud providers the tools register, and
// offboards nothing a run that never onboarded.
func TestUnitDownTearsACloudRunDownFromItsDirectory(t *testing.T) {
	t.Setenv("LAB_GITHUB_ORGANIZATION", "")
	dir := t.TempDir()
	owner := journal.NewOwner()
	if err := journal.Write(dir, &journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindManagedCloudPlatform, Owner: owner, HostingEnvironment: "aws",
	}); err != nil {
		t.Fatal(err)
	}
	tl := deploymentTools(t, &services{})
	registered := false
	tl.cloudProviders = func() *provider.Registry {
		registered = true
		return &provider.Registry{}
	}
	store := t.TempDir()
	out, errOut, code := runWith(t, tl, "down", "--directory", dir, "--run-state", runStateURI(store))
	if code != 1 || !strings.Contains(out, `"offboarding":"never-onboarded"`) || !strings.Contains(errOut, "LAB_GITHUB_ORGANIZATION is not set") {
		t.Errorf("down: %d\n%s\n%s", code, out, errOut)
	}
	if !registered {
		t.Error("down tore the run down without the tools' cloud providers")
	}
	if _, found, err := runstate.Directory(store).Get(t.Context(), runstate.JournalKey(owner)); err != nil || !found {
		t.Errorf("the journal was not mirrored to the store: %t %v", found, err)
	}
}

func TestUnitVerifyReadsAManagedCloudPlatformJournalThroughItsManifest(t *testing.T) {
	dir := t.TempDir()
	owner := journal.NewOwner()
	if err := journal.Write(dir, &journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindManagedCloudPlatform, Owner: owner, HostingEnvironment: "aws", Terraform: "terraform",
	}); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runWith(t, deploymentTools(t, &services{}), "verify", "--directory", dir)
	if code != 1 || !strings.Contains(out, owner) || !strings.Contains(out, `"name":"manifest"`) || !strings.Contains(out, `"passed":false`) ||
		!strings.Contains(errOut, "control failed: manifest") {
		t.Errorf("verify of a managed cloud platform journal: %d\n%s\n%s", code, out, errOut)
	}
}

// runStateURI is the file URI of the run-state directory dir. A Windows
// path, C:\dir, takes the slash a file URI's path starts with, so the
// drive letter is not read as a host and port.
func runStateURI(dir string) string {
	p := filepath.ToSlash(dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + p
}
