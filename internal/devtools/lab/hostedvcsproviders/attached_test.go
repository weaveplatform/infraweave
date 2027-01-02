package hostedvcsproviders_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/bitbucketdatacenter"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/gitlab"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/hostedvcsproviderstest"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// cloudDeployment is the cloud run's manifest fixture, which a run
// attached to its deployment reads.
func cloudDeployment(t *testing.T) *deployment.Manifest {
	t.Helper()
	raw, err := repofiles.Read(t, "test/lab/deployment/testdata/manifest-cloud.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := deployment.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// attachedRun is a run of pv attached to the cloud deployment of aws's
// vcs-provider-integration, its root a fake stage of the cloud run, each
// phase's options in profiles.
type attachedRun struct {
	*run
	stage    *hostedvcsproviderstest.Stage
	profiles []acceptancerun.Options
}

func newAttachedRun(t *testing.T, pv hostedvcsproviders.Provider, store *hostedvcsproviderstest.Store) *attachedRun {
	t.Helper()
	r := &attachedRun{run: newRun(t, pv, store)}
	m := cloudDeployment(t)
	r.p.Deployment = m
	r.stage = &hostedvcsproviderstest.Stage{
		Dir: t.TempDir(), Root: filepath.Join(r.o.Root, hostedvcsproviders.Roots, pv.Spec().Name),
		Owner: m.Owner, Runner: r.cmds, Events: r.events,
	}
	r.p.Stage = r.stage
	r.p.Profile = func(_ context.Context, _ acceptancerun.Lab, o acceptancerun.Options) (journal.Result, error) {
		r.events.Add("profile " + filepath.Base(o.Directory))
		r.profiles = append(r.profiles, o)
		return r.phase(filepath.Base(o.Directory))
	}
	r.o.Suite = capabilityprofile.Definition{
		HostingEnvironment: "aws", Name: "vcs-provider-integration", Target: capabilityprofile.TargetDeployed,
		ProvisionedTestInfrastructure: capabilityprofile.InfrastructureManagedCloudPlatform,
		GherkinPlacement:              "vcs-provider-integration", GherkinFeaturePath: "features", GherkinTagExpression: "@target:deployed",
	}
	r.o.Platform = capabilityprofile.InfrastructureManagedCloudPlatform
	return r
}

func TestUnitAnAttachedDeploymentNeedsNoTunnelAndNoServices(t *testing.T) {
	pv := newProvider()
	r := newAttachedRun(t, pv, pv.store)
	// The cloud deployments of one workflow run share its run ID.
	r.env["GITHUB_RUN_ID"] = "4242"
	result, err := r.suite(t)
	if err != nil || !result.Passed {
		t.Fatalf("an attached run = %+v, %v", result, err)
	}
	if r.tunnels.Opened() != 0 || len(r.cmds.Ran("docker")) != 0 {
		t.Errorf("an attached run opened %d tunnels and ran docker %v", r.tunnels.Opened(), r.cmds.Ran("docker"))
	}
	for _, e := range r.events.All() {
		if strings.HasPrefix(e, "phase ") || strings.HasPrefix(e, "reach ") {
			t.Errorf("an attached run ran %q", e)
		}
	}
	if len(r.profiles) != len(hostedvcsproviders.Phases) {
		t.Fatalf("profiles %d; want one per phase", len(r.profiles))
	}
	// Decoded, not Read: Windows reports no owner-only mode, which Read
	// requires, and the phases run on Linux and macOS alone.
	raw, err := repofiles.Read(t, filepath.Join(r.o.Directory, acceptancerun.ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	m, err := deployment.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if m.VCS == nil || m.VCS.PublicURL != m.Platform.PublicURL || m.VCS.WebhookListen != "" ||
		m.VCS.HookJournals != filepath.Join(r.o.Directory, hostedvcsproviders.HookDirectory) ||
		m.VCS.TerraformData != filepath.Join(r.stage.Dir, terraform.DataDirectory) || m.CapabilityProfile != "aws/vcs-provider-integration" ||
		m.Sources == nil || len(m.Workers) != 3 || m.Workers[0].CapabilityProfile != m.CapabilityProfile {
		t.Errorf("the phases' manifest = %+v, vcs %+v", m, m.VCS)
	}
	for i, o := range r.profiles {
		name := hostedvcsproviders.Phases[i]
		inv, err := acceptancerun.Resolve(o)
		if err != nil {
			t.Fatal(err)
		}
		if o.Manifest != filepath.Join(r.o.Directory, acceptancerun.ManifestFile) ||
			!slices.Equal(o.Features, []string{hostedvcsproviders.FeatureFile(name)}) ||
			inv.Tags != "(@target:deployed) and @version-control-provider:hosted" || !slices.Contains(o.Environ, "SEED_TOKEN=hosted-token") {
			t.Errorf("phase %s = features %v, tags %q, manifest %s", name, o.Features, inv.Tags, o.Manifest)
		}
	}
	if !strings.HasSuffix(r.recordSuffix(t), "-000000000000") {
		t.Errorf("the suffix %s names no owner", r.recordSuffix(t))
	}
}

// recordSuffix is the suffix the provider's journal holds.
func (r *run) recordSuffix(t *testing.T) string {
	t.Helper()
	var rec struct {
		Suffix string `json:"suffix"`
	}
	raw, err := repofiles.Read(t, filepath.Join(r.o.Directory, hostedvcsproviders.RecordFile))
	if err == nil {
		err = json.Unmarshal(raw, &rec)
	}
	if err != nil {
		t.Fatal(err)
	}
	return rec.Suffix
}

func TestUnitAnAttachedDeploymentRefusesAContainerProvider(t *testing.T) {
	pv := newBridged()
	r := newAttachedRun(t, pv, pv.store)
	result, err := r.suite(t)
	if !errors.Is(err, hostedvcsproviders.ErrUnreachable) || result.Passed ||
		!strings.Contains(err.Error(), "bridged runs as a container") || !strings.Contains(err.Error(), "aws hosting environment") {
		t.Fatalf("a container provider on a cloud deployment = %+v, %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(r.o.Directory, journal.File)); !errors.Is(err, os.ErrNotExist) || len(r.events.All()) != 0 {
		t.Errorf("the refused run started %v", r.events.All())
	}
	reg := hostedvcsproviders.MustRegistry(newProvider(), newBridged())
	if err := reg.Admit("bridged", "gcp", func(string) string { return "set" }); !errors.Is(err, hostedvcsproviders.ErrUnreachable) {
		t.Errorf("Admit a container provider = %v", err)
	}
}

func TestUnitTheProviderRootIsDestroyedBeforeTheDeployment(t *testing.T) {
	pv := newProvider()
	r := newAttachedRun(t, pv, pv.store)
	if _, err := r.suite(t); err != nil {
		t.Fatal(err)
	}
	events := r.events.All()
	applied, destroyed := slices.Index(events, "stage apply"), slices.Index(events, "stage destroy")
	last := slices.Index(events, "profile "+hostedvcsproviders.Phases[len(hostedvcsproviders.Phases)-1])
	if applied < 0 || destroyed < last || last < applied {
		t.Fatalf("events %v; want the stage applied, every phase, then the stage destroyed", events)
	}
	c, v := r.cleanup(t)
	if !c.Passed || v.Terraform == nil || !v.Terraform.EmptyState || v.Remaining == nil || !v.Remaining.Absent() || v.Tunnel != "none" {
		t.Errorf("cleanup %+v, vcs %+v", c, v)
	}
	if len(pv.store.Repositories()) != 0 {
		t.Errorf("the provider still holds %v", pv.store.Repositories())
	}
	// A cleanup in another process destroys the stage again and finds
	// nothing.
	again := hostedvcsproviders.New(hostedvcsproviders.Settings{Provider: pv.Spec().Name, Deployment: r.p.Deployment}, r.o.Root, hostedvcsproviders.MustRegistry(pv))
	again.Commands, again.Environ, again.Stage = r.cmds, r.p.Environ, r.stage
	if c, err := again.Down(
		t.Context(),
		testinfrastructure.Run{Suite: r.o.Suite, Platform: capabilityprofile.InfrastructureHostedVCSProviders, Directory: r.o.Directory},
	); err != nil ||
		!c.Passed {
		t.Errorf("Down again = %+v, %v", c, err)
	}
}

func TestUnitAnAttachedRunNamesEveryVariableItsProviderLacks(t *testing.T) {
	reg := hostedvcsproviders.MustRegistry(newProvider())
	set := map[string]string{"LAB_HOSTED_ORGANIZATION": "org", "LAB_HOSTED_TOKEN": "token"}
	if err := reg.Admit("hosted", "aws", func(k string) string { return set[k] }); err != nil {
		t.Errorf("Admit with every variable set = %v", err)
	}
	err := reg.Admit("hosted", "aws", func(string) string { return " " })
	if !errors.Is(err, hostedvcsproviders.ErrPrerequisite) || !strings.Contains(err.Error(), "hosted needs LAB_HOSTED_ORGANIZATION, LAB_HOSTED_TOKEN, which are not set") {
		t.Errorf("Admit without the variables = %v", err)
	}
	if err := reg.Admit("gitea", "aws", func(string) string { return "" }); err == nil {
		t.Error("Admit admitted an unregistered provider")
	}
}

func TestUnitAnAttachedRunNeedsItsStageAndKeepsItsProvidersEnvironment(t *testing.T) {
	pv := newProvider()
	r := newAttachedRun(t, pv, pv.store)
	r.o.Environ = []string{"SEED_TOKEN=stale", "PATH=/bin"}
	if _, err := r.suite(t); err != nil {
		t.Fatal(err)
	}
	for _, o := range r.profiles {
		if slices.Contains(o.Environ, "SEED_TOKEN=stale") || !slices.Contains(o.Environ, "SEED_TOKEN=hosted-token") || !slices.Contains(o.Environ, "PATH=/bin") {
			t.Errorf("a phase's environment %v", o.Environ)
		}
	}
	for verb, run := range map[string]func(*attachedRun){
		"none":  func(r *attachedRun) { r.p.Stage = nil },
		"init":  func(r *attachedRun) { r.cmds.Fail["terraform init"] = 1 },
		"apply": func(r *attachedRun) { r.cmds.Fail["terraform plan"] = 1 },
	} {
		pv := newProvider()
		r := newAttachedRun(t, pv, pv.store)
		run(r)
		if result, err := r.suite(t); err == nil || result.Passed || !strings.Contains(err.Error(), "hosted") {
			t.Errorf("%s: an attached run = %+v, %v", verb, result, err)
		}
	}
}

func TestUnitACloudRunsEachProviderAttachedToItsDeployment(t *testing.T) {
	pv := newProvider()
	r := newAttachedRun(t, pv, pv.store)
	c := hostedvcsproviders.Cloud{Repository: r.o.Root, Registry: hostedvcsproviders.MustRegistry(pv), Configure: func(p *hostedvcsproviders.Provisioner) {
		p.Commands, p.Environ, p.Profile, p.Wait = r.p.Commands, r.p.Environ, r.p.Profile, r.p.Wait
	}}
	getenv := func(k string) string { return r.env[k] }
	if env, err := c.Environment("hosted", getenv); err != nil || env["SEED_TOKEN"] != "hosted-token" {
		t.Errorf("Environment = %v, %v", env, err)
	}
	if _, err := c.Environment("gitea", getenv); err == nil {
		t.Error("the environment of an unregistered provider")
	}
	if got := c.Secrets("hosted", getenv); !slices.Equal(got, []string{"hosted-token"}) {
		t.Errorf("Secrets = %v", got)
	}
	if got := c.Secrets("gitea", getenv); got != nil {
		t.Errorf("the secrets of an unregistered provider = %v", got)
	}
	if err := c.Admit("hosted", "aws", getenv); err != nil {
		t.Errorf("Admit = %v", err)
	}
	result, err := c.Run(t.Context(), r.lab, r.o, "hosted", r.p.Deployment, r.stage)
	if err != nil || !result.Passed || len(r.profiles) != len(hostedvcsproviders.Phases) {
		t.Errorf("Run = %+v, %v", result, err)
	}
}

// twoForms is a provider in a container on the local machine whose
// attached form, which a run attached to a cloud deployment reaches, is a
// hosted service holding the same store.
type twoForms struct {
	bridged
	hosted *provider
}

func (f twoForms) Attached() hostedvcsproviders.Provider { return f.hosted }

func newTwoForms() twoForms {
	b := newBridged()
	b.spec.Name = "two-forms"
	h := newProvider()
	h.spec.Name, h.store = "two-forms", b.store
	return twoForms{bridged: b, hosted: h}
}

func TestUnitAnAttachedRunReachesItsProvidersAttachedForm(t *testing.T) {
	pv := newTwoForms()
	r := newAttachedRun(t, pv, pv.store)
	result, err := r.suite(t)
	if err != nil || !result.Passed {
		t.Fatalf("an attached run of a provider with an attached form = %+v, %v", result, err)
	}
	if len(r.cmds.Ran("docker")) != 0 || len(r.profiles) != len(hostedvcsproviders.Phases) {
		t.Errorf("the attached run ran docker %v and %d phases", r.cmds.Ran("docker"), len(r.profiles))
	}
	if c, v := r.cleanup(t); !c.Passed || v.Remaining == nil || v.Remaining.ContainerGone || v.Stopped != true {
		t.Errorf("cleanup %+v, vcs %+v", c, v)
	}
	reg := hostedvcsproviders.MustRegistry(pv)
	if local, err := reg.Lookup("two-forms"); err != nil {
		t.Fatal(err)
	} else if _, bridged := local.(hostedvcsproviders.Bridged); !bridged {
		t.Errorf("the local machine's form of the provider is %T", local)
	}
	if err := reg.Admit("two-forms", "aws", func(k string) string { return r.env[k] }); err != nil {
		t.Errorf("Admit the attached form = %v", err)
	}
	c := hostedvcsproviders.Cloud{Registry: reg}
	getenv := func(k string) string { return r.env[k] }
	if got := c.Secrets("two-forms", getenv); !slices.Equal(got, []string{"hosted-token"}) {
		t.Errorf("the attached form's secrets = %v", got)
	}
	if env, err := c.Environment("two-forms", getenv); err != nil || env["SEED_TOKEN"] != "hosted-token" {
		t.Errorf("the attached form's environment = %v, %v", env, err)
	}
}

func TestUnitTheRegistryRefusesAnAttachedFormThatIsNoneOfTheProvider(t *testing.T) {
	for name, change := range map[string]func(*twoForms){
		"renamed":   func(f *twoForms) { f.hosted.spec.Name = "other" },
		"container": func(f *twoForms) { f.hosted.spec.Delivery = hostedvcsproviders.Bridge },
		"invalid":   func(f *twoForms) { f.hosted.spec.Test = "TestUnitHosted" },
	} {
		pv := newTwoForms()
		change(&pv)
		if _, err := hostedvcsproviders.NewRegistry(pv); !errors.Is(err, hostedvcsproviders.ErrProvider) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitAnAttachedDeploymentAdmitsGitLabAndRefusesBitbucketDataCenter(t *testing.T) {
	reg := hostedvcsproviders.MustRegistry(gitlab.Provider{}, bitbucketdatacenter.Provider{})
	set := map[string]string{"LAB_GITLAB_GROUP": "lab-group", "LAB_GITLAB_TOKEN": "lab-token"}
	getenv := func(k string) string { return set[k] }
	for _, cloud := range []string{"aws", "azure", "gcp"} {
		if err := reg.Admit("gitlab", cloud, getenv); err != nil {
			t.Errorf("Admit gitlab on %s = %v", cloud, err)
		}
		err := reg.Admit("bitbucket-data-center", cloud, func(string) string { return "set" })
		if !errors.Is(err, hostedvcsproviders.ErrUnreachable) || !strings.Contains(err.Error(), cloud+" hosting environment") {
			t.Errorf("Admit bitbucket-data-center on %s = %v", cloud, err)
		}
	}
	err := reg.Admit("gitlab", "aws", func(string) string { return "" })
	if !errors.Is(err, hostedvcsproviders.ErrPrerequisite) || !strings.Contains(err.Error(), "gitlab needs LAB_GITLAB_GROUP, LAB_GITLAB_TOKEN, which are not set") {
		t.Errorf("Admit gitlab without its group and token = %v", err)
	}
	c := hostedvcsproviders.Cloud{Registry: reg}
	got := c.Secrets("gitlab", getenv)
	slices.Sort(got)
	if !slices.Equal(got, []string{"lab-group", "lab-token"}) {
		t.Errorf("gitlab's secrets on a cloud = %v", got)
	}
	if pv, err := reg.Lookup("gitlab"); err != nil {
		t.Fatal(err)
	} else if _, bridged := pv.(hostedvcsproviders.Bridged); !bridged {
		t.Errorf("gitlab on the local machine is %T, not its container", pv)
	}
}
