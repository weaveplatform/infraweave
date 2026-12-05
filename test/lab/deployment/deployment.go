package deployment

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// EnvLabManifest names the deployment manifest of the suite run whose
// dependencies the acceptance suite borrows. It is the only lab setting
// the suite reads from its environment.
const EnvLabManifest = "INFRAWEAVE_LAB_MANIFEST"

// DeploymentSchema is the manifest version this package reads and writes.
// The managed cloud coordinator writes the same schema version.
const DeploymentSchema = 2

// deploymentLimit bounds the manifest read; the largest, a multicloud
// run's, is a few kilobytes.
const deploymentLimit = 64 << 10

// Deployment is what a suite run deployed, handed to the acceptance suite
// as one file. Services is always present; which other sections a run
// carries follows its suite's platform.
type Deployment struct {
	Schema int    `json:"schema"`
	Owner  string `json:"owner"`
	Suite  string `json:"suite"`
	// DeployedOn is the platform that deployed the manifest, whose
	// sections it carries; empty is the suite's platform. Its key differs
	// from the managed cloud section's, platform.
	DeployedOn suite.Platform `json:"deployedOn,omitempty"`
	// Services are the Terraform-owned PostgreSQL, object store and TLS
	// Gitea on the runner's Docker.
	Services *Services `json:"services,omitempty"`
	// Kubernetes is the k3s cluster a kubecluster suite adds.
	Kubernetes *DeployedKubernetes `json:"kubernetes,omitempty"`
	// Workers are a managed cloud suite's worker installations, one per
	// cloud.
	Workers []WorkerHosting `json:"workers,omitempty"`
	// Platform is the deployed infraweave a managed cloud suite onboards.
	Platform *DeployedPlatform `json:"platform,omitempty"`
	// VCS is how a vcs suite's scenarios reach and are reached by the
	// hosted provider.
	VCS *VCSLab `json:"vcs,omitempty"`
}

// Services are the Docker services every suite run deploys.
type Services struct {
	Postgres    DeployedPostgres    `json:"postgres"`
	ObjectStore DeployedObjectStore `json:"objectStore"`
	Gitea       DeployedGitea       `json:"gitea"`
	Dex         *DeployedDex        `json:"dex,omitempty"`
}

// DeployedPostgres is the run's PostgreSQL container and its loopback DSN.
type DeployedPostgres struct {
	Container string `json:"container"`
	DSN       string `json:"dsn"`
}

// DeployedObjectStore is the run's object store container and endpoint.
type DeployedObjectStore struct {
	Container string `json:"container"`
	Endpoint  string `json:"endpoint"`
}

// DeployedGitea is the run's Gitea container, its HTTPS URL and the file of
// the CA that issued its certificate.
type DeployedGitea struct {
	Container string `json:"container"`
	URL       string `json:"url"`
	CAFile    string `json:"caFile"`
	// NetworkURL is the origin reachable from the server container.
	NetworkURL string `json:"networkUrl,omitempty"`
}

// DeployedDex is the Terraform-owned identity provider used by onboarding.
// Endpoint is its loopback Docker binding. Issuer is the HTTPS address the
// server and the onboarding client use for OpenID Connect.
type DeployedDex struct {
	Container string `json:"container"`
	Endpoint  string `json:"endpoint"`
	Issuer    string `json:"issuer"`
	CAFile    string `json:"caFile"`
}

// DeployedKubernetes is the run's one-node cluster: its container, API
// endpoint, the namespace the run owns and the private kubeconfig file.
type DeployedKubernetes struct {
	Container  string `json:"container"`
	Endpoint   string `json:"endpoint"`
	Namespace  string `json:"namespace"`
	Kubeconfig string `json:"kubeconfig"`
}

// WorkerHosting is one cloud's attached, non-secret worker installation.
type WorkerHosting struct {
	Provider     string           `json:"provider"`
	Owner        string           `json:"owner"`
	Suite        string           `json:"suite"`
	ClusterID    string           `json:"clusterId"`
	Namespace    string           `json:"namespace"`
	NamespaceUID string           `json:"namespaceUid"`
	Pools        []string         `json:"pools"`
	Execution    *WorkerExecution `json:"execution,omitempty"`
}

// WorkerExecution binds an acceptance run to the provisioned Kubernetes
// namespace, managed pool and published runner image.
type WorkerExecution struct {
	Kubeconfig string `json:"kubeconfig"`
	PoolName   string `json:"poolName"`
	PoolUID    string `json:"poolUid"`
	Revision   string `json:"revision"`
	Image      string `json:"image"`
	Coverage   bool   `json:"coverage,omitempty"`
}

// DeployedPlatform is the platform a managed cloud suite deployed and the
// organization and account onboarding created on it. CAFile is the
// certificate authority its public URL is verified against beside the
// system roots. KeyFiles names each tenant's private API key file; a key
// never appears in the manifest.
type DeployedPlatform struct {
	Provider     string            `json:"provider"`
	PublicURL    string            `json:"publicUrl"`
	CAFile       string            `json:"caFile"`
	Organization string            `json:"organization"`
	Account      string            `json:"account"`
	KeyFiles     map[string]string `json:"keyFiles"`
	// RunSpace is the ID of the space onboarding created under the
	// account's top space for the run; every stack, pool and context the
	// run creates goes in it. A manifest without one leaves the harness to
	// take the top space the API lists.
	RunSpace string `json:"runSpace,omitempty"`
}

// VCSLab is where a vcs suite's provider delivers webhooks to the run:
// the public URL that reaches the run's ingress, the address the ingress
// listens on, the private directory of hook cleanup journals and the
// provider's Terraform root. GitHub is the dedicated App's hook parking,
// which the github provider alone needs.
type VCSLab struct {
	PublicURL     string     `json:"publicUrl"`
	WebhookListen string     `json:"webhookListen"`
	HookJournals  string     `json:"hookJournals"`
	TerraformRoot string     `json:"terraformRoot"`
	GitHub        *GitHubApp `json:"github,omitempty"`
	// TerraformDataDirectory and TerraformVariables bind hook changes to
	// the run's isolated repository stage.
	TerraformDataDirectory string `json:"terraformDataDirectory,omitempty"`
	TerraformVariables     string `json:"terraformVariables,omitempty"`
	// TerraformExecutable uses the repository stage's tool for hook changes.
	TerraformExecutable string `json:"terraformExecutable,omitempty"`
}

// GitHubApp is the dedicated App's setup readiness attestation and the URL
// its webhook is parked at between runs.
type GitHubApp struct {
	Ready     string `json:"ready"`
	ParkedURL string `json:"parkedUrl"`
}

// The manifest's sections, as its keys name them and its errors report.
const (
	sectionServices   = "services"
	sectionKubernetes = "kubernetes"
	sectionWorkers    = "workers"
	sectionPlatform   = "platform"
	sectionVCS        = "vcs"
)

var (
	labOwner     = regexp.MustCompile(`^iw-lab-[a-z0-9-]{1,60}$`)
	labContainer = regexp.MustCompile(`^[0-9a-f]{64}$`)
	gitRevision  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	pinnedImage  = regexp.MustCompile(`^[^@\s]+@sha256:[0-9a-f]{64}$`)
	envelopeKeys = []string{"schema", "owner", "suite", "deployedOn"}
	sectionKeys  = []string{sectionServices, sectionKubernetes, sectionWorkers, sectionPlatform, sectionVCS}
)

func sectionError(section, problem string) error {
	return fmt.Errorf("%w: deployment manifest %s: %s", ErrLab, section, problem)
}

// sections are the sections a suite on platform deploys. A containers
// suite starts its own dependencies unless a lab run hands it the Docker
// services.
func sections(platform suite.Platform) []string {
	switch platform {
	case suite.PlatformContainers, suite.PlatformDockerServices:
		return []string{sectionServices}
	case suite.PlatformKubeCluster:
		return []string{sectionServices, sectionKubernetes}
	case suite.PlatformVCS:
		return []string{sectionServices, sectionVCS}
	case suite.PlatformAWS, suite.PlatformAzure, suite.PlatformGoogle, suite.PlatformMulticloud:
	}
	return []string{sectionServices, sectionWorkers, sectionPlatform}
}

// DecodeDeployment decodes and validates a manifest: one JSON object of
// the current schema, no unknown key in any section, an owner of the lab's
// pattern, a suite the catalog defines, and exactly the sections the
// platform deployedOn names deploys, or its suite's platform when it names
// none,
// each owned by that owner and suite. It reads no file
// the manifest names and asks no daemon.
func DecodeDeployment(data []byte) (*Deployment, error) {
	var keys map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(data))
	if decoder.Decode(&keys) != nil || keys == nil {
		return nil, sectionError("envelope", "not a JSON object")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, sectionError("envelope", "trailing data")
	}
	for key := range keys {
		if !slices.Contains(envelopeKeys, key) && !slices.Contains(sectionKeys, key) {
			return nil, sectionError("envelope", "unknown key")
		}
	}
	var d Deployment
	if strict(keys["schema"], &d.Schema) != nil || d.Schema != DeploymentSchema {
		return nil, sectionError("envelope", fmt.Sprintf("schema is not %d", DeploymentSchema))
	}
	if strict(keys["owner"], &d.Owner) != nil || !labOwner.MatchString(d.Owner) {
		return nil, sectionError("envelope", "owner is not a lab owner")
	}
	if strict(keys["suite"], &d.Suite) != nil {
		return nil, sectionError("envelope", "suite is not a name")
	}
	catalog, err := suite.Load()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrLab, err)
	}
	s, err := catalog.Suite(d.Suite)
	if err != nil {
		return nil, sectionError("envelope", "suite is not in the catalog")
	}
	deployedBy := s.Platform
	if raw, present := keys["deployedOn"]; present {
		if strict(raw, &d.DeployedOn) != nil || !slices.Contains(suite.Platforms, d.DeployedOn) {
			return nil, sectionError("envelope", "deployedOn is not a platform")
		}
		deployedBy = d.DeployedOn
	}
	deployed := sections(deployedBy)
	if s.Target == suite.TargetDeployed && deployedBy == suite.PlatformDockerServices {
		deployed = append(deployed, sectionPlatform)
	}
	if s.Platform == suite.PlatformVCS && deployedBy == suite.PlatformDockerServices {
		deployed = append(deployed, sectionVCS)
	}
	targets := map[string]any{
		sectionServices: &d.Services, sectionKubernetes: &d.Kubernetes, sectionWorkers: &d.Workers,
		sectionPlatform: &d.Platform, sectionVCS: &d.VCS,
	}
	for _, section := range sectionKeys {
		raw, present := keys[section]
		switch {
		case present && !slices.Contains(deployed, section):
			return nil, sectionError(section, "platform "+string(deployedBy)+" does not deploy it")
		case !present && slices.Contains(deployed, section):
			return nil, sectionError(section, "missing; platform "+string(deployedBy)+" deploys it")
		case present && strict(raw, targets[section]) != nil:
			return nil, sectionError(section, "malformed or unknown key")
		}
	}
	for _, section := range deployed {
		if err := d.validate(section, s); err != nil {
			return nil, err
		}
	}
	return &d, nil
}

func strict(raw json.RawMessage, target any) error {
	if raw == nil {
		return errors.New("missing")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode: %w", err)
	}
	return nil
}

func (d *Deployment) validate(section string, s suite.Suite) error {
	switch section {
	case sectionKubernetes:
		return d.validateKubernetes()
	case sectionWorkers:
		return d.validateWorkers(s.Clouds)
	case sectionPlatform:
		provider := s.PlatformCloud()
		if d.DeployedOn == suite.PlatformDockerServices || s.Platform == suite.PlatformDockerServices {
			provider = string(suite.PlatformDockerServices)
		}
		return d.validatePlatform(provider)
	case sectionVCS:
		return d.validateVCS()
	}
	return d.validateServices()
}

func (d *Deployment) validateServices() error {
	if d.Services == nil {
		return sectionError(sectionServices, "missing")
	}
	sv := d.Services
	for _, id := range []string{sv.Postgres.Container, sv.ObjectStore.Container, sv.Gitea.Container} {
		if !labContainer.MatchString(id) {
			return sectionError(sectionServices, "container identity")
		}
	}
	for _, endpoint := range []struct{ address, scheme string }{
		{sv.Postgres.DSN, "postgres"}, {sv.ObjectStore.Endpoint, "http"}, {sv.Gitea.URL, "https"},
	} {
		if !loopback(endpoint.address, endpoint.scheme) {
			return sectionError(sectionServices, "expected local service endpoint")
		}
	}
	if !absolute(sv.Gitea.CAFile) {
		return sectionError(sectionServices, "absolute Gitea CA path required")
	}
	if sv.Gitea.NetworkURL != "" {
		u, err := url.Parse(sv.Gitea.NetworkURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
			u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
			return sectionError(sectionServices, "Gitea network URL is not an HTTPS origin")
		}
	}
	if sv.Dex != nil {
		return sv.Dex.validate()
	}
	return nil
}

func (d *DeployedDex) validate() error {
	if !labContainer.MatchString(d.Container) || !loopback(d.Endpoint, "https") {
		return sectionError(sectionServices, "Dex requires a container identity and local HTTPS endpoint")
	}
	issuer, err := url.Parse(d.Issuer)
	if err != nil || issuer.Scheme != "https" || issuer.Hostname() == "" || issuer.User != nil ||
		issuer.RawQuery != "" || issuer.Fragment != "" || issuer.ForceQuery {
		return sectionError(sectionServices, "Dex issuer must be an HTTPS URL without credentials, a query or a fragment")
	}
	if !absolute(d.CAFile) {
		return sectionError(sectionServices, "absolute Dex CA path required")
	}
	return nil
}

func (d *Deployment) validateKubernetes() error {
	cluster := d.Kubernetes
	if cluster == nil {
		return sectionError(sectionKubernetes, "missing")
	}
	endpoint, err := url.Parse(cluster.Endpoint)
	if !labContainer.MatchString(cluster.Container) || err != nil || !loopback(cluster.Endpoint, "https") ||
		endpoint.User != nil || endpoint.Path != "" || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return sectionError(sectionKubernetes, "cluster identity")
	}
	if !absolute(cluster.Kubeconfig) || filepath.Dir(cluster.Kubeconfig) != filepath.Dir(d.Services.Gitea.CAFile) {
		return sectionError(sectionKubernetes, "kubeconfig is not in the run's private PKI directory")
	}
	if cluster.Namespace != KubernetesNamespace(d.Owner) {
		return sectionError(sectionKubernetes, "namespace belongs to another owner")
	}
	return nil
}

func (d *Deployment) validateWorkers(clouds []string) error {
	var providers []string
	for _, h := range d.Workers {
		if h.Owner != d.Owner || h.Suite != d.Suite {
			return sectionError(sectionWorkers, h.Provider+" hosting belongs to another owner or suite")
		}
		if slices.Contains(providers, h.Provider) {
			return sectionError(sectionWorkers, h.Provider+" hosting appears twice")
		}
		if h.ClusterID == "" || h.Namespace == "" || h.NamespaceUID == "" || len(h.Pools) == 0 || slices.Contains(h.Pools, "") {
			return sectionError(sectionWorkers, h.Provider+" hosting is incomplete")
		}
		if x := h.Execution; x != nil && (!absolute(x.Kubeconfig) || !slices.Contains(h.Pools, x.PoolName) ||
			x.PoolUID == "" || !gitRevision.MatchString(x.Revision) || !pinnedImage.MatchString(x.Image)) {
			return sectionError(sectionWorkers, h.Provider+" execution binding is incomplete")
		}
		providers = append(providers, h.Provider)
	}
	if !slices.Equal(providers, clouds) {
		return sectionError(sectionWorkers, "clouds differ from the suite's")
	}
	return nil
}

func (d *Deployment) validatePlatform(cloud string) error {
	p := d.Platform
	if p == nil {
		return sectionError(sectionPlatform, "missing")
	}
	if p.Provider != cloud {
		return sectionError(sectionPlatform, "provider is not the suite's platform cloud")
	}
	u, err := url.Parse(p.PublicURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return sectionError(sectionPlatform, "public URL is not an HTTPS origin")
	}
	if !absolute(p.CAFile) {
		return sectionError(sectionPlatform, "CA file is not an absolute path")
	}
	if p.Organization == "" || p.Account == "" {
		return sectionError(sectionPlatform, "organization or account is missing")
	}
	if len(p.KeyFiles) == 0 {
		return sectionError(sectionPlatform, "no tenant key file")
	}
	for tenant, file := range p.KeyFiles {
		if tenant == "" || !absolute(file) {
			return sectionError(sectionPlatform, "a tenant key file is not an absolute path")
		}
	}
	return nil
}

func (d *Deployment) validateVCS() error {
	v := d.VCS
	if v == nil {
		return sectionError(sectionVCS, "missing")
	}
	u, err := url.Parse(v.PublicURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return sectionError(sectionVCS, "public URL is not an HTTP origin")
	}
	if _, _, err := net.SplitHostPort(v.WebhookListen); err != nil {
		return sectionError(sectionVCS, "webhook listen address is not host:port")
	}
	if !absolute(v.HookJournals) || !absolute(v.TerraformRoot) {
		return sectionError(sectionVCS, "hook journals and Terraform root must be absolute paths")
	}
	if v.TerraformDataDirectory != "" || v.TerraformVariables != "" {
		if !absolute(v.TerraformDataDirectory) || !absolute(v.TerraformVariables) {
			return sectionError(sectionVCS, "the repository stage's data and variables must be absolute paths")
		}
	}
	if v.GitHub != nil && (v.GitHub.Ready == "" || v.GitHub.ParkedURL == "") {
		return sectionError(sectionVCS, "github readiness or parked URL is missing")
	}
	return nil
}

func loopback(address, scheme string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != scheme || u.Port() == "" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback()
}

// absolute accepts the rooted slash paths the lab writes on every host, so
// a manifest decodes alike on Windows, where no lab runs.
func absolute(p string) bool {
	return filepath.IsAbs(p) || path.IsAbs(filepath.ToSlash(p))
}

// ReadDeployment reads the manifest file, which must be a regular file
// only its owner may read or write, and decodes it with DecodeDeployment.
// Windows reports no owner-only mode, so there every file is refused.
func ReadDeployment(file string) (*Deployment, error) {
	raw, err := readPrivate(file, "deployment manifest")
	if err != nil {
		return nil, err
	}
	return DecodeDeployment(raw)
}

func readPrivate(file, name string) ([]byte, error) {
	info, err := os.Stat(file)
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", ErrLab, name, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > deploymentLimit {
		return nil, fmt.Errorf("%w: %s must be a private (0600) regular file of at most 64 KiB", ErrLab, name)
	}
	raw, err := os.ReadFile(file) //nolint:gosec,forbidigo // runs from infraweave-lab without a test; reads the manifest the lab names, outside the module
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", ErrLab, name, err)
	}
	return raw, nil
}

// WriteDeployment validates d and writes it to a new file only its owner
// may read or write; an existing file is never replaced.
func WriteDeployment(file string, d *Deployment) error {
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: encode deployment manifest: %w", ErrLab, err)
	}
	if _, err := DecodeDeployment(raw); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("%w: write deployment manifest: %w", ErrLab, err)
	}
	_, err = f.Write(append(raw, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("%w: write deployment manifest: %w", ErrLab, err)
	}
	return nil
}
