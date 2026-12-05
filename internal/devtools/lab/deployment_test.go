package lab

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/containers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// services is a dockerservices platform that writes a journal, hands over
// a services manifest and cleans up, failing the step fail names.
type services struct {
	fail  string
	steps []string
	// settings are the settings the registry was built with.
	settings *Config
	run      platform.Run
}

var errStep = errors.New("the platform step failed")

func TestUnitDownRecoversTheVCSProviderFromTheJournal(t *testing.T) {
	directory := t.TempDir()
	j := &journal.Deployment{
		Schema: journal.Schema, Owner: journal.NewOwner(), Suite: "vcs",
		Platform: string(suite.PlatformVCS), Provider: "gitlab",
	}
	if err := journal.Write(directory, j); err != nil {
		t.Fatal(err)
	}
	tl, _ := labTools(t, repository(t))
	root := newRoot(tl)
	args := []string{"down", "--directory", directory}
	down, _, err := root.Find(args)
	if err != nil {
		t.Fatal(err)
	}
	down.RunE = func(cmd *cobra.Command, _ []string) error {
		p, run, err := tl.deployed(cmd)
		if _, ok := p.(*vcsplatform.Platform); err == nil && (!ok || run.Platform != suite.PlatformVCS ||
			run.Owner != j.Owner || run.Directory != directory || run.Suite.Name != j.Suite) {
			t.Errorf("recovered platform %T and run %+v", p, run)
		}
		return err
	}
	root.SetArgs(args)
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	j.Provider = "unknown"
	if err := journal.Write(directory, j); err != nil {
		t.Fatal(err)
	}
	if _, stderr, exit := runWith(t, tl, args...); exit != 1 || !strings.Contains(stderr, `"unknown"`) {
		t.Fatalf("down accepted an unknown provider: exit %d, %s", exit, stderr)
	}
}

func (s *services) step(name string) error {
	s.steps = append(s.steps, name)
	if s.fail == name {
		return errStep
	}
	return nil
}

func (s *services) Preflight(context.Context, platform.Run) (platform.Prerequisites, error) {
	return platform.Prerequisites{TerraformVersion: deps.Terraform.Version}, s.step("preflight")
}

func (s *services) Up(_ context.Context, r platform.Run) (journal.Deployment, error) {
	s.run = r
	j := journal.Deployment{Schema: journal.Schema, Owner: r.Owner, Suite: r.Suite.Name, Terraform: "terraform"}
	if err := journal.Write(r.Directory, &j); err != nil {
		return journal.Deployment{}, err
	}
	return j, s.step("up")
}

func (s *services) Attach(_ context.Context, j journal.Deployment) (deployment.Deployment, error) {
	return dockerservices.Manifest(dockerservices.Services{
		Owner: j.Owner, Suite: j.Suite,
		Postgres:    deployment.DeployedPostgres{Container: strings.Repeat("a", 64), DSN: "postgres://infraweave@127.0.0.1:5432/infraweave"},
		ObjectStore: deployment.DeployedObjectStore{Container: strings.Repeat("b", 64), Endpoint: "http://127.0.0.1:9000"},
		Gitea:       deployment.DeployedGitea{Container: strings.Repeat("c", 64), URL: "https://127.0.0.1:3000", CAFile: "/lab/pki/gitea-ca.pem"},
	}, suite.PlatformDockerServices), s.step("attach")
}

func (s *services) Diagnostics(context.Context, platform.Run) error { return s.step("diagnostics") }

func (s *services) Down(_ context.Context, r platform.Run) (journal.Cleanup, error) {
	j, err := journal.Read(r.Directory)
	if err != nil {
		return journal.Cleanup{}, err
	}
	return journal.Cleanup{Owner: j.Owner, Passed: s.fail != "down"}, s.step("down")
}

func deploymentTools(t *testing.T, p *services) tools {
	t.Helper()
	tl, _ := labTools(t, repository(t))
	tl.platforms = func(c *Config, _ string) *platform.Registry {
		p.settings = c
		var r platform.Registry
		r.Register(suite.PlatformContainers, containers.Platform{})
		r.Register(suite.PlatformDockerServices, p)
		return &r
	}
	return tl
}

func TestUnitUpWritesTheManifestAndDownRemovesIt(t *testing.T) {
	p := &services{}
	tl := deploymentTools(t, p)
	dir := filepath.Join(t.TempDir(), "policies")
	out, errOut, code := runWith(t, tl, "up", "policies", "--directory", dir, "--root", "roots/services", "--terraform", "/bin/terraform")
	if code != 0 || !strings.Contains(out, `"suite":"policies"`) {
		t.Fatalf("up: %d\n%s\n%s", code, out, errOut)
	}
	if p.settings.Run.Root != "roots/services" || p.settings.Run.Terraform != "/bin/terraform" {
		t.Errorf("settings %+v", p.settings.Run)
	}
	if _, err := deployment.ReadDeployment(filepath.Join(dir, scenario.ManifestFile)); err != nil && !errors.Is(err, deployment.ErrLab) {
		t.Errorf("acceptance.json: %v", err)
	}
	if p.run.Platform != suite.PlatformDockerServices || p.run.Directory != dir {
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
		_, errOut, code := runWith(t, deploymentTools(t, p), "up", "policies", "--directory", filepath.Join(t.TempDir(), "new"))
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
		{[]string{"up", "policies"}, "--directory is required"},
		{[]string{"up", "missing", "--directory", t.TempDir()}, "missing"},
		{[]string{"up", "policies", "--platform", "moon", "--directory", t.TempDir()}, `platform "moon" is not one of`},
		{[]string{"up", "policies", "--platform", "aws", "--directory", t.TempDir()}, "not available to infraweave-lab"},
		{[]string{"up", "workers-aws", "--directory", t.TempDir()}, "use infraweave-lab run workers-aws"},
		{[]string{"up", "core", "--directory", t.TempDir()}, "platform containers provisions nothing"},
		{[]string{"up", "policies", "--directory", used}, "is not empty"},
	} {
		p := &services{}
		if _, errOut, code := runWith(t, deploymentTools(t, p), tc.args...); code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.args, code, errOut, tc.want)
		}
	}
}

func TestUnitUpOutsideTheRepositoryFails(t *testing.T) {
	tl := deploymentTools(t, &services{})
	tl.dir = t.TempDir()
	if _, errOut, code := runWith(t, tl, "up", "policies", "--directory", t.TempDir()); code != 1 || !strings.Contains(errOut, "go.mod") {
		t.Errorf("up: %d %s", code, errOut)
	}
}

func TestUnitDownRefusesWhatItDoesNotRemove(t *testing.T) {
	managed := t.TempDir()
	if err := journal.Write(managed, &journal.Deployment{Schema: journal.Schema, Kind: journal.KindManagedCloudWorkers, Owner: journal.NewOwner()}); err != nil {
		t.Fatal(err)
	}
	foreignState := t.TempDir()
	if err := journal.Write(foreignState, &journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindManagedCloudWorkers, Owner: journal.NewOwner(),
		Suite: "workers-aws", Platform: "aws", State: &journal.StateLocation{Bucket: "other-bucket", Region: "eu-north-1"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"down"}, "--directory is required"},
		{[]string{"down", "--directory", t.TempDir()}, "deployment.json"},
		{[]string{"down", "--directory", managed}, "of kind managed-cloud-workers"},
		{[]string{"down", "--directory", foreignState}, "must match the suite, owner and state backend"},
	} {
		if _, errOut, code := runWith(t, deploymentTools(t, &services{}), tc.args...); code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.args, code, errOut, tc.want)
		}
	}
}

func TestUnitDownRefusesAnUnlockForALocalRun(t *testing.T) {
	directory := t.TempDir()
	if err := journal.Write(directory, &journal.Deployment{Schema: journal.Schema, Owner: journal.NewOwner(), Suite: "policies"}); err != nil {
		t.Fatal(err)
	}
	p := &services{}
	tl := deploymentTools(t, p)
	for _, tc := range []struct {
		ref, want string
	}{
		{"aws/cluster=untrusted", "--unlock requires cloud/root=Terraform-lock-ID"},
		{"aws/cluster=a1000000-0000-0000-0000-000000000001", "--unlock requires a cloud run receipt"},
	} {
		_, stderr, exit := runWith(t, tl, "down", "--directory", directory, "--unlock", tc.ref)
		if exit != 1 || !strings.Contains(stderr, tc.want) || len(p.steps) != 0 {
			t.Fatalf("down accepted an unlock for a local run: exit %d, %s, steps %v", exit, stderr, p.steps)
		}
	}
}

func TestUnitAFailedDownPrintsItsCleanupAndFails(t *testing.T) {
	dir := t.TempDir()
	owner := journal.NewOwner()
	if err := journal.Write(dir, &journal.Deployment{Schema: journal.Schema, Owner: owner, Suite: "policies"}); err != nil {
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
	if _, errOut, code := runWith(t, deploymentTools(t, p), "up", "policies"); code != 0 {
		t.Fatalf("up: %s", errOut)
	}
	if p.run.Directory != dir || p.settings.Run.Docker != "/bin/docker" {
		t.Errorf("up ran in %s with %+v", p.run.Directory, p.settings.Run)
	}
}

func (s *services) Verify(_ context.Context, r platform.Run) (dockerservices.Verification, error) {
	j, err := journal.Read(r.Directory)
	if err != nil {
		return dockerservices.Verification{}, err
	}
	err = s.step("verify")
	return dockerservices.Verification{Owner: j.Owner, Passed: err == nil}, err
}

func TestUnitVerifyPrintsItsControlsAndFailsWithThem(t *testing.T) {
	dir := t.TempDir()
	owner := journal.NewOwner()
	if err := journal.Write(dir, &journal.Deployment{Schema: journal.Schema, Owner: owner, Suite: "policies"}); err != nil {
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
	tl.platforms = func(*Config, string) *platform.Registry {
		var r platform.Registry
		r.Register(suite.PlatformDockerServices, containers.Platform{})
		return &r
	}
	if _, errOut, code := runWith(t, tl, "verify", "--directory", dir); code != 1 || !strings.Contains(errOut, "no controls to verify") {
		t.Errorf("verify on a platform without controls: %d %s", code, errOut)
	}
}
