package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

// ControlsFile is the record Controls writes in its directory.
const ControlsFile = "controls.json"

// ControlsSchema is the schema of ControlsFile.
const ControlsSchema = 1

// The controls each hosting environment runs, in order; each needs the
// ones before it.
const (
	ControlPreflight      = "preflight passes, and refuses a leased App before anything is provisioned"
	ControlAttached       = "up and attach verify the manifest and keep the journal in the run-state store"
	ControlForeignJournal = "a journal naming another owner is refused before anything is destroyed"
	ControlFailedUp       = "a failed up's teardown leaves nothing on any cloud"
	ControlResumed        = "a fresh process resumes from the run-state store and leaves nothing"
	ControlLeftBehind     = "a resource left under the owner's label fails the teardown, which names it"
	ControlWholeRun       = "a whole coverage run of the hosting environment's capability profiles, the first failing, records it failed and the others passed, " +
		"cloud-credential-federation among them, proving its whole grid, checks each deployed target's run space for leftovers, collects each one's coverage and tears down once"
)

// ControlNames are the controls in the order they run.
var ControlNames = []string{
	ControlPreflight, ControlAttached, ControlForeignJournal, ControlFailedUp, ControlResumed, ControlLeftBehind, ControlWholeRun,
}

// The bounds the controls run within. A teardown's readback waits up to
// its cleanup bound for what remains, so the bound a control expects to
// fail at is short, and every other the time three fixture clouds take to
// tear down in parallel, with room for a readback that meets another
// cloud's resources still going.
const (
	ControlsCleanupSeconds    = 120
	ControlsLeftBehindSeconds = 15
)

var (
	// ErrControls is returned for a control whose outcome is not the one
	// it requires.
	ErrControls = errors.New("managed cloud platform failure control")
	// ErrControlsCleanup is returned when the controls' own cleanup of a
	// deployment fails; its run directory is kept.
	ErrControlsCleanup = errors.New("managed cloud platform control cleanup failed; run directories retained")
	// errUnmet is the outcome of a control that ran but did not hold.
	errUnmet = errors.New("unmet")
)

// ControlResult is one control of one hosting environment.
type ControlResult struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Error  string `json:"error,omitempty"`
}

// EnvironmentControls are one hosting environment's controls, in order.
type EnvironmentControls struct {
	Controls []ControlResult `json:"controls"`
}

// ControlsRecord is controls.json: every hosting environment's controls
// and whether all passed. It holds no key, token or inputs file.
type ControlsRecord struct {
	Schema       int                            `json:"schema"`
	Environments map[string]EnvironmentControls `json:"environments"`
	Passed       bool                           `json:"passed"`
}

// Fakes are what stands in for one hosting environment's clouds: each
// worker pool cloud's fake cloud and the provider that reads it.
type Fakes struct {
	Environment string
	Clouds      map[string]*fake.Cloud
	Providers   map[string]*fake.Provider
}

// records are every resource the fakes' clouds hold.
func (f Fakes) records() ([]fake.Record, error) {
	var out []fake.Record
	for _, cloud := range slices.Sorted(maps.Keys(f.Clouds)) {
		records, err := f.Clouds[cloud].List()
		if err != nil {
			return nil, err //nolint:wrapcheck // the fake cloud names its directory
		}
		out = append(out, records...)
	}
	return out, nil
}

// Controls proves, on the fake provider, the managed cloud platform's
// provisioning, verification, failure and teardown controls for each
// hosting environment, with the fixture roots in place of the cloud
// roots and the runner's real services root.
type Controls struct {
	// Root is the repository; Terraform and Docker the executables, empty
	// for those on the PATH; Commands starts them and git, nil is
	// command.Exec.
	Root, Terraform, Docker string
	Commands                command.Runner
	// Directory is new or empty; each hosting environment's deployments,
	// fake cloud and run-state store go below <Directory>/<environment>.
	Directory string
	Progress  *evidence.Progress
	// Environments are the hosting environments to prove; empty is every
	// one with a managed cloud platform.
	Environments []string
	// CleanupSeconds is the teardowns' bound, and LeftBehindSeconds the
	// bound of the teardown that must find a resource left; zero is
	// ControlsCleanupSeconds and ControlsLeftBehindSeconds.
	CleanupSeconds, LeftBehindSeconds int
	// Break, when set, is called with the hosting environment's fakes
	// before the control it names runs.
	Break func(control string, f Fakes)

	// secrets generates each deployment's credentials; nil is
	// generateSecrets.
	secrets func(directory string) (Secrets, error)
}

// Run runs every hosting environment's controls in order, each
// environment's stopping at its first failure. Whatever happens, it then
// tears down every deployment the controls brought up that is not
// already torn down, writes controls.json and returns an error naming the
// first control that failed.
func (c *Controls) Run(ctx context.Context) (ControlsRecord, error) {
	rec := ControlsRecord{Schema: ControlsSchema, Environments: map[string]EnvironmentControls{}}
	cat, err := capabilityprofile.Load()
	if err != nil {
		return rec, c.write(&rec, fmt.Errorf("%w: the catalogue: %w", ErrControls, err))
	}
	var errs []error
	for _, name := range c.environments(cat) {
		env := &environmentControls{Controls: c, name: name, record: EnvironmentControls{Controls: []ControlResult{}}}
		err := env.run(ctx, cat)
		rec.Environments[name] = env.record
		errs = append(errs, err)
	}
	return rec, c.write(&rec, errors.Join(errs...))
}

// write records whether err is nil in rec and writes controls.json.
func (c *Controls) write(rec *ControlsRecord, err error) error {
	rec.Passed = err == nil
	if werr := journal.WriteJSON(filepath.Join(c.Directory, ControlsFile), rec); werr != nil {
		rec.Passed = false
		err = errors.Join(err, werr)
	}
	return err
}

func (c *Controls) environments(cat *capabilityprofile.Catalog) []string {
	if len(c.Environments) > 0 {
		return c.Environments
	}
	var out []string
	for _, name := range capabilityprofile.HostingEnvironments {
		if e, err := cat.Environment(name); err == nil && e.ManagedCloudPlatform != nil {
			out = append(out, name)
		}
	}
	return out
}

func (c *Controls) cleanupSeconds() int {
	if c.CleanupSeconds > 0 {
		return c.CleanupSeconds
	}
	return ControlsCleanupSeconds
}

func (c *Controls) leftBehindSeconds() int {
	if c.LeftBehindSeconds > 0 {
		return c.LeftBehindSeconds
	}
	return ControlsLeftBehindSeconds
}

// environmentControls is one hosting environment's controls and what
// they stood up.
type environmentControls struct {
	*Controls
	name      string
	directory string
	record    EnvironmentControls

	env       capabilityprofile.Environment
	suite     capabilityprofile.Definition
	fakes     Fakes
	registry  *provider.Registry
	store     runstate.Directory
	cert      loopbackCertificate
	tunnel    *loopbackTunnel
	github    *gitHubStandIn
	gitlab    *loopbackServer
	apis      map[string]*loopbackServer
	onboarder *controlsOnboarder
	getenv    func(string) string
	artifacts string
	// coverImages are the images.json files of the -cover images the
	// whole-run control deploys.
	coverImages []string
	// catalog is the catalogue the controls read, whose capability profiles
	// give the whole-run control's their targets.
	catalog *capabilityprofile.Catalog

	owned []*invocation
}

// invocation is one deployment the controls brought up, the platform
// that holds its runner's identity provider, and whether a teardown that
// passed has removed it.
type invocation struct {
	run      testinfrastructure.Run
	platform *Platform
	cleaned  bool
}

// run runs the environment's controls, then tears down what they left.
func (e *environmentControls) run(ctx context.Context, cat *capabilityprofile.Catalog) error {
	err := e.controls(ctx, cat)
	cleanup := context.WithoutCancel(ctx)
	var failed []error
	for _, inv := range slices.Backward(e.owned) {
		if inv.cleaned {
			continue
		}
		if j, rerr := journal.Read(inv.run.Directory); rerr != nil || j.Owner != inv.run.Owner {
			continue
		}
		if _, derr := inv.platform.Down(cleanup, inv.run); derr != nil {
			failed = append(failed, derr)
		}
	}
	if e.tunnel != nil {
		e.tunnel.close()
	}
	if e.github != nil {
		e.github.server.close()
	}
	if e.gitlab != nil {
		e.gitlab.close()
	}
	for _, api := range e.apis {
		api.close()
	}
	if len(failed) > 0 {
		err = errors.Join(err, fmt.Errorf("%w: %s: %w", ErrControlsCleanup, e.name, errors.Join(failed...)))
	}
	return err
}

func (e *environmentControls) controls(ctx context.Context, cat *capabilityprofile.Catalog) error {
	if err := e.setUp(ctx, cat); err != nil {
		return e.fail(ControlNames[0], err)
	}
	steps := []func(context.Context) error{e.preflight, e.attached, e.foreignJournal, e.failedUp, e.resumed, e.leftBehind, e.wholeRun}
	for i, step := range steps {
		name := ControlNames[i]
		if e.Break != nil {
			e.Break(name, e.fakes)
		}
		e.line("control: " + name)
		if err := step(ctx); err != nil {
			return e.fail(name, err)
		}
		e.record.Controls = append(e.record.Controls, ControlResult{Name: name, Passed: true})
	}
	return nil
}

// fail records control and every later one as failed and returns the
// error naming it.
func (e *environmentControls) fail(control string, err error) error {
	err = fmt.Errorf("%w: %s: %s: %w", ErrControls, e.name, control, err)
	for _, name := range ControlNames[slices.Index(ControlNames, control):] {
		r := ControlResult{Name: name, Error: "not run: " + control + " failed"}
		if name == control {
			r.Error = err.Error()
		}
		e.record.Controls = append(e.record.Controls, r)
	}
	return err
}

func (e *environmentControls) line(message string) {
	if e.Progress != nil {
		e.Progress.Line(e.name+" controls", message)
	}
}

// The GitHub App settings the controls run with. The organization
// and the token reach the GitHub API stand-in alone.
const (
	controlsOrganization = "infraweave-lab-controls"
	controlsAppID        = "1"
	controlsParkedURL    = "https://parked.zone.example.test/hooks/github"
	// controlsGitLabGroup and controlsGitLabToken are the gitlab.com group
	// and token the gitlab-token prerequisite reads from the GitLab stand-in.
	controlsGitLabGroup = "infraweave-lab-controls"
	controlsGitLabToken = "controls-gitlab-token" //nolint:gosec // the stand-in's own value
	controlsZone        = "zone.example.test"
	// controlsServerImage is the server image the fixture hosting root
	// records; nothing pulls it.
	controlsServerImage = "ghcr.io/weaveplatform/infraweave-server@sha256:" +
		"0000000000000000000000000000000000000000000000000000000000000000"
	// The images the whole-run control's images.json files name: the
	// worker image and the -cover builds, which it deploys in place of the
	// release's. Nothing pulls them.
	controlsWorkerImage      = "ghcr.io/weaveplatform/infraweave-worker@sha256:" + "1111111111111111111111111111111111111111111111111111111111111111"
	controlsServerCoverImage = "ghcr.io/weaveplatform/infraweave@sha256:" + "6666666666666666666666666666666666666666666666666666666666666666"
	controlsWorkerCoverImage = "ghcr.io/weaveplatform/infraweave-worker@sha256:" + "7777777777777777777777777777777777777777777777777777777777777777"
)

// setUp makes the environment's directory, its fake cloud and providers,
// its run-state store and the stand-ins.
func (e *environmentControls) setUp(ctx context.Context, cat *capabilityprofile.Catalog) error {
	env, err := cat.Environment(e.name)
	if err != nil || env.ManagedCloudPlatform == nil {
		return fmt.Errorf("%s describes no managed cloud platform: %w", e.name, err)
	}
	e.env = fake.Environment(env)
	m := *e.env.ManagedCloudPlatform
	m.Bounds.CleanupSeconds = e.cleanupSeconds()
	e.env.ManagedCloudPlatform = &m
	e.catalog = cat
	if e.suite, err = cat.Definition(e.name, m.CapabilityProfiles[0]); err != nil {
		return fmt.Errorf("the capability profile: %w", err)
	}
	e.directory = filepath.Join(e.Directory, e.name)
	for _, d := range []string{e.directory, filepath.Join(e.directory, "clouds"), filepath.Join(e.directory, "run-state"), filepath.Join(e.directory, "inputs")} {
		if err := mkdirPrivate(d); err != nil {
			return err
		}
	}
	e.fakes = Fakes{Environment: e.name, Clouds: map[string]*fake.Cloud{}, Providers: map[string]*fake.Provider{}}
	e.registry = &provider.Registry{}
	for _, cloud := range m.WorkerPoolClouds {
		e.fakes.Clouds[cloud] = &fake.Cloud{Directory: filepath.Join(e.directory, "clouds", cloud)}
		pr := fake.New(cloud, e.fakes.Clouds[cloud])
		pr.SignIn(provider.Identifiers{fake.AccountKey: account(cloud)})
		pr.VCPUs(m.Bounds.VCPUs, 0)
		e.fakes.Providers[cloud] = pr
		e.registry.Register(pr)
	}
	e.store = runstate.Directory(filepath.Join(e.directory, "run-state"))
	if e.cert, err = newLoopbackCertificate(); err != nil {
		return err
	}
	e.tunnel = &loopbackTunnel{cert: e.cert}
	e.apis = map[string]*loopbackServer{}
	for _, cloud := range m.WorkerPoolClouds {
		if e.apis[cloud], err = serveClusterAPI(ctx, e.cert); err != nil {
			return err
		}
	}
	if e.github, err = newGitHubStandIn(ctx, controlsParkedURL, e.fakes.Clouds[e.name]); err != nil {
		return err
	}
	if e.gitlab, err = serveLoopback(ctx, gitLabStandIn(controlsGitLabGroup, controlsGitLabToken), nil); err != nil {
		return err
	}
	key, err := appKey()
	if err != nil {
		return err
	}
	derived, err := githubapp.DeriveAppKey(controlsAppID, key)
	if err != nil {
		return fmt.Errorf("%w: the App key: %w", errStandIn, err)
	}
	vars := map[string]string{
		github.EnvOrganization: controlsOrganization, github.EnvAdminToken: "controls-admin-token",
		githubapp.EnvAppID: controlsAppID, githubapp.EnvAppKey: string(key),
		githubapp.EnvReady: derived.Readiness, githubapp.EnvParkedURL: controlsParkedURL,
		EnvGitLabGroup: controlsGitLabGroup, EnvGitLabToken: controlsGitLabToken,
	}
	e.getenv = func(name string) string { return vars[name] }
	e.onboarder = &controlsOnboarder{}
	e.artifacts = filepath.Join(e.directory, "inputs", "worker-artifacts.json")
	if err := journal.WriteJSON(e.artifacts, controlsArtifacts); err != nil {
		return err //nolint:wrapcheck // journal names the file
	}
	e.coverImages = nil
	for name, images := range map[string]map[string]string{
		"server-images.json": {image.TargetServer: controlsServerImage, image.TargetServerCover: controlsServerCoverImage},
		"worker-images.json": {image.TargetWorker: controlsWorkerImage, image.TargetWorkerCover: controlsWorkerCoverImage},
	} {
		file := filepath.Join(e.directory, "inputs", name)
		if err := (image.Images{Schema: image.ImagesSchema, Images: images}).Write(file); err != nil {
			return err //nolint:wrapcheck // image names the file
		}
		e.coverImages = append(e.coverImages, file)
	}
	slices.Sort(e.coverImages)
	return nil
}

// account is the fake account of cloud.
func account(cloud string) string { return "fake-" + cloud }

// controlsProjectNumber is the federation project number of the fake gcp
// cloud, which names the audience its relying parties expect of another
// cloud's launchers.
const controlsProjectNumber = "000000000000"

// controlsIdentities are each fake cloud's server and launcher keys in the
// shape the server-cloud-trust and launcher-cloud-identity prerequisites
// check. They name no account: 123456789012 and the zero GUIDs are the
// clouds' documentation placeholders, and the fake clouds trust whatever
// principal a relying party names.
var controlsIdentities = map[string]map[string]any{
	provider.CloudAWS: {
		"serverIdentity": map[string]any{"roleName": "iw-workers-server", "roleArn": "arn:aws:iam::123456789012:role/infraweave-workers/iw-workers-server"},
		"serverTrust": map[string]any{
			"roleArns": map[string]any{
				"azure": "arn:aws:iam::123456789012:role/infraweave-azure/infraweave-azure-server",
				"gcp":   "arn:aws:iam::123456789012:role/infraweave-gcp/infraweave-gcp-server",
			},
			"webIdentityIssuer": "https://00000000-0000.tokens.sts.global.api.aws",
		},
		"launcherIdentity": map[string]any{
			"roleName": "iw-workers-launcher", "roleArn": "arn:aws:iam::123456789012:role/infraweave-launcher/iw-workers-launcher",
			"hostRoleArns": map[string]any{
				"azure": "arn:aws:iam::123456789012:role/infraweave-azure/infraweave-azure-launcher",
				"gcp":   "arn:aws:iam::123456789012:role/infraweave-gcp/infraweave-gcp-launcher",
			},
		},
	},
	provider.CloudAzure: {
		"serverIdentity": map[string]any{
			"id":          "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/infraweave-controls/providers/Microsoft.ManagedIdentity/userAssignedIdentities/infraweave-server",
			"clientId":    "00000000-0000-0000-0000-000000000001",
			"principalId": "00000000-0000-0000-0000-000000000002",
		},
		"serverTrust": map[string]any{
			"tenantId": "00000000-0000-0000-0000-000000000003", "operatorApplicationClientId": "00000000-0000-0000-0000-000000000004",
		},
		"launcherIdentity": map[string]any{
			"id":          "/subscriptions/00000000-0000-0000-0000-000000000000/resourceGroups/infraweave-controls/providers/Microsoft.ManagedIdentity/userAssignedIdentities/infraweave-launcher",
			"clientId":    "00000000-0000-0000-0000-000000000005",
			"principalId": "00000000-0000-0000-0000-000000000006",
		},
	},
	provider.CloudGCP: {
		"serverIdentity": map[string]any{"serviceAccount": "infraweave-server@fake-controls-project.iam.gserviceaccount.com"},
		"serverTrust": map[string]any{
			"project":                    "fake-controls-project",
			"integrationProject":         "fake-controls-integrations",
			"installationServiceAccount": "infraweave-installation@fake-controls-project.iam.gserviceaccount.com",
			"serverProviders": map[string]any{
				"aws":   "projects/000000000000/locations/global/workloadIdentityPools/infraweave-servers/providers/aws-server",
				"azure": "projects/000000000000/locations/global/workloadIdentityPools/infraweave-servers/providers/azure-server",
			},
		},
		"launcherIdentity": map[string]any{
			"serviceAccount": "infraweave-launcher@fake-controls-project.iam.gserviceaccount.com", "uniqueId": "100000000000000000002",
		},
	},
}

// controlsArtifacts is a worker-artifacts.json of schema 1 whose images
// and chart the fixture pool deployment root records; nothing pulls them.
var controlsArtifacts = map[string]any{
	"schema": 1, "kind": "worker-artifacts", "version": "0.0.0-controls",
	"revision":         "0000000000000000000000000000000000000000",
	"controller_image": "ghcr.io/weaveplatform/infraweave-worker-controller@sha256:" + strings.Repeat("1", 64),
	"bootstrap_image":  "ghcr.io/weaveplatform/infraweave-worker-bootstrap@sha256:" + strings.Repeat("2", 64),
	"runner_images":    map[string]string{"terraform": "ghcr.io/weaveplatform/infraweave-runner-terraform@sha256:" + strings.Repeat("3", 64)},
	"chart": map[string]string{
		"source": "oci://ghcr.io/weaveplatform/charts/infraweave-workers", "version": "0.0.0-controls",
		"digest": "sha256:" + strings.Repeat("4", 64), "sha256": "sha256:" + strings.Repeat("5", 64),
	},
}

// deployment returns a new deployment of the environment in the
// directory name, with each worker pool cloud's inputs written for its
// owner, failing the cluster of each cloud in failing.
func (e *environmentControls) deployment(name string, failing ...string) (*invocation, error) {
	directory := filepath.Join(e.directory, name)
	if err := mkdirPrivate(directory); err != nil {
		return nil, err
	}
	owner := journal.NewOwner()
	inputsDirectory := filepath.Join(e.directory, "inputs", name)
	if err := mkdirPrivate(inputsDirectory); err != nil {
		return nil, err
	}
	var files []string
	clusterName := ClusterNamePrefix + journal.ShortID(owner)
	for _, cloud := range e.env.ManagedCloudPlatform.WorkerPoolClouds {
		pr := e.fakes.Providers[cloud]
		ids := provider.Identifiers{fake.AccountKey: account(cloud)}
		cluster := map[string]any{
			"cluster": map[string]any{"mode": "create"}, "cluster_id": pr.ClusterID(ids, clusterName), "name": clusterName,
			"endpoint": e.apis[cloud].URL, "ca_certificate": string(e.cert.pem),
		}
		if slices.Contains(failing, cloud) {
			cluster["fail"] = true
		}
		// aws attaches two pools, as the cross-cloud gherkin feature scenarios
		// ask, so the grant is the pools' slots and not one a cloud.
		//nolint:gosec // credentials_ref names a Secret; it holds no credential
		pools := []any{map[string]any{"resource_name": "stable", "mode": "Managed", "capacity": 1, "credentials_ref": "stable-credentials"}}
		if cloud == "aws" {
			pools = append(pools, map[string]any{"resource_name": "second", "mode": "Managed", "capacity": 1, "credentials_ref": "second-credentials"})
		}
		identifiers := map[string]string{fake.AccountKey: account(cloud)}
		if cloud == provider.CloudGCP {
			identifiers[provider.GCPFederationProjectNumberKey] = controlsProjectNumber
		}
		v := map[string]any{
			"cloud":   identifiers,
			"cluster": cluster,
			"deployment": map[string]any{
				"cluster":                    map[string]any{"mode": "create"},
				"namespace":                  map[string]any{"name": "iw-workers", "setup_owned": true},
				"management_credentials_ref": map[string]any{"name": "management", "id_key": "id", "secret_key": "secret"},
				//nolint:gosec // credentials_ref names a Secret; it holds no credential
				"pools": pools,
			},
			"setup": map[string]any{},
		}
		if cloud == e.name {
			v["hosting"] = map[string]any{"zone_name": controlsZone, "provider_name": cloud}
		}
		maps.Copy(v, controlsIdentities[cloud])
		file := filepath.Join(inputsDirectory, cloud+".json")
		if err := journal.WriteJSON(file, v); err != nil {
			return nil, err //nolint:wrapcheck // journal names the file
		}
		files = append(files, cloud+"="+file)
	}
	return &invocation{
		run: testinfrastructure.Run{
			Suite: e.suite, Platform: capabilityprofile.InfrastructureManagedCloudPlatform,
			Directory: directory, Owner: owner, Progress: e.Progress,
		},
		platform: e.platform(files),
	}, nil
}

// platform is a Platform of the environment on the fakes and stand-ins,
// with cloudInputs.
func (e *environmentControls) platform(cloudInputs []string) *Platform {
	p := New(Settings{
		CloudInputs: cloudInputs, WorkerArtifacts: e.artifacts, ServerImage: controlsServerImage,
		Terraform: e.Terraform, Docker: e.Docker,
	}, e.registry, e.Root)
	p.Commands = e.Commands
	p.secrets = e.secrets
	p.Environment = func(string) (capabilityprofile.Environment, error) { return e.env, nil }
	p.Tunnel, p.Reached, p.Client = e.tunnel, reachedOnLoopback(e.cert.client()), e.cert.client()
	p.Resolver = staticResolver{}
	p.Store = func(context.Context) (StateProbe, error) { return e.store, nil }
	p.RunState = e.store
	p.Getenv = e.getenv
	p.Prerequisites = map[string]Prerequisite{
		capabilityprofile.PrerequisiteGitHubApp: GitHubApp{Hooks: func(appID string, privateKey []byte) (githubapp.AppHooks, error) {
			return githubapp.NewAppHooksAt(appID, privateKey, e.github.server.URL+"/") //nolint:wrapcheck // the prerequisite names the client
		}},
		capabilityprofile.PrerequisiteServerCloudTrust:      ServerCloudTrust{},
		capabilityprofile.PrerequisiteGitLabToken:           GitLabToken{API: e.gitlab.URL},
		capabilityprofile.PrerequisiteLauncherCloudIdentity: LauncherCloudIdentity{},
	}
	p.Onboarder = e.onboarder
	p.Kube = &kubeStandIn{}
	p.VersionControlProviders = vcsStandIn{}
	p.Externals = []External{githubRepository{getenv: e.getenv, client: e.cert.client(), api: e.github.server.URL}}
	p.AppHooks = func(appID string, privateKey []byte) (githubapp.AppHooks, error) {
		return githubapp.NewAppHooksAt(appID, privateKey, e.github.server.URL+"/") //nolint:wrapcheck // the teardown names the client
	}
	return p
}

// first is the environment's first deployment, which the controls bring
// up, attach, refuse, resume and tear down.
func (e *environmentControls) first() *invocation { return e.owned[0] }

// preflight requires the first deployment's preflight to pass, naming
// every worker pool cloud and the App as ok, and a preflight with the
// App's webhook leased to fail naming the App and provision nothing.
func (e *environmentControls) preflight(ctx context.Context) error {
	inv, err := e.deployment("a")
	if err != nil {
		return err
	}
	if _, err := inv.platform.Preflight(ctx, inv.run); err != nil {
		return err //nolint:wrapcheck // Preflight states its problems
	}
	var rv Review
	if err := journal.ReadJSON(filepath.Join(inv.run.Directory, ReviewFile), &rv); err != nil {
		return err //nolint:wrapcheck // journal names the file
	}
	for _, cloud := range e.env.ManagedCloudPlatform.WorkerPoolClouds {
		c := rv.Clouds[cloud]
		if c.Roots != OK || c.Inputs != OK || c.Credentials != OK || c.Quota != OK || c.Cluster != OK {
			return fmt.Errorf("%w: review.json does not name %s ok: %+v", errUnmet, cloud, c)
		}
	}
	if got := rv.Prerequisites[capabilityprofile.PrerequisiteGitHubApp]; got != OK {
		return fmt.Errorf("%w: review.json names the %s prerequisite %q, not ok", errUnmet, capabilityprofile.PrerequisiteGitHubApp, got)
	}
	e.owned = append(e.owned, inv)

	leased, err := e.deployment("leased")
	if err != nil {
		return err
	}
	e.github.leased.Store(true)
	defer e.github.leased.Store(false)
	before, err := e.fakes.records()
	if err != nil {
		return err //nolint:wrapcheck // the fake cloud names its directory
	}
	if _, err := leased.platform.Preflight(ctx, leased.run); !errors.Is(err, ErrPreflight) {
		return fmt.Errorf("the preflight of a leased App did not fail: %w", err)
	}
	if err := journal.ReadJSON(filepath.Join(leased.run.Directory, ReviewFile), &rv); err != nil {
		return err //nolint:wrapcheck // journal names the file
	}
	if got := rv.Prerequisites[capabilityprofile.PrerequisiteGitHubApp]; !strings.Contains(got, app) || !strings.Contains(got, "leased") {
		return fmt.Errorf("%w: the leased App's preflight names its prerequisite %q, not the leased App", errUnmet, got)
	}
	after, err := e.fakes.records()
	if err != nil {
		return err //nolint:wrapcheck // the fake cloud names its directory
	}
	_, stored, err := e.store.Get(ctx, runstate.JournalKey(leased.run.Owner))
	if err != nil {
		return err //nolint:wrapcheck // the store names its directory
	}
	if _, err := os.Stat(filepath.Join(leased.run.Directory, journal.File)); !errors.Is(err, os.ErrNotExist) || stored || len(after) != len(before) {
		return fmt.Errorf("%w: the leased App's preflight provisioned something", errUnmet)
	}
	return nil
}

// attached requires the first deployment's Up and Attach to pass, its
// manifest to read back with the private-workers grant onboarding
// recorded, and its journal to be in the store.
func (e *environmentControls) attached(ctx context.Context) error {
	inv := e.first()
	j, err := inv.platform.Up(ctx, inv.run)
	if err != nil {
		return err //nolint:wrapcheck // Up names its stage
	}
	m, err := inv.platform.Attach(ctx, inv.run, j)
	if err != nil {
		return err //nolint:wrapcheck // Attach names the manifest's problem
	}
	file := filepath.Join(inv.run.Directory, acceptancerun.ManifestFile)
	if err := deployment.Write(file, &m); err != nil {
		return err //nolint:wrapcheck // the manifest names its problem
	}
	if _, err := deployment.Read(file); err != nil {
		return err //nolint:wrapcheck // the manifest names its problem
	}
	granted := 0
	for _, h := range m.Workers {
		granted += h.Capacity
	}
	if granted == 0 || m.Platform.PrivateWorkers != granted {
		return fmt.Errorf("%w: the manifest's private-workers grant is %d, not the attached pools' capacity, %d",
			errUnmet, m.Platform.PrivateWorkers, granted)
	}
	var onboarded onboard.Evidence
	if err := journal.ReadJSON(filepath.Join(inv.run.Directory, evidence.Directory, onboard.EvidenceFile), &onboarded); err != nil {
		return err //nolint:wrapcheck // journal names the file
	}
	if len(onboarded.Entitlements) != 3 || onboarded.Entitlements[0].Limit != onboard.PrivateWorkersLimit ||
		onboarded.Entitlements[0].Granted != granted {
		return fmt.Errorf("%w: the onboarding evidence records no private-workers grant: %+v", errUnmet, onboarded.Entitlements)
	}
	raw, found, err := e.store.Get(ctx, runstate.JournalKey(inv.run.Owner))
	var stored journal.Deployment
	if err != nil || !found || json.Unmarshal(raw, &stored) != nil || stored.Owner != inv.run.Owner {
		return fmt.Errorf("the run-state store holds no journal of %s: %w", inv.run.Owner, err)
	}
	return nil
}

// foreignJournal requires a teardown of the first deployment, its
// journal naming another owner, to be refused for the owner its states
// name, with every resource still in the cloud and no run state for the
// other owner. The journal is restored whatever the outcome.
func (e *environmentControls) foreignJournal(ctx context.Context) (err error) {
	inv := e.first()
	file := filepath.Join(inv.run.Directory, journal.File)
	original, err := os.ReadFile(file) //nolint:gosec // the deployment's own journal
	if err != nil {
		return fmt.Errorf("read the journal: %w", err)
	}
	defer func() {
		if werr := evidence.WritePrivate(file, original); werr != nil {
			err = errors.Join(err, fmt.Errorf("restore the journal: %w", werr))
		}
	}()
	d, err := journal.Read(inv.run.Directory)
	if err != nil {
		return err //nolint:wrapcheck // journal names the file
	}
	foreign := journal.NewOwner()
	d.Owner = foreign
	if err := journal.Write(inv.run.Directory, d); err != nil {
		return err //nolint:wrapcheck // journal names the file
	}
	before, err := e.fakes.records()
	if err != nil {
		return err //nolint:wrapcheck // the fake cloud names its directory
	}
	_, err = inv.platform.Down(ctx, testinfrastructure.Run{Directory: inv.run.Directory, Progress: e.Progress})
	switch {
	case err == nil:
		return fmt.Errorf("%w: a journal naming another owner was torn down", errUnmet)
	case !errors.Is(err, terraform.ErrOwner):
		return fmt.Errorf("the teardown failed otherwise than by refusing the state's owner: %w", err)
	}
	after, err := e.fakes.records()
	if err != nil {
		return err //nolint:wrapcheck // the fake cloud names its directory
	}
	if len(after) != len(before) || len(before) == 0 {
		return fmt.Errorf("%w: the refused teardown changed the cloud: %d resources before, %d after", errUnmet, len(before), len(after))
	}
	if _, found, _ := e.store.Get(ctx, runstate.JournalKey(foreign)); found {
		return fmt.Errorf("%w: the refused teardown gave the other owner a run state", errUnmet)
	}
	return nil
}

// failedUp requires a second deployment, whose last worker pool cloud's
// cluster root fails, to fail Up, and its teardown to leave nothing of it
// on any cloud.
func (e *environmentControls) failedUp(ctx context.Context) error {
	clouds := e.env.ManagedCloudPlatform.WorkerPoolClouds
	inv, err := e.deployment("b", clouds[len(clouds)-1])
	if err != nil {
		return err
	}
	if _, err := inv.platform.Preflight(ctx, inv.run); err != nil {
		return err //nolint:wrapcheck // Preflight states its problems
	}
	j, err := inv.platform.Up(ctx, inv.run)
	if j.Owner == inv.run.Owner {
		e.owned = append(e.owned, inv)
	}
	if err == nil {
		return fmt.Errorf("%w: up of a deployment whose cluster root fails passed", errUnmet)
	}
	if j.Owner != inv.run.Owner {
		return fmt.Errorf("the failed up returned no journal of its owner: %w", err)
	}
	if _, err := inv.platform.Down(ctx, inv.run); err != nil {
		return fmt.Errorf("the failed up's teardown: %w", err)
	}
	inv.cleaned = true
	return e.absent(inv.run.Owner)
}

// absent fails naming every resource the fake cloud holds under owner's
// label.
func (e *environmentControls) absent(owner string) error {
	records, err := e.fakes.records()
	if err != nil {
		return err //nolint:wrapcheck // the fake cloud names its directory
	}
	var left []string
	for _, r := range records {
		if r.Labels[fake.OwnerLabel] == owner {
			left = append(left, r.Kind+" "+r.ID)
		}
	}
	if len(left) > 0 {
		return fmt.Errorf("%w: the cloud still holds %s", errUnmet, strings.Join(left, ", "))
	}
	return nil
}

// resumed requires a new Platform, given only the first deployment's
// owner and the store, to rebuild the run into an empty directory and
// tear it down with offboarding skipped, every cloud's readback empty and
// the run's state gone; then it removes the first deployment's runner
// services, which run on the runner and so are no run state.
func (e *environmentControls) resumed(ctx context.Context) error {
	first := e.first()
	inv := &invocation{
		run: testinfrastructure.Run{
			Suite: e.suite, Platform: capabilityprofile.InfrastructureManagedCloudPlatform,
			Directory: filepath.Join(e.directory, "resumed"), Owner: first.run.Owner, Progress: e.Progress,
		},
		platform: e.platform(nil),
	}
	if _, err := runstate.Resume(ctx, e.store, first.run.Owner, inv.run.Directory); err != nil {
		return err //nolint:wrapcheck // Resume names the store's problem
	}
	c, err := inv.platform.DownWith(ctx, inv.run, DownOptions{Resumed: true})
	if err != nil {
		return fmt.Errorf("the resumed teardown: %w", err)
	}
	first.cleaned = true
	if c.Platform == nil || c.Platform.Offboarding != SkippedResumed {
		return fmt.Errorf("%w: the resumed teardown's offboarding is not %s", errUnmet, SkippedResumed)
	}
	for _, cloud := range e.env.ManagedCloudPlatform.WorkerPoolClouds {
		var cc CloudCleanup
		if err := json.Unmarshal(c.Clouds[cloud], &cc); err != nil || cc.Readback == nil || !cc.Readback.Passed {
			return fmt.Errorf("%w: the resumed teardown read %s back as not empty", errUnmet, cloud)
		}
	}
	owners, err := e.store.Owners(ctx)
	if err != nil || slices.Contains(owners, first.run.Owner) {
		return fmt.Errorf("the run state of %s remains: %w", first.run.Owner, err)
	}
	if err := e.absent(first.run.Owner); err != nil {
		return err
	}
	return first.platform.removeRunner(ctx, first.run)
}

// leftBehind requires a resource put back into the fake cloud under the
// first deployment's owner's label, after its teardown, to fail a further
// teardown that names it; the resource is then removed and the teardown
// repeated, which passes. The teardown's bound is shortened to
// leftBehindSeconds, since its readback waits the bound out.
func (e *environmentControls) leftBehind(ctx context.Context) (err error) {
	first := e.first()
	directory := filepath.Join(e.directory, "resumed")
	d, err := journal.Read(directory)
	if err != nil {
		return err //nolint:wrapcheck // journal names the file
	}
	d.CleanupSeconds = e.leftBehindSeconds()
	if err := journal.Write(directory, d); err != nil {
		return err //nolint:wrapcheck // journal names the file
	}
	cloud := e.env.ManagedCloudPlatform.WorkerPoolClouds[0]
	var cluster clusterRecord
	if err := json.Unmarshal(d.Clouds[cloud].Cluster, &cluster); err != nil || cluster.ID == "" {
		return fmt.Errorf("%w: the journal records no %s cluster", errUnmet, cloud)
	}
	planted := fake.Record{
		Kind: fake.KindCluster, ID: cluster.ID, Scope: "region", State: fake.ClusterReadyState,
		Labels: map[string]string{fake.OwnerLabel: first.run.Owner},
	}
	if err := e.fakes.Clouds[cloud].Put(planted); err != nil {
		return err //nolint:wrapcheck // the fake cloud names its directory
	}
	defer func() {
		if rerr := e.fakes.Clouds[cloud].Remove(planted.Kind, planted.ID); rerr != nil {
			err = errors.Join(err, rerr)
		}
	}()
	p := e.platform(nil)
	run := testinfrastructure.Run{Directory: directory, Owner: first.run.Owner, Progress: e.Progress}
	c, err := p.Down(ctx, run)
	if err == nil {
		return fmt.Errorf("%w: a teardown with a resource left under the owner's label passed", errUnmet)
	}
	var cc CloudCleanup
	if json.Unmarshal(c.Clouds[cloud], &cc) != nil || cc.Readback == nil || !slices.ContainsFunc(cc.Readback.Inventory, func(i InventoryOutcome) bool {
		return i.ID == cluster.ID && i.Outcome == Present
	}) {
		return fmt.Errorf("the failed teardown does not name %s %s present: %w", planted.Kind, planted.ID, err)
	}
	if err := e.fakes.Clouds[cloud].Remove(planted.Kind, planted.ID); err != nil {
		return err //nolint:wrapcheck // the fake cloud names its directory
	}
	if _, err := p.Down(ctx, run); err != nil {
		return fmt.Errorf("the teardown after the resource was removed: %w", err)
	}
	return nil
}

// removeRunner stops the identity provider this process started for r
// and removes r's runner services, as a teardown's last step does.
func (p *Platform) removeRunner(ctx context.Context, r testinfrastructure.Run) error {
	var errs []error
	if idp := p.takeIdentityProvider(r.Owner); idp != nil {
		errs = append(errs, idp.Stop(context.WithoutCancel(ctx)))
	}
	directory := filepath.Join(r.Directory, ServicesDirectory)
	if _, err := os.Stat(filepath.Join(directory, journal.File)); err == nil {
		_, err := p.services().Down(ctx, testinfrastructure.Run{
			Suite: r.Suite, Platform: r.Platform, Directory: directory, Owner: r.Owner, Progress: r.Progress,
		})
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// vcsStandIn admits every version control provider and runs each against
// nothing: the controls prove the deployment the providers run against,
// and hostedvcsproviders' tests prove the providers' runs.
type vcsStandIn struct{}

func (vcsStandIn) Admit(string, string, func(string) string) error { return nil }

func (vcsStandIn) Environment(string, func(string) string) (map[string]string, error) {
	return map[string]string{}, nil
}

func (vcsStandIn) Secrets(string, func(string) string) []string { return nil }

func (vcsStandIn) Run(context.Context, acceptancerun.Lab, acceptancerun.Options, string, *deployment.Manifest, hostedvcsproviders.Stage) (journal.Result, error) {
	return journal.Result{Passed: true}, nil
}
