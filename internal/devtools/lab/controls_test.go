package lab

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localk3scluster"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localtestcontainers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// controlRun records the controls it was asked to run and fails when
// fail is set.
type controlRun struct {
	base     localk3scluster.Controls
	settings *Config
	fail     bool
}

func (c *controlRun) Run(context.Context) (localk3scluster.Record, error) {
	if c.fail {
		return localk3scluster.Record{Revision: c.base.Revision}, errStep
	}
	return localk3scluster.Record{Passed: true, Revision: c.base.Revision, Controls: []string{localk3scluster.ControlAttached}}, nil
}

func controlTools(t *testing.T, run *controlRun) tools {
	t.Helper()
	tl, _ := labTools(t, repository(t))
	tl.controls = func(c *Config, _ string, base localk3scluster.Controls) controller {
		run.base, run.settings = base, c
		return run
	}
	return tl
}

func TestUnitControlsPrintsItsHelp(t *testing.T) {
	out, errOut, code := runWith(t, controlTools(t, &controlRun{}), "controls")
	if code != 0 || !strings.Contains(out, "controls kubernetes --directory") {
		t.Errorf("controls: %d\n%s\n%s", code, out, errOut)
	}
}

func TestUnitControlsRunTheClusterControlsInANewDirectory(t *testing.T) {
	run := &controlRun{}
	dir := filepath.Join(t.TempDir(), "controls")
	out, errOut, code := runWith(t, controlTools(t, run), "controls", "kubernetes", "--directory", dir, "--docker", "/bin/docker")
	if code != 0 || !strings.Contains(out, `"passed":true`) || !strings.Contains(out, localk3scluster.ControlAttached) {
		t.Fatalf("controls: %d\n%s\n%s", code, out, errOut)
	}
	if run.base.Directory != dir || run.base.Suite.ID() != "local-machine/kubernetes-worker-execution" || run.base.Revision != "0123456789abcdef0123456789abcdef01234567" ||
		run.base.Progress == nil || run.settings.Run.Docker != "/bin/docker" {
		t.Errorf("controls ran %+v with %+v", run.base, run.settings.Run)
	}
	out, errOut, code = runWith(t, controlTools(t, &controlRun{fail: true}), "controls", "kubernetes", "--directory", filepath.Join(t.TempDir(), "failing"))
	if code != 1 || !strings.Contains(out, `"passed":false`) || !strings.Contains(errOut, errStep.Error()) {
		t.Errorf("failing controls: %d\n%s\n%s", code, out, errOut)
	}
}

// cloudControlRun records the base it was built from and returns record.
type cloudControlRun struct {
	base   managedcloudplatform.Controls
	record managedcloudplatform.ControlsRecord
	err    error
}

func (c *cloudControlRun) Run(context.Context) (managedcloudplatform.ControlsRecord, error) {
	return c.record, c.err
}

func cloudControlTools(t *testing.T, run *cloudControlRun) tools {
	t.Helper()
	tl, _ := labTools(t, repository(t))
	tl.cloudControls = func(base managedcloudplatform.Controls) cloudController {
		run.base = base
		return run
	}
	return tl
}

// controls managed-cloud-platform runs the controls in a new directory
// with the repository's roots and the Docker and Terraform it is given,
// prints their record and fails with them.
func TestUnitControlsManagedCloudPlatformWritesItsRecord(t *testing.T) {
	passed := managedcloudplatform.ControlsRecord{
		Schema: managedcloudplatform.ControlsSchema, Passed: true,
		Environments: map[string]managedcloudplatform.EnvironmentControls{
			"aws": {Controls: []managedcloudplatform.ControlResult{{Name: managedcloudplatform.ControlPreflight, Passed: true}}},
		},
	}
	run := &cloudControlRun{record: passed}
	tl := cloudControlTools(t, run)
	dir := filepath.Join(t.TempDir(), "controls")
	out, errOut, code := runWith(t, tl, "controls", "managed-cloud-platform", "--directory", dir, "--docker", "/bin/docker", "--terraform", "/bin/terraform")
	if code != 0 || !strings.Contains(out, `"passed":true`) || !strings.Contains(out, managedcloudplatform.ControlPreflight) {
		t.Fatalf("controls: %d\n%s\n%s", code, out, errOut)
	}
	if run.base.Directory != dir || run.base.Root != tl.dir || run.base.Docker != "/bin/docker" || run.base.Terraform != "/bin/terraform" ||
		run.base.Progress == nil || run.base.Commands == nil {
		t.Errorf("controls ran %+v", run.base)
	}
	failing := &cloudControlRun{record: managedcloudplatform.ControlsRecord{Schema: managedcloudplatform.ControlsSchema}, err: errStep}
	out, errOut, code = runWith(t, cloudControlTools(t, failing), "controls", "managed-cloud-platform", "--directory", filepath.Join(t.TempDir(), "failing"))
	if code != 1 || !strings.Contains(out, `"passed":false`) || !strings.Contains(errOut, errStep.Error()) {
		t.Errorf("failing controls: %d\n%s\n%s", code, out, errOut)
	}
	used := t.TempDir()
	if err := os.WriteFile(filepath.Join(used, "run"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"controls", "managed-cloud-platform"},
		{"controls", "managed-cloud-platform", "--directory", used},
	} {
		if _, _, code := runWith(t, cloudControlTools(t, &cloudControlRun{}), args...); code != 1 {
			t.Errorf("%v: %d", args, code)
		}
	}
	outside := cloudControlTools(t, &cloudControlRun{})
	outside.dir = t.TempDir()
	if _, errOut, code := runWith(t, outside, "controls", "managed-cloud-platform", "--directory", t.TempDir()); code != 1 || !strings.Contains(errOut, "go.mod") {
		t.Errorf("controls outside the repository: %d %s", code, errOut)
	}
	if c, ok := cloudControls(managedcloudplatform.Controls{Directory: "/run"}).(*managedcloudplatform.Controls); !ok || c.Directory != "/run" {
		t.Errorf("the shipped cloud controls are %+v", c)
	}
}

func TestUnitControlsRefuseWhatTheyCannotProve(t *testing.T) {
	used := t.TempDir()
	if err := os.WriteFile(filepath.Join(used, "run"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"controls", "kubernetes"}, "--directory is required"},
		{[]string{"controls", "policies"}, `unknown command "policies"`},
		{[]string{"controls", "kubernetes", "--directory", used}, "is not empty"},
	} {
		if _, errOut, code := runWith(t, controlTools(t, &controlRun{}), tc.args...); code != 1 || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: %d %s; want %q", tc.args, code, errOut, tc.want)
		}
	}
	for profile, want := range map[string]string{"missing": "missing", "policy-workflows": "controls prove local-k3s-cluster"} {
		tl := controlTools(t, &controlRun{})
		root := newRoot(tl)
		cmd, _, err := root.Find([]string{"controls", "kubernetes"})
		if err != nil {
			t.Fatal(err)
		}
		cmd.RunE = func(cmd *cobra.Command, _ []string) error { return tl.controlsRun(cmd, profile) }
		root.SetArgs([]string{"controls", "kubernetes", "--directory", t.TempDir()})
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		if err := root.ExecuteContext(context.Background()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("controls of capability profile %s: %v; want %q", profile, err, want)
		}
	}
	tl := controlTools(t, &controlRun{})
	tl.dir = t.TempDir()
	if _, errOut, code := runWith(t, tl, "controls", "kubernetes", "--directory", t.TempDir()); code != 1 || !strings.Contains(errOut, "go.mod") {
		t.Errorf("controls outside the repository: %d %s", code, errOut)
	}
	tl = controlTools(t, &controlRun{})
	tl.commands = failing{}
	if _, errOut, code := runWith(t, tl, "controls", "kubernetes", "--directory", t.TempDir()); code != 1 || !strings.Contains(errOut, "git rev-parse HEAD") {
		t.Errorf("controls without git: %d %s", code, errOut)
	}
}

// failing starts no command.
type failing struct{}

func (failing) Start(command.Spec) (command.Process, error) { return nil, os.ErrNotExist }

func TestUnitTheShippedControlsRunOnTheKubeClusterPlatform(t *testing.T) {
	c := clusterControls(&Config{Run: RunSettings{Root: "roots/services"}}, "/repo", localk3scluster.Controls{Directory: "/run"})
	k, ok := c.(*localk3scluster.Controls)
	if !ok || k.Platform == nil || k.Platform.Name() != capabilityprofile.InfrastructureLocalK3sCluster || k.Cluster == nil || k.Cluster.Services != k.Platform ||
		k.Directory != "/run" || k.Platform.Root != filepath.Join("/repo", "roots", "services") {
		t.Errorf("controls %+v", c)
	}
}

func TestUnitDownAndVerifyUseThePlatformTheManifestNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports no owner-only file mode, so deployment.Read refuses every manifest")
	}
	dir := t.TempDir()
	owner := journal.NewOwner()
	if err := journal.Write(
		dir,
		&journal.Deployment{Schema: journal.Schema, Owner: owner, HostingEnvironment: "local-machine", CapabilityProfile: "local-machine/kubernetes-worker-execution"},
	); err != nil {
		t.Fatal(err)
	}
	d := localdockerservices.Manifest(localdockerservices.Services{
		Owner: owner, CapabilityProfile: "local-machine/kubernetes-worker-execution",
		Postgres:    deployment.Postgres{Container: strings.Repeat("a", 64), DSN: "postgres://infraweave@127.0.0.1:5432/infraweave"},
		ObjectStore: deployment.ObjectStore{Container: strings.Repeat("b", 64), Endpoint: "http://127.0.0.1:9000"},
		Gitea:       deployment.Gitea{Container: strings.Repeat("c", 64), URL: "https://127.0.0.1:3000", CAFile: "/run/pki/gitea-ca.pem"},
		Kubernetes: &deployment.Kubernetes{
			Container: strings.Repeat("d", 64), Endpoint: "https://127.0.0.1:6443",
			Namespace: deployment.KubernetesNamespace(owner), Kubeconfig: "/run/pki/kubernetes.json",
		},
	}, capabilityprofile.InfrastructureLocalK3sCluster)
	if err := deployment.Write(filepath.Join(dir, acceptancerun.ManifestFile), &d); err != nil {
		t.Fatal(err)
	}
	services, cluster := &services{}, &services{}
	tl, _ := labTools(t, repository(t))
	tl.platforms = func(*Config, string) *testinfrastructure.Registry {
		var r testinfrastructure.Registry
		r.Register(capabilityprofile.InfrastructureLocalTestcontainers, localtestcontainers.Provisioner{})
		r.Register(capabilityprofile.InfrastructureLocalDockerServices, services)
		r.Register(capabilityprofile.InfrastructureLocalK3sCluster, cluster)
		return &r
	}
	for _, verb := range []string{"verify", "down"} {
		if out, errOut, code := runWith(t, tl, verb, "--directory", dir); code != 0 {
			t.Fatalf("%s: %d\n%s\n%s", verb, code, out, errOut)
		}
	}
	if len(services.steps) != 0 || strings.Join(cluster.steps, ",") != "verify,down" {
		t.Errorf("localdockerservices ran %v, localk3scluster %v", services.steps, cluster.steps)
	}
}

// controlsJournal writes a journal of kind into dir and returns dir.
func controlsJournal(t *testing.T, dir, kind string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(dir, &journal.Deployment{
		Schema: journal.Schema, Kind: kind, Owner: journal.NewOwner(), HostingEnvironment: "aws",
		CapabilityProfile: "aws/product-feature-acceptance",
	}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestUnitControlsCleanupTakesDownTheRunnerServicesAndLeavesTheManagedCloudPlatform(t *testing.T) {
	services := &services{}
	tl := deploymentTools(t, services)
	root := t.TempDir()
	local := controlsJournal(t, filepath.Join(root, "aws", "services"), "")
	cloud := controlsJournal(t, filepath.Join(root, "aws", "owner-a"), journal.KindManagedCloudPlatform)
	out, errOut, code := runWith(t, tl, "controls", "managed-cloud-platform", "down", "--directory", root)
	if code != 0 {
		t.Fatalf("down: %d\n%s\n%s", code, out, errOut)
	}
	if strings.Join(services.steps, ",") != "down" {
		t.Errorf("the fake provider ran %v", services.steps)
	}
	if !strings.Contains(out, "leaves "+cloud+": its managed-cloud-platform journal") || !strings.Contains(out, "takes down "+local+"\n") {
		t.Errorf("down printed\n%s", out)
	}
	if _, err := journal.Read(cloud); err != nil {
		t.Errorf("the managed cloud platform's journal: %v", err)
	}
	services.fail = "down"
	if out, errOut, code := runWith(t, tl, "controls", "managed-cloud-platform", "down", "--directory", root); code != 1 || !strings.Contains(errOut, local) {
		t.Errorf("a failing teardown: %d\n%s\n%s", code, out, errOut)
	}
	if out, errOut, code := runWith(t, tl, "controls", "managed-cloud-platform", "down", "--directory", filepath.Join(root, "absent")); code != 0 ||
		!strings.Contains(out, "no deployment") {
		t.Errorf("a directory the controls never made: %d\n%s\n%s", code, out, errOut)
	}
	if _, errOut, code := runWith(t, tl, "controls", "managed-cloud-platform", "down"); code != 1 || !strings.Contains(errOut, "--directory is required") {
		t.Errorf("without --directory: %d %s", code, errOut)
	}
}
