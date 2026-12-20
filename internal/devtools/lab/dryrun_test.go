package lab

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// recordingProvisioner stands for a provisioned test infrastructure: it
// counts every stage a run would start.
type recordingProvisioner struct {
	mu    sync.Mutex
	calls []string
}

func (p *recordingProvisioner) record(stage string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, stage)
}

func (p *recordingProvisioner) Preflight(context.Context, testinfrastructure.Run) (testinfrastructure.Prerequisites, error) {
	p.record("preflight")
	return testinfrastructure.Prerequisites{}, nil
}

func (p *recordingProvisioner) Up(context.Context, testinfrastructure.Run) (journal.Deployment, error) {
	p.record("up")
	return journal.Deployment{}, nil
}

func (p *recordingProvisioner) Attach(context.Context, testinfrastructure.Run, journal.Deployment) (deployment.Manifest, error) {
	p.record("attach")
	return deployment.Manifest{}, nil
}

func (p *recordingProvisioner) Diagnostics(context.Context, testinfrastructure.Run) error {
	p.record("diagnostics")
	return nil
}

func (p *recordingProvisioner) Down(context.Context, testinfrastructure.Run) (journal.Cleanup, error) {
	p.record("down")
	return journal.Cleanup{}, nil
}

func dryRunTools(t *testing.T, repo string) (tools, *fakeGo, *recordingProvisioner) {
	t.Helper()
	tl, f := labTools(t, repo)
	p := &recordingProvisioner{}
	var r testinfrastructure.Registry
	r.Register(capabilityprofile.InfrastructureLocalTestcontainers, p)
	tl.platforms = func(*Config, string) *testinfrastructure.Registry { return &r }
	return tl, f, p
}

func TestUnitADryRunProvisionsNothingAndWritesNoRunDirectory(t *testing.T) {
	repo := repository(t)
	tl, f, p := dryRunTools(t, repo)
	named := filepath.Join(t.TempDir(), "named-run")
	for name, extra := range map[string][]string{"the default run directory": nil, "a named run directory": {"--directory", named}} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{
				"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance",
				"--parallel-job-partition", "core", "--dry-run",
			}, extra...)
			out, errOut, code := runWith(t, tl, args...)
			if code != 0 {
				t.Fatalf("%v = %d, %s", args, code, errOut)
			}
			for _, want := range []string{"local-machine/product-feature-acceptance", "parallel job partitions:", "core", "features:"} {
				if !strings.Contains(out, want) {
					t.Errorf("the dry run lacks %q:\n%s", want, out)
				}
			}
			if len(p.calls) != 0 || len(f.tests) != 0 {
				t.Errorf("a dry run started stages %v and %d go tests", p.calls, len(f.tests))
			}
			for _, dir := range []string{filepath.Join(repo, filepath.FromSlash(DefaultRunDirectory)), named} {
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Errorf("a dry run left the run directory %s (%v)", dir, err)
				}
			}
		})
	}
}

func TestUnitADryRunPrintsTheResolvedRunAsJSON(t *testing.T) {
	tl, _, _ := dryRunTools(t, repository(t))
	out, errOut, code := runWith(t, tl, "run", "--hosting-environment", "local-machine",
		"--capability-profile", "go-acceptance-packages", "--dry-run", "--output", "json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	var d DryRun
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("the dry run is not JSON (%v):\n%s", err, out)
	}
	if d.Runs != string(capabilityprofile.RunsGoPackages) || len(d.GoPackages) != 1 || d.GoPackages[0] != "./..." || d.HostingEnvironment != "local-machine" {
		t.Errorf("the dry run of go-acceptance-packages = %+v", d)
	}
}

func TestUnitADryRunOfACloudProfileNeedsNoProvisioningInputs(t *testing.T) {
	tl, _, _ := dryRunTools(t, repository(t))
	base := []string{
		"run", "--hosting-environment", "aws", "--capability-profile", "cloud-credential-federation",
		"--credential-issuing-path", "infraweave-issued-oidc-token", "--worker-pool-cloud", "gcp", "--dry-run",
	}
	out, errOut, code := runWith(t, tl, append(base, "--run-deploys-into-cloud", "azure")...)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{"@credential-issuing-path:infraweave-issued-oidc-token", "@worker-pool-cloud:gcp", "@run-deploys-into-cloud:azure"} {
		if !strings.Contains(out, want) {
			t.Errorf("the tag expression lacks %s:\n%s", want, out)
		}
	}
	out, errOut, code = runWith(t, tl, append(base, "--run-deploys-into-cloud", "mars")...)
	if code == 0 || !strings.Contains(errOut, "mars") || out != "" {
		t.Errorf("an undeclared cloud = %d, %q, %s; want a refusal naming mars", code, out, errOut)
	}
}

func TestUnitADryRunListsEveryCapabilityProfileOfACloudRunAlone(t *testing.T) {
	tl, _, _ := dryRunTools(t, repository(t))
	out, errOut, code := runWith(t, tl, "run", "--hosting-environment", "aws", "--dry-run", "--output", "json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	var d DryRun
	if err := json.Unmarshal([]byte(out), &d); err != nil || len(d.CapabilityProfiles) < 2 {
		t.Errorf("a whole cloud run lists %+v (%v)", d.CapabilityProfiles, err)
	}
}

func TestUnitADryRunKeepsWhatATestSelectionSelectsAndSaysWhatItDrops(t *testing.T) {
	tl, f, p := dryRunTools(t, repository(t))
	file := writeSelection(t, testselection.Selection{Features: testselection.FeaturesSection{
		ParallelJobPartitions: []testselection.Entry{{Name: "core", Reasons: []string{"changed"}}},
	}})
	base := []string{
		"run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance",
		"--dry-run", "--output", "json", "--test-selection", file,
	}
	out, errOut, code := runWith(t, tl, base...)
	var d DryRun
	if code != 0 || json.Unmarshal([]byte(out), &d) != nil || len(d.ParallelJobPartitions) != 1 || d.ParallelJobPartitions[0] != "core" {
		t.Fatalf("selected partitions = %+v (%d, %s)", d.ParallelJobPartitions, code, errOut)
	}
	none := writeSelection(t, testselection.Selection{Features: testselection.FeaturesSection{Reason: "no changed path is covered"}})
	out, errOut, code = runWith(t, tl, "run", "--hosting-environment", "local-machine", "--capability-profile", "product-feature-acceptance",
		"--parallel-job-partition", "core", "--dry-run", "--output", "json", "--test-selection", none)
	d = DryRun{}
	if code != 0 || json.Unmarshal([]byte(out), &d) != nil || d.NothingSelected != "no changed path is covered" {
		t.Errorf("a selection of nothing = %+v (%d, %s)", d, code, errOut)
	}
	if len(p.calls) != 0 || len(f.tests) != 0 {
		t.Errorf("a dry run started stages %v and %d go tests", p.calls, len(f.tests))
	}
}

func TestUnitARunRefusesAnOutputFormatItCannotUse(t *testing.T) {
	tl, _, _ := dryRunTools(t, repository(t))
	args := []string{"run", "--hosting-environment", "local-machine", "--capability-profile", "go-acceptance-packages"}
	for name, extra := range map[string][]string{
		"json without a dry run": {"--output", "json"},
		"an unknown format":      {"--dry-run", "--output", "yaml"},
	} {
		if _, errOut, code := runWith(t, tl, append(args, extra...)...); code == 0 || !strings.Contains(errOut, "--output") {
			t.Errorf("%s = %d, %s; want a refusal naming --output", name, code, errOut)
		}
	}
}

func TestUnitADryRunOfACloudVCSProfileNarrowsToOneProvider(t *testing.T) {
	tl, _, _ := dryRunTools(t, repository(t))
	base := []string{"run", "--hosting-environment", "aws", "--capability-profile", "vcs-provider-integration", "--dry-run"}
	out, errOut, code := runWith(t, tl, append(base, "--version-control-provider", "github")...)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "(@target:deployed) and @version-control-provider:github") {
		t.Errorf("the tag expression is not narrowed to github:\n%s", out)
	}
	out, errOut, code = runWith(t, tl, append(base, "--version-control-provider", "bitbucket-data-center")...)
	if code == 0 || out != "" ||
		!strings.Contains(errOut, `--version-control-provider "bitbucket-data-center" is no version-control-provider value of aws/vcs-provider-integration`) {
		t.Errorf("a container provider on a cloud = %d, %q, %s; want a refusal naming it", code, out, errOut)
	}
}
