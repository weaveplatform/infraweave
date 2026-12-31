package deployment

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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
	"strings"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// EnvManifest names the deployment manifest of the suite run whose
// dependencies the acceptance suite borrows. It is the only lab setting
// the suite reads from its environment.
const EnvManifest = "INFRAWEAVE_LAB_MANIFEST"

// Schema is the manifest version this package reads and writes; a
// manifest of another version is refused.
const Schema = 8

// limit bounds the manifest read; the largest, a managed cloud run's, is a
// few kilobytes.
const limit = 64 << 10

// ErrManifest identifies a deployment manifest that is invalid or names
// services its owner does not run.
var ErrManifest = errors.New("lab deployment")

// Manifest is what a suite run deployed, handed to the acceptance suite
// as one file. Services is always present; which other sections a run
// carries follows its suite's platform.
type Manifest struct {
	Schema            int    `json:"schema"`
	Owner             string `json:"owner"`
	CapabilityProfile string `json:"capabilityProfile"`
	// DeployedOn is the platform that deployed the manifest, whose
	// sections it carries; empty is the suite's platform. Its key differs
	// from the managed cloud section's, platform.
	DeployedOn capabilityprofile.Infrastructure `json:"deployedOn,omitempty"`
	// Services are the Terraform-owned PostgreSQL, object store and TLS
	// Gitea on the runner's Docker.
	Services *Services `json:"services,omitempty"`
	// Kubernetes is the k3s cluster a local-k3s-cluster suite adds.
	Kubernetes *Kubernetes `json:"kubernetes,omitempty"`
	// Workers are a managed cloud suite's worker installations, one per
	// cloud.
	Workers []WorkerHosting `json:"workers,omitempty"`
	// Platform is the deployed infraweave a managed cloud suite onboards.
	Platform *Platform `json:"platform,omitempty"`
	// VCS is how a vcs suite's scenarios reach and are reached by the
	// hosted provider.
	VCS *VCS `json:"vcs,omitempty"`
	// Chat is how a chat suite's scenarios reach the hosted chat service.
	Chat *Chat `json:"chat,omitempty"`
	// Sources is the private GitHub repository a managed cloud run's
	// scenarios push their source files to, which the deployed platform
	// clones through the hosting environment's test GitHub App. A run on
	// the local machine has none: its scenarios push to the services'
	// Gitea.
	Sources *Sources `json:"sources,omitempty"`
	// RelyingParties are the credential federation relying parties a
	// managed cloud run that proves cloud-credential-federation applied in
	// each cloud it deploys into, and Federation the identifiers of those
	// clouds a grant step names; a run that proves no federation has
	// neither.
	RelyingParties []RelyingParty `json:"relyingParties,omitempty"`
	Federation     *Federation    `json:"federation,omitempty"`
}

// Services are the Docker services every suite run deploys. Dex is there
// for a run that onboards a deployed server.
type Services struct {
	// CapabilityProfile is the capability profile the services were
	// applied for, which their containers' labels name. Every capability
	// profile of a run borrows them, so it can differ from the manifest's
	// own.
	CapabilityProfile string      `json:"capabilityProfile"`
	Postgres          Postgres    `json:"postgres"`
	ObjectStore       ObjectStore `json:"objectStore"`
	Gitea             Gitea       `json:"gitea"`
	Dex               *Dex        `json:"dex,omitempty"`
}

// Postgres is the run's PostgreSQL container and its loopback DSN.
type Postgres struct {
	Container string `json:"container"`
	DSN       string `json:"dsn"`
}

// ObjectStore is the run's object store container and endpoint.
type ObjectStore struct {
	Container string `json:"container"`
	Endpoint  string `json:"endpoint"`
}

// Gitea is the run's Gitea container, its HTTPS URL and the file of
// the CA that issued its certificate. NetworkURL, for a run that deploys
// a server, is the origin that server reaches Gitea at on the services'
// network, which a repository URL the server clones names.
type Gitea struct {
	Container  string `json:"container"`
	URL        string `json:"url"`
	CAFile     string `json:"caFile"`
	NetworkURL string `json:"networkUrl,omitempty"`
}

// Dex is the identity provider onboarding signs the test user in
// through: its container, its HTTPS endpoint on loopback, and the issuer
// the deployed server and onboarding both name it by, which the run CA
// signs for.
type Dex struct {
	Container string `json:"container"`
	Endpoint  string `json:"endpoint"`
	Issuer    string `json:"issuer"`
}

// Kubernetes is the run's one-node cluster: its container, API
// endpoint, the namespace the run owns and the private kubeconfig file.
type Kubernetes struct {
	Container  string `json:"container"`
	Endpoint   string `json:"endpoint"`
	Namespace  string `json:"namespace"`
	Kubeconfig string `json:"kubeconfig"`
}

// WorkerHosting is one cloud's attached, non-secret worker installation.
type WorkerHosting struct {
	Provider          string `json:"provider"`
	Owner             string `json:"owner"`
	CapabilityProfile string `json:"capabilityProfile"`
	ClusterID         string `json:"clusterId"`
	Namespace         string `json:"namespace"`
	NamespaceUID      string `json:"namespaceUid"`
	// Pools are the WorkerPool resource names of the cloud's pools in
	// Namespace. A pool's ID is its resource's status.poolID, which only
	// the cluster records for a Managed pool.
	Pools []string `json:"pools"`
	// Capacity is the pools' logical run slots together: at least one a
	// pool, and at most the hosting environment's pool capacity bound.
	Capacity int `json:"capacity"`
	// Kubeconfig is the absolute path of the kubeconfig, readable by its
	// owner alone, that reaches the cluster; a cloud cluster's
	// authenticates through its cloud's exec plugin, so the file holds no
	// credential. Every entry of a cloud worker pool cloud has one.
	Kubeconfig string `json:"kubeconfig,omitempty"`
	// Identity is the cloud identity every pool of the installation
	// declares and its launchers run as, or nil when they hold none.
	Identity *WorkerIdentity `json:"identity,omitempty"`
}

// WorkerIdentity is the identity a worker installation's pools declare:
// the WorkerPool identity's provider, issuer and subject, as the relying
// parties of the other clouds trust them, and AWSPrincipalARN, the AWS
// role the launchers present to AWS: their own role on EKS, the role
// their identity assumes elsewhere.
type WorkerIdentity struct {
	Provider        string `json:"provider"`
	Issuer          string `json:"issuer"`
	Subject         string `json:"subject"`
	AWSPrincipalARN string `json:"awsPrincipalArn"`
}

// workerIdentityProviders are the WorkerPool identity providers.
var workerIdentityProviders = []string{"AWS_IAM_ROLE", "AZURE_MANAGED_IDENTITY", "GCP_SERVICE_ACCOUNT", "KUBERNETES_SERVICE_ACCOUNT"}

// Platform is the platform a managed cloud suite, or the deployed suite on
// Docker services, deployed and the organization and account onboarding
// created on it. CAFile is the
// certificate authority its public URL is verified against beside the
// system roots. KeyFiles names each tenant's private API key file; a key
// never appears in the manifest.
type Platform struct {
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
	// PrivateWorkers is the private-workers limit onboarding granted the
	// organization: at least the attached pools' capacity together, so
	// the grant never holds back an attached slot; zero is the tier's own
	// limit.
	PrivateWorkers int `json:"privateWorkers,omitempty"`
}

// VCS is where a vcs suite's provider delivers webhooks to the run:
// the public URL that reaches the run's ingress, or on a deployed target the
// deployed server's own public URL; the address the ingress listens on,
// empty on a deployed target, where no ingress runs; the private directory of hook cleanup journals, and the
// provider's Terraform root with the data directory and variables file
// of the stage the platform applied it as, which a scenario's repository
// hooks apply against. GitHub is the dedicated App's hook parking, which
// the github provider alone needs.
type VCS struct {
	PublicURL          string     `json:"publicUrl"`
	WebhookListen      string     `json:"webhookListen"`
	HookJournals       string     `json:"hookJournals"`
	TerraformRoot      string     `json:"terraformRoot"`
	TerraformData      string     `json:"terraformData"`
	TerraformVariables string     `json:"terraformVariables"`
	GitHub             *GitHubApp `json:"github,omitempty"`
}

// Chat is how a chat suite's scenarios reach their service: its name, the
// origin on the runner's loopback address of the relay that alone holds the
// service's credentials, the ID of the channel the run posts to, and the ID of the
// member the scenarios name as acting, "" for a service whose requests only the
// service itself can sign. It carries no credential.
type Chat struct {
	Service  string `json:"service"`
	RelayURL string `json:"relayUrl"`
	Channel  string `json:"channel"`
	Member   string `json:"member,omitempty"`
}

// Sources is the run's sources repository: its provider, always github,
// the test organization that holds it, its name and its HTTPS clone URL.
type Sources struct {
	Provider     string `json:"provider"`
	Organization string `json:"organization"`
	Name         string `json:"name"`
	URL          string `json:"url"`
}

// GitHubApp is the dedicated App's setup readiness attestation and the URL
// its webhook is parked at between runs.
type GitHubApp struct {
	Ready     string `json:"ready"`
	ParkedURL string `json:"parkedUrl"`
}

// The manifest's sections, as its keys name them and its errors report.
const (
	sectionServices       = "services"
	sectionKubernetes     = "kubernetes"
	sectionWorkers        = "workers"
	sectionPlatform       = "platform"
	sectionVCS            = "vcs"
	sectionChat           = "chat"
	sectionSources        = "sources"
	sectionRelyingParties = "relyingParties"
	sectionFederation     = "federation"
)

var (
	labOwner     = regexp.MustCompile(`^iw-lab-[a-z0-9-]{1,60}$`)
	labContainer = regexp.MustCompile(`^[0-9a-f]{64}$`)
	envelopeKeys = []string{"schema", "owner", "capabilityProfile", "deployedOn"}
	sectionKeys  = []string{
		sectionServices, sectionKubernetes, sectionWorkers, sectionPlatform, sectionVCS, sectionChat, sectionSources,
		sectionRelyingParties, sectionFederation,
	}
)

func sectionError(section, problem string) error {
	return fmt.Errorf("%w: deployment manifest %s: %s", ErrManifest, section, problem)
}

// sections are the sections a suite on platform deploys. A containers
// suite starts its own dependencies unless a lab run hands it the Docker
// services.
func sections(platform capabilityprofile.Infrastructure) []string {
	switch platform {
	case capabilityprofile.InfrastructureLocalTestcontainers, capabilityprofile.InfrastructureLocalDockerServices:
		return []string{sectionServices}
	case capabilityprofile.InfrastructureLocalK3sCluster:
		return []string{sectionServices, sectionKubernetes}
	case capabilityprofile.InfrastructureHostedVCSProviders:
		return []string{sectionServices, sectionVCS}
	case capabilityprofile.InfrastructureHostedChatServices:
		return []string{sectionServices, sectionChat}
	case capabilityprofile.InfrastructureManagedCloudPlatform:
	}
	return []string{sectionServices, sectionWorkers, sectionPlatform, sectionSources}
}

// Decode decodes and validates a manifest: one JSON object of the current
// schema, no unknown key in any section, an owner of the lab's pattern, a
// suite the catalog defines, and exactly the sections the platform
// deployedOn names deploys, or its suite's platform when it names none,
// each owned by that owner and suite. It reads no file the manifest names
// and asks no daemon.
func Decode(data []byte) (*Manifest, error) {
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
	var d Manifest
	if strict(keys["schema"], &d.Schema) != nil || d.Schema != Schema {
		return nil, sectionError("envelope", fmt.Sprintf("schema is not %d", Schema))
	}
	if strict(keys["owner"], &d.Owner) != nil || !labOwner.MatchString(d.Owner) {
		return nil, sectionError("envelope", "owner is not a lab owner")
	}
	if strict(keys["capabilityProfile"], &d.CapabilityProfile) != nil {
		return nil, sectionError("envelope", "capabilityProfile is not a name")
	}
	catalog, err := capabilityprofile.Load()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrManifest, err)
	}
	s, err := catalog.ByID(d.CapabilityProfile)
	if err != nil {
		return nil, sectionError("envelope", "capabilityProfile is not a capability profile of the catalog")
	}
	deployedBy := s.ProvisionedTestInfrastructure
	if raw, present := keys["deployedOn"]; present {
		if strict(raw, &d.DeployedOn) != nil || !slices.Contains(capabilityprofile.Infrastructures, d.DeployedOn) {
			return nil, sectionError("envelope", "deployedOn is not a platform")
		}
		deployedBy = d.DeployedOn
	}
	deployed := sections(deployedBy)
	if s.Target == capabilityprofile.TargetDeployed && deployedBy == capabilityprofile.InfrastructureLocalDockerServices {
		deployed = append(deployed, sectionPlatform)
	}
	targets := map[string]any{
		sectionServices: &d.Services, sectionKubernetes: &d.Kubernetes, sectionWorkers: &d.Workers,
		sectionPlatform: &d.Platform, sectionVCS: &d.VCS, sectionChat: &d.Chat, sectionSources: &d.Sources,
		sectionRelyingParties: &d.RelyingParties, sectionFederation: &d.Federation,
	}
	optional := optionalSections(deployedBy)
	for _, section := range sectionKeys {
		raw, present := keys[section]
		switch {
		case present && !slices.Contains(deployed, section) && !slices.Contains(optional, section):
			return nil, sectionError(section, "platform "+string(deployedBy)+" does not deploy it")
		case !present && slices.Contains(deployed, section):
			return nil, sectionError(section, "missing; platform "+string(deployedBy)+" deploys it")
		case present && strict(raw, targets[section]) != nil:
			return nil, sectionError(section, "malformed or unknown key")
		}
	}
	poolCapacity := 0
	if env, err := catalog.Environment(s.HostingEnvironment); err == nil && env.ManagedCloudPlatform != nil {
		poolCapacity = env.ManagedCloudPlatform.Bounds.PoolCapacity
	}
	for _, section := range deployed {
		if err := d.validate(section, s, poolCapacity); err != nil {
			return nil, err
		}
	}
	if d.Services != nil {
		if applied, err := catalog.ByID(d.Services.CapabilityProfile); err != nil || applied.HostingEnvironment != s.HostingEnvironment {
			return nil, sectionError(sectionServices, "capabilityProfile is not a capability profile of the manifest's hosting environment")
		}
	}
	if _, present := keys[sectionVCS]; present && slices.Contains(optional, sectionVCS) {
		if err := d.validateVCS(s.Target); err != nil {
			return nil, err
		}
	}
	if err := d.validateFederation(keys); err != nil {
		return nil, err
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

// validate checks section of d for the capability profile s, whose
// hosting environment bounds each worker pool cloud's pools to
// poolCapacity workers.
func (d *Manifest) validate(section string, s capabilityprofile.Definition, poolCapacity int) error {
	switch section {
	case sectionKubernetes:
		return d.validateKubernetes()
	case sectionWorkers:
		return d.validateWorkers(s.WorkerPoolClouds, poolCapacity)
	case sectionPlatform:
		// A cloud hosting environment hosts the platform itself; on the
		// local machine the provisioned test infrastructure does.
		provider := s.HostingEnvironment
		if provider == capabilityprofile.HostingEnvironmentLocalMachine {
			provider = string(s.ProvisionedTestInfrastructure)
		}
		return d.validatePlatform(provider)
	case sectionVCS:
		return d.validateVCS(s.Target)
	case sectionChat:
		return d.validateChat()
	case sectionSources:
		return d.validateSources()
	}
	return d.validateServices()
}

func (d *Manifest) validateServices() error {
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
	if sv.Gitea.NetworkURL != "" && !origin(sv.Gitea.NetworkURL) {
		return sectionError(sectionServices, "Gitea's network URL is not an HTTPS origin")
	}
	if dex := sv.Dex; dex != nil {
		if !labContainer.MatchString(dex.Container) || !loopback(dex.Endpoint, "https") {
			return sectionError(sectionServices, "Dex needs a container identity and a local HTTPS endpoint")
		}
		u, err := url.Parse(dex.Issuer)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return sectionError(sectionServices, "Dex's issuer is not an HTTPS URL without credentials, query or fragment")
		}
	}
	return nil
}

// origin reports whether address is an HTTPS origin: a scheme and a host,
// nothing more.
func origin(address string) bool {
	u, err := url.Parse(address)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

func (d *Manifest) validateKubernetes() error {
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

// KubernetesNamespace is the namespace a local cluster's run owns: the
// services root names it from the owner the same way.
func KubernetesNamespace(owner string) string {
	sum := sha256.Sum256([]byte(owner))
	return "iw-" + hex.EncodeToString(sum[:16])
}

func (d *Manifest) validateWorkers(clouds []string, poolCapacity int) error {
	var providers []string
	for _, h := range d.Workers {
		if h.Owner != d.Owner || h.CapabilityProfile != d.CapabilityProfile {
			return sectionError(sectionWorkers, h.Provider+" hosting belongs to another owner or suite")
		}
		if slices.Contains(providers, h.Provider) {
			return sectionError(sectionWorkers, h.Provider+" hosting appears twice")
		}
		if h.ClusterID == "" || h.Namespace == "" || h.NamespaceUID == "" || len(h.Pools) == 0 || slices.Contains(h.Pools, "") {
			return sectionError(sectionWorkers, h.Provider+" hosting is incomplete")
		}
		if h.Capacity < len(h.Pools) || (poolCapacity > 0 && h.Capacity > poolCapacity) {
			return sectionError(sectionWorkers, h.Provider+" hosting's capacity is below one slot a pool or above the pool capacity bound")
		}
		if slices.Contains(capabilityprofile.WorkerPoolClouds, h.Provider) && !absolute(h.Kubeconfig) {
			return sectionError(sectionWorkers, h.Provider+" hosting names no absolute kubeconfig")
		}
		if id := h.Identity; id != nil && (!slices.Contains(workerIdentityProviders, id.Provider) ||
			!strings.HasPrefix(id.Issuer, "https://") || id.Subject == "" || !strings.HasPrefix(id.AWSPrincipalARN, "arn:")) {
			return sectionError(sectionWorkers, h.Provider+" hosting declares an incomplete identity")
		}
		providers = append(providers, h.Provider)
	}
	if !slices.Equal(providers, clouds) {
		return sectionError(sectionWorkers, "clouds differ from the suite's")
	}
	return nil
}

func (d *Manifest) validatePlatform(cloud string) error {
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
	// The grant caps the organization's workers on every cloud at once,
	// so it covers every attached pool's slots.
	capacity := 0
	for _, h := range d.Workers {
		capacity += h.Capacity
	}
	if p.PrivateWorkers < 0 || (len(d.Workers) > 0 && p.PrivateWorkers < capacity) {
		return sectionError(sectionPlatform, "the private-workers grant is smaller than the attached pools' capacity")
	}
	return nil
}

// Validate refuses a vcs section that a process target's manifest would
// refuse, naming the problem and echoing no value.
func (v VCS) Validate() error {
	return (&Manifest{VCS: &v}).validateVCS(capabilityprofile.TargetProcess)
}

// validateVCS checks the vcs section of a manifest whose capability profile
// runs against target. On a deployed target the provider delivers to the
// deployed server's own public URL and no listener of the run receives
// webhooks, so an empty webhookListen is accepted there; on the process
// target the run's ingress listens on it.
func (d *Manifest) validateVCS(target capabilityprofile.Target) error {
	v := d.VCS
	if v == nil {
		return sectionError(sectionVCS, "missing")
	}
	u, err := url.Parse(v.PublicURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return sectionError(sectionVCS, "public URL is not an HTTP origin")
	}
	if _, _, err := net.SplitHostPort(v.WebhookListen); err != nil && (target != capabilityprofile.TargetDeployed || v.WebhookListen != "") {
		return sectionError(sectionVCS, "webhook listen address is not host:port")
	}
	if !absolute(v.HookJournals) || !absolute(v.TerraformRoot) || !absolute(v.TerraformData) || !absolute(v.TerraformVariables) {
		return sectionError(sectionVCS, "hook journals and the Terraform root, data directory and variables must be absolute paths")
	}
	if v.GitHub != nil && (v.GitHub.Ready == "" || v.GitHub.ParkedURL == "") {
		return sectionError(sectionVCS, "github readiness or parked URL is missing")
	}
	return nil
}

// Validate refuses a chat section that a manifest would refuse, naming the
// problem and echoing no value.
func (c Chat) Validate() error { return (&Manifest{Chat: &c}).validateChat() }

func (d *Manifest) validateChat() error {
	c := d.Chat
	if c == nil {
		return sectionError(sectionChat, "missing")
	}
	if c.Service == "" || c.Channel == "" {
		return sectionError(sectionChat, "the service or its channel is missing")
	}
	if u, err := url.Parse(c.RelayURL); !loopback(c.RelayURL, "http") || err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return sectionError(sectionChat, "the relay's URL is not an HTTP origin on loopback")
	}
	return nil
}

// SourcesProvider is the one provider a sources section names.
const SourcesProvider = "github"

// SourcesRepository is the name of owner's sources repository in the test
// organization, which the run-sources root creates and the reaper's
// GitHub sweeper reads the owner back from.
// ref: internal/devtools/lab/journal/sources.go SourcesRepository
func SourcesRepository(owner string) string { return "infraweave-lab-" + owner + "-sources" }

// SourcesURL is the HTTPS clone URL of the repository name of the GitHub
// organization.
func SourcesURL(organization, name string) string {
	return "https://github.com/" + organization + "/" + name + ".git"
}

// Validate refuses a sources section of owner's run that a manifest would
// refuse, naming the problem and echoing no value.
func (s Sources) Validate(owner string) error {
	return (&Manifest{Owner: owner, Sources: &s}).validateSources()
}

// validateSources holds the sources section to a private GitHub
// repository of the owner's run: provider github, an organization login,
// the owner's repository name and that repository's HTTPS clone URL.
func (d *Manifest) validateSources() error {
	s := d.Sources
	if s == nil {
		return sectionError(sectionSources, "missing")
	}
	switch {
	case s.Provider != SourcesProvider:
		return sectionError(sectionSources, "provider is not "+SourcesProvider)
	case !gitHubLogin.MatchString(s.Organization):
		return sectionError(sectionSources, "organization is not a GitHub login")
	case s.Name != SourcesRepository(d.Owner):
		return sectionError(sectionSources, "the repository is not the owner's sources repository")
	case s.URL != SourcesURL(s.Organization, s.Name):
		return sectionError(sectionSources, "url is not the repository's HTTPS clone URL")
	}
	return nil
}

// gitHubLogin is an organization's login as GitHub allows it: up to 39
// letters, digits and single hyphens, neither first nor last.
var gitHubLogin = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9]|-[A-Za-z0-9]){0,38}$`)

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

// Read reads the manifest file, which must be a regular file only its
// owner may read or write, and decodes it with Decode. Windows reports no
// owner-only mode, so there every file is refused.
func Read(file string) (*Manifest, error) {
	info, err := os.Stat(file)
	if err != nil {
		return nil, fmt.Errorf("%w: read deployment manifest: %w", ErrManifest, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > limit {
		return nil, fmt.Errorf("%w: deployment manifest must be a private (0600) regular file of at most 64 KiB", ErrManifest)
	}
	raw, err := os.ReadFile(file) //nolint:gosec,forbidigo // runs from infraweave-lab without a test; reads the manifest the lab names, outside the module
	if err != nil {
		return nil, fmt.Errorf("%w: read deployment manifest: %w", ErrManifest, err)
	}
	return Decode(raw)
}

// Write validates d and writes it to a new file only its owner may read or
// write; an existing file is never replaced.
func Write(file string, d *Manifest) error {
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: encode deployment manifest: %w", ErrManifest, err)
	}
	if _, err := Decode(raw); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("%w: write deployment manifest: %w", ErrManifest, err)
	}
	_, err = f.Write(append(raw, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("%w: write deployment manifest: %w", ErrManifest, err)
	}
	return nil
}
