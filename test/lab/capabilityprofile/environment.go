package capabilityprofile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
)

// EnvironmentFile is a cloud hosting environment's own file, beside its
// capability profile files: what every capability profile on the hosting
// environment's one deployment shares.
const EnvironmentFile = "environment.yaml"

// ErrUnknownEnvironment is returned for a hosting environment without an
// environment.yaml.
var ErrUnknownEnvironment = errors.New("unknown hosting environment file")

// Environment is one hosting environment's environment.yaml.
type Environment struct {
	// Name is the file's directory, the hosting environment.
	Name string `yaml:"-"`
	// ManagedCloudPlatform is the deployment the hosting environment's
	// managed cloud platform profiles run on.
	ManagedCloudPlatform *ManagedCloudPlatform `yaml:"managedCloudPlatform,omitempty"`
	// Digest is the SHA-256 of the file's bytes.
	Digest string `yaml:"-"`
}

// ManagedCloudPlatform is the one infraweave deployment of a cloud hosting
// environment and a worker cluster on each worker pool cloud, shared by
// every capability profile it lists.
type ManagedCloudPlatform struct {
	// Roots are the Terraform roots in the order a run applies them.
	Roots []Root `yaml:"roots"`
	// WorkerPoolClouds are the clouds whose worker pools attach to the
	// deployment, in the order a run provisions them.
	WorkerPoolClouds []string `yaml:"workerPoolClouds"`
	// Bounds cap what a reviewer approves before billable provisioning.
	Bounds Bounds `yaml:"bounds"`
	// CapabilityProfiles are the managed cloud platform profiles of the
	// directory that run on the deployment.
	CapabilityProfiles []string `yaml:"capabilityProfiles"`
	// Prerequisites are what a run needs outside the clouds before it
	// starts.
	Prerequisites []Prerequisite `yaml:"prerequisites"`
}

// Prerequisite is something outside the clouds a run needs before it
// starts. With no capability profiles it applies to every run.
type Prerequisite struct {
	Name               string   `yaml:"name"`
	CapabilityProfiles []string `yaml:"capabilityProfiles,omitempty"`
}

// The prerequisites an environment.yaml may name. Neither names an App or
// a secret: which App github-app is comes from the credentials the run is
// given for its hosting environment.
const (
	// PrerequisiteGitHubApp is the hosting environment's lab GitHub App,
	// through which every cloud run clones its source repository.
	PrerequisiteGitHubApp = "github-app"
	// PrerequisiteGitLabToken is the token of the hosted GitLab group.
	PrerequisiteGitLabToken = "gitlab-token"
	// PrerequisiteServerCloudTrust is the hosting environment's stable
	// server identity and the trust the other two clouds give it, which
	// the three clouds' inputs name.
	PrerequisiteServerCloudTrust = "server-cloud-trust"
	// PrerequisiteLauncherCloudIdentity is the stable identity each worker
	// pool cloud's launchers run as, which the three clouds' inputs name.
	PrerequisiteLauncherCloudIdentity = "launcher-cloud-identity"
)

// Prerequisites are the names a prerequisite may take.
var Prerequisites = []string{PrerequisiteGitHubApp, PrerequisiteGitLabToken, PrerequisiteServerCloudTrust, PrerequisiteLauncherCloudIdentity}

// RootRole is what a Terraform root provisions.
type RootRole string

const (
	// RootRunnerServices are the services on the runner's Docker that a
	// cloud run reaches through its tunnel, Dex among them.
	RootRunnerServices RootRole = "runner-services"
	// RootHostingDeployment is the infraweave deployment in the hosting
	// environment's cloud.
	RootHostingDeployment RootRole = "hosting-deployment"
	// RootRunSources is the private repository in the test GitHub
	// organization that the run's scenarios push their source files to,
	// which the hosting deployment clones through the hosting
	// environment's test GitHub App.
	RootRunSources RootRole = "run-sources"
	// RootWorkerCluster is a worker pool cloud's Kubernetes cluster.
	RootWorkerCluster RootRole = "worker-cluster"
	// RootWorkerPoolDeployment is the worker installation and pools on a
	// worker pool cloud's cluster.
	RootWorkerPoolDeployment RootRole = "worker-pool-deployment"
	// RootCredentialFederation is the relying parties a run deploys into
	// one cloud: what the platform's credential issuing paths are proven
	// against there. A run applies it only for the cloud-credential-federation
	// capability profile, after its worker pools attach.
	RootCredentialFederation RootRole = "credential-federation"
	// RootVersionControlProvider is one version control provider's
	// repositories for the run, the root the hosted-vcs-providers run
	// applies for that provider. A run applies it only for the
	// vcs-provider-integration capability profile, and only for the
	// version control providers it selects.
	RootVersionControlProvider RootRole = "version-control-provider"
)

// RootRoles are the roles a root may take.
var RootRoles = []RootRole{
	RootRunnerServices, RootHostingDeployment, RootRunSources, RootWorkerCluster, RootWorkerPoolDeployment, RootCredentialFederation,
	RootVersionControlProvider,
}

// LocalBackend reports whether a root of the role keeps its state on the
// local backend in its stage's directory whatever run-state store the run
// has, which keeps a copy: a version-control-provider root declares the
// local backend, because the gherkin feature scenarios apply it again from
// the stage's data directory to set and remove repository hooks.
func (r RootRole) LocalBackend() bool { return r == RootVersionControlProvider }

// Root is one Terraform root of a managed cloud platform.
type Root struct {
	Role RootRole `yaml:"role"`
	// Path is the root's directory, relative to the repository.
	Path string `yaml:"path"`
	// WorkerPoolCloud is the cloud a worker-cluster or
	// worker-pool-deployment root provisions; the other roles have none.
	WorkerPoolCloud string `yaml:"workerPoolCloud,omitempty"`
	// RunDeploysIntoCloud is the cloud a credential-federation root's
	// relying parties live in; the other roles have none.
	RunDeploysIntoCloud string `yaml:"runDeploysIntoCloud,omitempty"`
	// VersionControlProvider is the provider a version-control-provider
	// root's repositories live on, as its @version-control-provider: tag's
	// suffix names it; the other roles have none.
	VersionControlProvider string `yaml:"versionControlProvider,omitempty"`
}

// Cloud is the target the root belongs to, which its stage is journalled
// under: its worker pool cloud, its run deploys into cloud, its version
// control provider, or empty for a root of the hosting environment alone.
func (r Root) Cloud() string {
	switch {
	case r.WorkerPoolCloud != "":
		return r.WorkerPoolCloud
	case r.RunDeploysIntoCloud != "":
		return r.RunDeploysIntoCloud
	}
	return r.VersionControlProvider
}

// perCloud reports whether a root of role provisions one worker pool cloud.
func (r RootRole) perCloud() bool { return r == RootWorkerCluster || r == RootWorkerPoolDeployment }

// Root returns the root of role, and for a role of one cloud, a worker
// pool cloud or a run deploys into cloud, that cloud's.
func (m ManagedCloudPlatform) Root(role RootRole, cloud string) (Root, bool) {
	i := slices.IndexFunc(m.Roots, func(r Root) bool { return r.Role == role && r.Cloud() == cloud })
	if i < 0 {
		return Root{}, false
	}
	return m.Roots[i], true
}

// Paths are the roots' paths in the order a run applies them.
func (m ManagedCloudPlatform) Paths() []string {
	out := make([]string, 0, len(m.Roots))
	for _, r := range m.Roots {
		out = append(out, r.Path)
	}
	return out
}

// Required returns the names of the prerequisites a run of the selected
// capability profiles needs, in the order the file lists them: each that
// applies to every run or to one of selected. No selection runs every
// listed capability profile, so it needs every prerequisite.
func (m ManagedCloudPlatform) Required(selected []string) []string {
	var out []string
	for _, p := range m.Prerequisites {
		if len(selected) == 0 || len(p.CapabilityProfiles) == 0 ||
			slices.ContainsFunc(p.CapabilityProfiles, func(n string) bool { return slices.Contains(selected, n) }) {
			out = append(out, p.Name)
		}
	}
	return out
}

// Environment returns the environment.yaml of the hosting environment
// name.
func (c *Catalog) Environment(name string) (Environment, error) {
	i := slices.IndexFunc(c.environments, func(e Environment) bool { return e.Name == name })
	if i < 0 {
		return Environment{}, fmt.Errorf("%w %q", ErrUnknownEnvironment, name)
	}
	return c.environments[i], nil
}

// parseEnvironment decodes and validates the environment.yaml of the
// hosting environment dir, holding raw, against the capability profile
// files of its directory.
func parseEnvironment(dir string, raw []byte, definitions []Definition) (Environment, error) {
	file := path.Join(dir, EnvironmentFile)
	e := Environment{Name: dir}
	if !slices.Contains(WorkerPoolClouds, dir) {
		return e, fmt.Errorf("%s: %w: a cloud hosting environment, one of %v, has an %s; %s has none",
			file, ErrInvalidDefinition, WorkerPoolClouds, EnvironmentFile, dir)
	}
	if err := decodeStrict(raw, &e); err != nil {
		return e, fmt.Errorf("%s: %w", file, err)
	}
	e.Name = dir
	sum := sha256.Sum256(raw)
	e.Digest = hex.EncodeToString(sum[:])
	if m := e.ManagedCloudPlatform; m != nil {
		if err := m.validate(definitions); err != nil {
			return e, fmt.Errorf("%s: managedCloudPlatform.%w", file, err)
		}
	}
	return e, nil
}

// validate holds the managed cloud platform to its schema; each error
// begins with the key it names, below managedCloudPlatform.
func (m *ManagedCloudPlatform) validate(definitions []Definition) error {
	if !slices.Equal(m.WorkerPoolClouds, WorkerPoolClouds) {
		return fmt.Errorf("workerPoolClouds: %w: %v is not %v, in that order: every cloud's worker pools attach to the platform, whichever cloud hosts it",
			ErrInvalidDefinition, m.WorkerPoolClouds, WorkerPoolClouds)
	}
	if err := m.validateRoots(); err != nil {
		return err
	}
	for _, l := range Limits {
		if v := l.selected(&m.Bounds); v < l.Low || v > l.High {
			return fmt.Errorf("bounds.%s: %w: %d is missing or outside %d..%d", l.Bound, ErrInvalidDefinition, v, l.Low, l.High)
		}
	}
	if err := m.validateCapabilityProfiles(definitions); err != nil {
		return err
	}
	return m.validatePrerequisites()
}

// validateRoots holds the roots to runner-services, hosting-deployment,
// run-sources, then each worker pool cloud's worker-cluster before its
// worker-pool-deployment, each once, at clean repository-relative paths,
// and after them at most one credential-federation root for each cloud and
// one version-control-provider root for each provider, in any order.
// run-sources follows hosting-deployment because the run applies it once
// the deployment is ready, before any worker pool attaches; the
// credential-federation roots come last because their relying parties
// trust the attached pools' launchers.
func (m *ManagedCloudPlatform) validateRoots() error {
	want := make([]Root, 0, 3+2*len(m.WorkerPoolClouds))
	want = append(want, Root{Role: RootRunnerServices}, Root{Role: RootHostingDeployment}, Root{Role: RootRunSources})
	for _, c := range m.WorkerPoolClouds {
		want = append(want, Root{Role: RootWorkerCluster, WorkerPoolCloud: c}, Root{Role: RootWorkerPoolDeployment, WorkerPoolCloud: c})
	}
	for i, r := range m.Roots {
		if err := m.validateRoot(i, r); err != nil {
			return err
		}
	}
	for i, w := range want {
		if i >= len(m.Roots) {
			return fmt.Errorf("roots: %w: no %s root%s", ErrInvalidDefinition, w.Role, cloudSuffix(w.WorkerPoolCloud))
		}
		if r := m.Roots[i]; r.Role != w.Role || r.WorkerPoolCloud != w.WorkerPoolCloud {
			return fmt.Errorf("roots[%d]: %w: %s%s where %s%s belongs: the order is runner-services, hosting-deployment, run-sources, "+
				"then each worker pool cloud's worker-cluster before its worker-pool-deployment",
				i, ErrInvalidDefinition, r.Role, cloudSuffix(r.Cloud()), w.Role, cloudSuffix(w.WorkerPoolCloud))
		}
	}
	for i := len(want); i < len(m.Roots); i++ {
		if r := m.Roots[i]; r.Role != RootCredentialFederation && r.Role != RootVersionControlProvider {
			return fmt.Errorf("roots[%d]: %w: %s%s after the worker pool clouds' roots, where only %s and %s roots belong",
				i, ErrInvalidDefinition, r.Role, cloudSuffix(r.Cloud()), RootCredentialFederation, RootVersionControlProvider)
		}
	}
	return nil
}

// validateRoot holds the root at index i to its role: a known role, the
// worker pool cloud a per-cloud role names and no other role does, the
// run deploys into cloud a credential-federation root names and no other
// root does, the provider a version-control-provider root names and no
// other root does, a clean path listed once, and a role listed once for its
// cloud.
func (m *ManagedCloudPlatform) validateRoot(i int, r Root) error {
	key := fmt.Sprintf("roots[%d]", i)
	federation := r.Role == RootCredentialFederation
	vcs := r.Role == RootVersionControlProvider
	switch {
	case !slices.Contains(RootRoles, r.Role):
		return fmt.Errorf("%s.role: %w: %q is none of %v", key, ErrInvalidDefinition, r.Role, RootRoles)
	case r.Role.perCloud() && !slices.Contains(m.WorkerPoolClouds, r.WorkerPoolCloud):
		return fmt.Errorf("%s.workerPoolCloud: %w: a %s root names one of the worker pool clouds %v, not %q",
			key, ErrInvalidDefinition, r.Role, m.WorkerPoolClouds, r.WorkerPoolCloud)
	case !r.Role.perCloud() && r.WorkerPoolCloud != "":
		return fmt.Errorf("%s.workerPoolCloud: %w: a %s root provisions no worker pool cloud", key, ErrInvalidDefinition, r.Role)
	case federation && !slices.Contains(WorkerPoolClouds, r.RunDeploysIntoCloud):
		return fmt.Errorf("%s.runDeploysIntoCloud: %w: a %s root names one of %v, not %q",
			key, ErrInvalidDefinition, r.Role, WorkerPoolClouds, r.RunDeploysIntoCloud)
	case !federation && r.RunDeploysIntoCloud != "":
		return fmt.Errorf("%s.runDeploysIntoCloud: %w: a %s root deploys no relying parties", key, ErrInvalidDefinition, r.Role)
	case vcs && !providerName.MatchString(r.VersionControlProvider):
		return fmt.Errorf("%s.versionControlProvider: %w: a %s root names its provider as its @version-control-provider: tag's suffix, not %q",
			key, ErrInvalidDefinition, r.Role, r.VersionControlProvider)
	case !vcs && r.VersionControlProvider != "":
		return fmt.Errorf("%s.versionControlProvider: %w: a %s root holds no version control provider's repositories", key, ErrInvalidDefinition, r.Role)
	case !cleanRelative(r.Path):
		return fmt.Errorf("%s.path: %w: %q is not a clean repository-relative path", key, ErrInvalidDefinition, r.Path)
	case slices.ContainsFunc(m.Roots[:i], func(o Root) bool { return o.Path == r.Path }):
		return fmt.Errorf("%s.path: %w: %s is listed twice", key, ErrInvalidDefinition, r.Path)
	case slices.ContainsFunc(m.Roots[:i], func(o Root) bool { return o.Role == r.Role && o.Cloud() == r.Cloud() }):
		return fmt.Errorf("%s: %w: a second %s root%s", key, ErrInvalidDefinition, r.Role, cloudSuffix(r.Cloud()))
	}
	return nil
}

func cloudSuffix(cloud string) string {
	if cloud == "" {
		return ""
	}
	return " of " + cloud
}

// cleanRelative reports whether p is a clean, relative, slash-separated
// path that never leaves the repository.
func cleanRelative(p string) bool {
	return p != "" && path.Clean(p) == p && !path.IsAbs(p) && !strings.Contains(p, `\`) &&
		!slices.Contains(strings.Split(p, "/"), "..")
}

// validateCapabilityProfiles holds the list to the directory's managed
// cloud platform profiles: each once, and every one of them listed.
func (m *ManagedCloudPlatform) validateCapabilityProfiles(definitions []Definition) error {
	if len(m.CapabilityProfiles) == 0 {
		return fmt.Errorf("capabilityProfiles: %w: the deployment runs at least one capability profile", ErrInvalidDefinition)
	}
	var managed []string
	for _, d := range definitions {
		if d.ProvisionedTestInfrastructure == InfrastructureManagedCloudPlatform {
			managed = append(managed, d.Name)
		}
	}
	for i, n := range m.CapabilityProfiles {
		switch {
		case slices.Contains(m.CapabilityProfiles[:i], n):
			return fmt.Errorf("capabilityProfiles[%d]: %w: %s is listed twice", i, ErrInvalidDefinition, n)
		case !slices.Contains(managed, n):
			return fmt.Errorf("capabilityProfiles[%d]: %w: no %s.yaml beside it provisions %s",
				i, ErrInvalidDefinition, n, InfrastructureManagedCloudPlatform)
		}
	}
	for _, n := range managed {
		if !slices.Contains(m.CapabilityProfiles, n) {
			return fmt.Errorf("capabilityProfiles: %w: %s.yaml provisions %s and is not listed",
				ErrInvalidDefinition, n, InfrastructureManagedCloudPlatform)
		}
	}
	return nil
}

// validatePrerequisites holds each prerequisite to a known name, once, and
// to the listed capability profiles; github-app applies to every run, as
// every cloud run clones its source repository through the hosting
// environment's lab GitHub App.
func (m *ManagedCloudPlatform) validatePrerequisites() error {
	for i, p := range m.Prerequisites {
		key := fmt.Sprintf("prerequisites[%d]", i)
		switch {
		case !slices.Contains(Prerequisites, p.Name):
			return fmt.Errorf("%s.name: %w: %q is none of %v", key, ErrInvalidDefinition, p.Name, Prerequisites)
		case slices.ContainsFunc(m.Prerequisites[:i], func(o Prerequisite) bool { return o.Name == p.Name }):
			return fmt.Errorf("%s.name: %w: %s is listed twice", key, ErrInvalidDefinition, p.Name)
		case p.Name == PrerequisiteGitHubApp && len(p.CapabilityProfiles) > 0:
			return fmt.Errorf("%s.capabilityProfiles: %w: %s applies to every run", key, ErrInvalidDefinition, PrerequisiteGitHubApp)
		}
		for j, n := range p.CapabilityProfiles {
			if !slices.Contains(m.CapabilityProfiles, n) || slices.Contains(p.CapabilityProfiles[:j], n) {
				return fmt.Errorf("%s.capabilityProfiles[%d]: %w: %q is not a capability profile listed once of %v",
					key, j, ErrInvalidDefinition, n, m.CapabilityProfiles)
			}
		}
	}
	if !slices.ContainsFunc(m.Prerequisites, func(p Prerequisite) bool { return p.Name == PrerequisiteGitHubApp }) {
		return fmt.Errorf("prerequisites: %w: %s is missing; every cloud run clones its source repository through it",
			ErrInvalidDefinition, PrerequisiteGitHubApp)
	}
	return nil
}

// fill gives each managed cloud platform profile of definitions its
// environment's roots, worker pool clouds and bounds, and a digest over
// its own file's bytes followed by the environment's. raw holds each
// definition's file bytes by name.
func (e Environment) fill(definitions []Definition, raw map[string][]byte, envRaw []byte) {
	for i := range definitions {
		d := &definitions[i]
		if d.ProvisionedTestInfrastructure != InfrastructureManagedCloudPlatform {
			continue
		}
		m := e.ManagedCloudPlatform
		d.TerraformRoots = m.Paths()
		d.WorkerPoolClouds = slices.Clone(m.WorkerPoolClouds)
		bounds := m.Bounds
		d.Bounds = &bounds
		h := sha256.New()
		h.Write(raw[d.Name])
		h.Write(envRaw)
		d.Digest = hex.EncodeToString(h.Sum(nil))
	}
}
