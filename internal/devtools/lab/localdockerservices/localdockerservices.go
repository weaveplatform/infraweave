package localdockerservices

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// DefaultRoot is the services root, relative to the repository, that a run
// applies unless its settings name another.
const DefaultRoot = "test/terraform/local-docker-services"

// Output is the services root's output the platform reads.
const Output = "acceptance"

// The files a run keeps in its directory besides the Terraform stage's.
const (
	PKIDirectory  = "pki"
	ReadinessFile = "readiness.json"
	BootstrapLog  = "bootstrap.log"
)

// PrivateKeyMarker replaces the Gitea key and every private key block in
// the Terraform log the evidence keeps.
const PrivateKeyMarker = "[redacted lab private key]"

// dockerBound bounds each Docker CLI query.
const dockerBound = 60 * time.Second

// privateInputs are the files Down deletes once absence is verified: the
// keys, the kubeconfig, the saved plan and the state backup. The variables
// file stays, since a second Down reads the owner it names.
var privateInputs = []string{
	"pki/gitea-key.pem", "pki/dex-key.pem", "pki/server-key.pem", "pki/kubernetes.json", "pki/kubernetes-key.pem",
	"pki/kubernetes-cert.pem", "pki/kubernetes-ca.pem", terraform.PlanFile, terraform.StateFile + ".backup",
}

var (
	// ErrPrerequisite is returned by Preflight, naming the prerequisite
	// that is missing.
	ErrPrerequisite = errors.New("missing prerequisite")
	// ErrAdopt is returned for a run directory that already holds a
	// journal; an existing deployment is never adopted.
	ErrAdopt = errors.New("the run directory already holds a deployment journal; an existing deployment is never adopted")
	// ErrOutput is returned for a services output that does not decode or
	// names another owner or capability profile.
	ErrOutput = errors.New("the services output")
	// ErrIdentityProvider is returned when the IdentityProvider fails to
	// prepare Dex's inputs.
	ErrIdentityProvider = errors.New("the identity provider")
	// ErrNotUp is returned by Attach for a journal Up did not return.
	ErrNotUp = errors.New("the platform did not provision this journal's owner")
	// ErrForeign is returned by Down for a journal it does not own.
	ErrForeign = errors.New("the deployment journal is not this run's")
	// ErrAbsence is returned by Down when the state is not empty or a
	// resource still carries the owner label.
	ErrAbsence = errors.New("Terraform lab cleanup could not verify absence; deployment journal retained") //nolint:staticcheck,revive // the message names Terraform
)

// Settings are what New builds the platform from: infraweave-lab's
// run.root, run.terraform and run.docker.
type Settings struct {
	// Root is the services root; a relative path is relative to the
	// repository. Empty is DefaultRoot.
	Root string
	// Terraform and Docker are the executables; empty is terraform and
	// docker on the PATH.
	Terraform string
	Docker    string
}

// Provisioner applies the services root for a run and removes it.
type Provisioner struct {
	// Root is the services root, absolute.
	Root string
	// Terraform and Docker are the executables.
	Terraform, Docker string
	// Runner starts Terraform and Docker; nil is command.Exec.
	Runner command.Runner
	// Environ is the environment Terraform starts from; nil is the
	// process's.
	Environ func() []string
	// ReadyBound bounds the readiness of the services; zero is ReadyBound.
	ReadyBound time.Duration
	// Poll is the interval between readiness probes; zero is Poll.
	Poll time.Duration
	// Cluster, when set, makes this the local-k3s-cluster infrastructure: the root
	// applies the k3s cluster beside the services, and Cluster waits for
	// it and diagnoses it.
	Cluster Cluster
	// VCS, when set, makes this the vcs platform: the run's manifest
	// carries the vcs section VCS reads beside the services.
	VCS VCS
	// Deployed, when set, deploys the server a capability profile of
	// target deployed runs against: the root applies Dex and the server container beside
	// the services, and Deployed builds the server's image, starts and
	// onboards it, and finishes it before Down.
	Deployed Deployed
	// IdentityProvider, when set and Deployed is not, applies Dex alone
	// beside the services, for a deployment outside this runner that signs
	// users in through it: IdentityProvider sets the root's dex variable,
	// the root creates no server container, and the journal records Dex's
	// issuer.
	IdentityProvider IdentityProvider

	mu        sync.Mutex
	services  map[string]Services
	platforms map[string]deployment.Platform
}

var _ testinfrastructure.Provisioner = (*Provisioner)(nil)

// Cluster is what the local-k3s-cluster infrastructure adds to the services: the k3s
// cluster the root applies beside them.
type Cluster interface {
	// Ready waits for the cluster of the services s Up applied for r.
	Ready(ctx context.Context, r testinfrastructure.Run, s Services) error
	// Diagnostics retains the cluster's evidence after a failed run.
	Diagnostics(ctx context.Context, r testinfrastructure.Run) error
}

// VCS is what the vcs platform adds to the services: the manifest's vcs
// section, the webhook path and provider root prepared outside the run.
type VCS interface {
	// Section reads the vcs section, refusing one a manifest would refuse.
	Section() (deployment.VCS, error)
}

// Deployed is what a capability profile of target deployed adds to the
// services: Dex,
// which onboarding signs the test user in through, and a server container
// from the image the run builds of the checkout, which onboarding reaches
// through its public URL alone.
type Deployed interface {
	// Prepare readies the server's and Dex's inputs before the root is
	// applied, once the run's PKI directory holds Dex's and the server
	// front's certificates, and sets their variables in v.
	Prepare(ctx context.Context, r testinfrastructure.Run, v *Variables) error
	// Start starts the server of the services s Up applied for r, waits
	// for it and onboards it, and returns the manifest's platform section.
	Start(ctx context.Context, r testinfrastructure.Run, s Services) (deployment.Platform, error)
	// Finish offboards the server r started and copies its coverage into
	// the run's coverage directory; once finished, or for a run it did not
	// start, it does nothing.
	Finish(ctx context.Context, r testinfrastructure.Run) error
	// Diagnostics retains the server's and Dex's logs after a failed run.
	Diagnostics(ctx context.Context, r testinfrastructure.Run) error
	// Remove removes what r made outside the root once Down has verified
	// its absence: the server's image and the run's private inputs.
	Remove(ctx context.Context, r testinfrastructure.Run) error
}

// IdentityProvider is what a deployment outside the runner adds to the
// services: Dex, at an issuer that deployment reaches.
type IdentityProvider interface {
	// Prepare readies Dex's inputs before the root is applied, once the
	// run's PKI directory holds Dex's certificate, and sets the dex
	// variable in v.
	Prepare(ctx context.Context, r testinfrastructure.Run, v *Variables) error
}

// Name is the platform this is: local-k3s-cluster with a Cluster, vcs with a
// VCS, else local-docker-services.
func (p *Provisioner) Name() capabilityprofile.Infrastructure {
	switch {
	case p.Cluster != nil:
		return capabilityprofile.InfrastructureLocalK3sCluster
	case p.VCS != nil:
		return capabilityprofile.InfrastructureHostedVCSProviders
	}
	return capabilityprofile.InfrastructureLocalDockerServices
}

// New returns the platform of s for the repository at repo.
func New(s Settings, repo string) *Provisioner {
	p := &Provisioner{Root: s.Root, Terraform: s.Terraform, Docker: s.Docker}
	if p.Root == "" {
		p.Root = filepath.FromSlash(DefaultRoot)
	}
	if !filepath.IsAbs(p.Root) {
		p.Root = filepath.Join(repo, p.Root)
	}
	if p.Terraform == "" {
		p.Terraform = "terraform"
	}
	if p.Docker == "" {
		p.Docker = "docker"
	}
	return p
}

func (p *Provisioner) runner() command.Runner {
	if p.Runner != nil {
		return p.Runner
	}
	return command.Exec{}
}

func (p *Provisioner) environ() []string {
	if p.Environ != nil {
		return p.Environ()
	}
	return os.Environ()
}

// Services is the services root's output: what it applied for the owner
// and capability profile it names.
type Services struct {
	Schema            int                    `json:"schema"`
	Owner             string                 `json:"owner"`
	CapabilityProfile string                 `json:"capabilityProfile"`
	Postgres          deployment.Postgres    `json:"postgres"`
	ObjectStore       deployment.ObjectStore `json:"objectstore"`
	Gitea             deployment.Gitea       `json:"gitea"`
	Dex               *deployment.Dex        `json:"dex,omitempty"`
	Server            *Server                `json:"server,omitempty"`
	Kubernetes        *deployment.Kubernetes `json:"kubernetes,omitempty"`
}

// Server is the server container the root created, not yet started, and
// the image it runs.
type Server struct {
	Container string `json:"container"`
	Image     string `json:"image"`
}

// Variables are the services root's variables: the image pins of
// test/deps, the owner and capability profile every resource is labelled
// with, the directory of the TLS fixture and, for a capability profile of
// target deployed, Dex and the
// server container.
type Variables struct {
	PostgresImage     string           `json:"postgres_image"`    //nolint:tagliatelle // the root's variable
	ObjectStoreImage  string           `json:"objectstore_image"` //nolint:tagliatelle // the root's variable
	GiteaImage        string           `json:"gitea_image"`       //nolint:tagliatelle // the root's variable
	K3sImage          string           `json:"k3s_image"`         //nolint:tagliatelle // the root's variable
	Owner             string           `json:"owner"`
	CapabilityProfile string           `json:"capability_profile"` //nolint:tagliatelle // the root's variable
	PKIDirectory      string           `json:"pki_directory"`      //nolint:tagliatelle // the root's variable
	KubernetesEnabled bool             `json:"kubernetes_enabled"` //nolint:tagliatelle // the root's variable
	Dex               *DexVariables    `json:"dex,omitempty"`
	Server            *ServerVariables `json:"server,omitempty"`
}

// DexVariables are the root's dex variable: Dex's image, the issuer every
// reach of it names, its static client and the redirect URI of the
// server's callback, the test user's email, and the private file of the
// client's secret and the user's bcrypt hash, which DexSecrets holds.
type DexVariables struct {
	Image       string `json:"image"`
	Issuer      string `json:"issuer"`
	ClientID    string `json:"client_id"`    //nolint:tagliatelle // the root's variable
	RedirectURI string `json:"redirect_uri"` //nolint:tagliatelle // the root's variable
	UserEmail   string `json:"user_email"`   //nolint:tagliatelle // the root's variable
	SecretsFile string `json:"secrets_file"` //nolint:tagliatelle // the root's variable
}

// DexSecrets are the contents of DexVariables.SecretsFile.
type DexSecrets struct {
	ClientSecret       string `json:"client_secret"`        //nolint:tagliatelle // the root reads it
	UserPasswordBcrypt string `json:"user_password_bcrypt"` //nolint:tagliatelle // the root reads it
}

// ServerVariables are the root's server variable: the image the run built,
// by ID, and the private files of the server's configuration and KEK.
type ServerVariables struct {
	Image      string `json:"image"`
	ConfigFile string `json:"config_file"` //nolint:tagliatelle // the root's variable
	KEKFile    string `json:"kek_file"`    //nolint:tagliatelle // the root's variable
}

// Pins are the service images the root runs, by their variable names.
func Pins() map[string]string {
	return map[string]string{
		"postgres_image": deps.ImagePostgres, "objectstore_image": deps.ImageObjectStore,
		"gitea_image": deps.ImageGitea, "k3s_image": deps.ImageK3s,
	}
}

// Preflight requires a capability profile that declares nothing optional, a reachable
// Docker daemon, the Terraform release test/deps pins and the services
// root, and returns that Terraform's version.
func (p *Provisioner) Preflight(ctx context.Context, r testinfrastructure.Run) (testinfrastructure.Prerequisites, error) {
	// The vcs section names the one provider the run reaches, so whether
	// an optional provider runs is decided where the section is prepared.
	if len(r.Suite.OptionalVersionControlProviders) > 0 && p.VCS == nil {
		return testinfrastructure.Prerequisites{}, fmt.Errorf("%w: capability profile %s declares optional providers %v, and nothing on %s is optional",
			ErrPrerequisite, r.Suite.ID(), r.Suite.OptionalVersionControlProviders, p.Name())
	}
	if p.deploys(r) && (p.Deployed == nil || p.Name() != capabilityprofile.InfrastructureLocalDockerServices) {
		return testinfrastructure.Prerequisites{}, fmt.Errorf("%w: capability profile %s targets a deployed server, which platform %s does not deploy",
			ErrPrerequisite, r.Suite.ID(), p.Name())
	}
	var out bytes.Buffer
	if err := command.Run(ctx, p.runner(), command.Spec{
		Path: p.Docker, Args: []string{"version", "--format", "{{.Server.Version}}"}, Stdout: &out, Bound: dockerBound,
	}); err != nil || strings.TrimSpace(out.String()) == "" {
		return testinfrastructure.Prerequisites{}, fmt.Errorf("%w: Docker: %s cannot reach a daemon: %w", ErrPrerequisite, p.Docker, orEmpty(err))
	}
	version, err := terraform.Version(ctx, p.runner(), p.Terraform)
	if err != nil {
		return testinfrastructure.Prerequisites{}, fmt.Errorf("%w: Terraform %s, the release test/deps/tools.go pins: %w",
			ErrPrerequisite, deps.Terraform.Version, err)
	}
	if version != deps.Terraform.Version {
		return testinfrastructure.Prerequisites{}, fmt.Errorf("%w: Terraform %s, the release test/deps/tools.go pins; %s is %s",
			ErrPrerequisite, deps.Terraform.Version, p.Terraform, version)
	}
	if _, err := os.Stat(filepath.Join(p.Root, "main.tf")); err != nil {
		return testinfrastructure.Prerequisites{}, fmt.Errorf("%w: the services root %s: %w", ErrPrerequisite, p.Root, err)
	}
	if p.VCS != nil {
		if _, err := p.VCS.Section(); err != nil {
			return testinfrastructure.Prerequisites{}, fmt.Errorf("%w: %w", ErrPrerequisite, err)
		}
	}
	return testinfrastructure.Prerequisites{TerraformVersion: version}, nil
}

// errNoOutput stands for a Docker CLI that exited 0 and printed nothing.
var errNoOutput = errors.New("it printed no server version")

func orEmpty(err error) error {
	if err == nil {
		return errNoOutput
	}
	return err
}

// Up writes the run's journal, issues the Gitea TLS fixture, applies the
// services root, waits for the services and records the owned resources.
// Once the journal is written it is returned with any error, so the run
// cleans up whatever was applied.
func (p *Provisioner) Up(ctx context.Context, r testinfrastructure.Run) (journal.Deployment, error) {
	if _, err := os.Lstat(filepath.Join(r.Directory, journal.File)); !errors.Is(err, os.ErrNotExist) {
		return journal.Deployment{}, fmt.Errorf("%w: %s", ErrAdopt, r.Directory)
	}
	j := journal.Deployment{
		Schema: journal.Schema, Owner: r.Owner, HostingEnvironment: r.Suite.HostingEnvironment, CapabilityProfile: r.Suite.ID(), Terraform: p.Terraform,
	}
	if err := journal.Write(r.Directory, &j); err != nil {
		return journal.Deployment{}, fmt.Errorf("deployment journal: %w", err)
	}
	err := p.up(ctx, r, &j)
	return j, err
}

func (p *Provisioner) up(ctx context.Context, r testinfrastructure.Run, j *journal.Deployment) error {
	directory := filepath.Join(r.Directory, PKIDirectory)
	identity := p.identityProvider()
	deploys := p.deploys(r) && !identity
	var front []string
	switch {
	case deploys:
		front = []string{pki.Dex, pki.Server}
	case identity:
		front = []string{pki.Dex}
	}
	if err := pki.Issue(directory, front...); err != nil {
		return fmt.Errorf("services TLS fixture: %w", err)
	}
	pins := Pins()
	vars := Variables{
		PostgresImage: pins["postgres_image"], ObjectStoreImage: pins["objectstore_image"],
		GiteaImage: pins["gitea_image"], K3sImage: pins["k3s_image"],
		Owner: j.Owner, CapabilityProfile: j.CapabilityProfile, PKIDirectory: directory, KubernetesEnabled: p.Cluster != nil,
	}
	if deploys {
		if err := p.Deployed.Prepare(ctx, r, &vars); err != nil {
			return fmt.Errorf("deployed server: %w", err)
		}
	}
	if identity {
		if err := p.prepareIdentityProvider(ctx, r, &vars, j); err != nil {
			return err
		}
	}
	stage, err := p.stage(ctx, r.Directory, j.Terraform, r)
	if err != nil {
		return err
	}
	raw, err := stage.Up(ctx, terraform.Up{Variables: vars, Bound: terraform.Timeout, Output: Output})
	if err != nil {
		return fmt.Errorf("services: %w", err)
	}
	services, err := decodeServices(raw, *j)
	if err != nil {
		return err
	}
	if (services.Kubernetes != nil) != (p.Cluster != nil) {
		return fmt.Errorf("%w: platform %s, and the output has a kubernetes section: %t", ErrOutput, p.Name(), services.Kubernetes != nil)
	}
	switch {
	case identity && (services.Dex == nil || services.Server != nil):
		return fmt.Errorf("%w: Dex alone was applied, and the output has Dex %t and a server %t", ErrOutput, services.Dex != nil, services.Server != nil)
	case !identity && (services.Dex != nil || services.Server != nil) != deploys:
		return fmt.Errorf("%w: capability profile %s, and the output has Dex %t and a server %t", ErrOutput, j.CapabilityProfile, services.Dex != nil, services.Server != nil)
	}
	if err := p.ready(ctx, r, services); err != nil {
		return err
	}
	if deploys {
		section, err := p.Deployed.Start(ctx, r, services)
		if err != nil {
			return fmt.Errorf("deployed server: %w", err)
		}
		p.mu.Lock()
		if p.platforms == nil {
			p.platforms = map[string]deployment.Platform{}
		}
		p.platforms[j.Owner] = section
		p.mu.Unlock()
	}
	if p.Cluster != nil {
		if err := p.Cluster.Ready(ctx, r, services); err != nil {
			return fmt.Errorf("kubernetes: %w", err)
		}
	}
	owned, err := p.Owned(ctx, j.Owner)
	if err != nil {
		return err
	}
	if err := journal.WriteJSON(filepath.Join(r.Directory, ReadinessFile), readiness{Passed: true, Resources: owned}); err != nil {
		return fmt.Errorf("readiness record: %w", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.services == nil {
		p.services = map[string]Services{}
	}
	p.services[j.Owner] = services
	return nil
}

// identityProvider reports whether the root applies Dex alone, for a
// deployment outside the runner.
func (p *Provisioner) identityProvider() bool {
	return p.IdentityProvider != nil && p.Deployed == nil
}

// prepareIdentityProvider has IdentityProvider set the dex variable in v
// and records its issuer in the journal before anything is applied, so
// the run knows which issuer its deployment trusts.
func (p *Provisioner) prepareIdentityProvider(ctx context.Context, r testinfrastructure.Run, v *Variables, j *journal.Deployment) error {
	if err := p.IdentityProvider.Prepare(ctx, r, v); err != nil {
		return fmt.Errorf("%w: %w", ErrIdentityProvider, err)
	}
	if v.Dex == nil {
		return fmt.Errorf("%w set no dex variable", ErrIdentityProvider)
	}
	j.Issuer = v.Dex.Issuer
	if err := journal.Write(r.Directory, j); err != nil {
		return fmt.Errorf("deployment journal: %w", err)
	}
	return nil
}

// deploys reports whether r's capability profile runs against a server the platform
// deploys.
func (*Provisioner) deploys(r testinfrastructure.Run) bool {
	return r.Suite.Target == capabilityprofile.TargetDeployed
}

// readiness is readiness.json: the services passed readiness, and the
// Docker resources then carrying the owner label.
type readiness struct {
	Passed    bool              `json:"passed"`
	Resources journal.Resources `json:"resources"`
}

// decodeServices decodes the services output, refusing an unknown key and
// an output that names another owner or capability profile than the journal's.
func decodeServices(raw json.RawMessage, j journal.Deployment) (Services, error) {
	var s Services
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Services{}, fmt.Errorf("%w: %w", ErrOutput, err)
	}
	if s.Owner != j.Owner || s.CapabilityProfile != j.CapabilityProfile {
		return Services{}, fmt.Errorf("%w names owner %q and capability profile %q, not the journal's", ErrOutput, s.Owner, s.CapabilityProfile)
	}
	return s, nil
}

// stage is the services root as a Terraform stage of the run directory,
// with the Docker host the Docker CLI selects.
func (p *Provisioner) stage(ctx context.Context, directory, executable string, r testinfrastructure.Run) (*terraform.Stage, error) {
	env, err := p.environment(ctx)
	if err != nil {
		return nil, err
	}
	where := r.Suite.ID()
	if where == "" {
		where = string(p.Name())
	}
	return &terraform.Stage{
		Directory: directory, Root: p.Root, Terraform: executable, Name: "services", Where: where,
		Runner: p.runner(), Progress: r.Progress, Redactor: &evidence.Redactor{}, Env: env,
	}, nil
}

// environment is Environ with DOCKER_HOST set to the endpoint of the
// Docker CLI's context when Environ sets none: the provider reads only
// DOCKER_HOST, and Docker Desktop's daemon is reached through its context.
func (p *Provisioner) environment(ctx context.Context) ([]string, error) {
	env := p.environ()
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "DOCKER_HOST="); ok && v != "" {
			return env, nil
		}
	}
	var out bytes.Buffer
	if err := command.Run(ctx, p.runner(), command.Spec{
		Path: p.Docker, Args: []string{"context", "inspect", "--format", "{{.Endpoints.docker.Host}}"},
		Stdout: &out, Bound: dockerBound,
	}); err != nil {
		return nil, fmt.Errorf("the Docker host: %w", err)
	}
	return append(env, "DOCKER_HOST="+strings.TrimSpace(out.String())), nil
}

// Attach returns the services section of the deployment manifest for the
// journal Up returned, and on vcs the vcs section VCS reads.
func (p *Provisioner) Attach(_ context.Context, _ testinfrastructure.Run, j journal.Deployment) (deployment.Manifest, error) {
	p.mu.Lock()
	s, ok := p.services[j.Owner]
	section, deployed := p.platforms[j.Owner]
	p.mu.Unlock()
	if !ok {
		return deployment.Manifest{}, fmt.Errorf("%w: %s", ErrNotUp, j.Owner)
	}
	m := Manifest(s, p.Name())
	if deployed {
		m.Platform = &section
	}
	if p.VCS != nil {
		v, err := p.VCS.Section()
		if err != nil {
			return deployment.Manifest{}, err //nolint:wrapcheck // the section names the problem
		}
		m.VCS = &v
	}
	return m, nil
}

// Manifest is the deployment manifest of the services s, which the
// platform on applied: its services and, on local-k3s-cluster, its cluster.
func Manifest(s Services, on capabilityprofile.Infrastructure) deployment.Manifest {
	return deployment.Manifest{
		Schema: deployment.Schema, Owner: s.Owner, CapabilityProfile: s.CapabilityProfile, DeployedOn: on,
		Services: &deployment.Services{
			CapabilityProfile: s.CapabilityProfile, Postgres: s.Postgres, ObjectStore: s.ObjectStore, Gitea: s.Gitea, Dex: s.Dex,
		},
		Kubernetes: s.Kubernetes,
	}
}

// Diagnostics keeps the run's Terraform log as evidence/terraform.log,
// with the Gitea key, in each form a log can carry it, and every private
// key block redacted, and then the cluster's or the deployed server's
// diagnostics. A run that never ran Terraform keeps no log.
func (p *Provisioner) Diagnostics(ctx context.Context, r testinfrastructure.Run) error {
	err := p.terraformLog(r)
	if p.Cluster != nil {
		err = errors.Join(err, p.Cluster.Diagnostics(ctx, r))
	}
	if p.Deployed != nil && p.deploys(r) {
		err = errors.Join(err, p.Deployed.Diagnostics(ctx, r))
	}
	return err
}

// Finish finishes the deployed server of r once its gherkin feature scenarios have run:
// it offboards the server and copies its coverage into the run's coverage
// directory. A run without one has nothing to finish.
func (p *Provisioner) Finish(ctx context.Context, r testinfrastructure.Run) error {
	if p.Deployed == nil {
		return nil
	}
	if err := p.Deployed.Finish(ctx, r); err != nil {
		return fmt.Errorf("deployed server: %w", err)
	}
	return nil
}

func (p *Provisioner) terraformLog(r testinfrastructure.Run) error {
	raw, err := os.ReadFile(filepath.Join(r.Directory, terraform.LogFile)) //nolint:gosec // the run's own log
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("diagnostics: %w", err)
	}
	redactor := &evidence.Redactor{}
	if key, err := os.ReadFile(filepath.Join(r.Directory, PKIDirectory, pki.Key)); err == nil { //nolint:gosec // the run's own fixture
		redactor.Secret(string(key), PrivateKeyMarker)
	}
	text := evidence.PrivateKeyBlock.ReplaceAllLiteralString(redactor.Redact(string(raw)), PrivateKeyMarker)
	if err := evidence.Publish(r.Directory, terraform.LogFile, text, nil); err != nil {
		return fmt.Errorf("diagnostics: %w", err)
	}
	return nil
}

// Down destroys what the journal in the run directory owns, verifies an
// empty state and no Docker resource carrying the owner label, deletes
// the private inputs once it has, and writes cleanup.json. A run's Down
// refuses a journal of another owner; a Down without one cleans whatever
// owner the journal names.
func (p *Provisioner) Down(ctx context.Context, r testinfrastructure.Run) (journal.Cleanup, error) {
	j, err := journal.Read(r.Directory)
	if err != nil {
		return journal.Cleanup{}, fmt.Errorf("cleanup: %w", err)
	}
	if j.Kind != "" || r.Owner != "" && j.Owner != r.Owner {
		return journal.Cleanup{}, fmt.Errorf("%w: it names owner %s of kind %q", ErrForeign, j.Owner, j.Kind)
	}
	before, err := p.Owned(ctx, j.Owner)
	if err != nil {
		return journal.Cleanup{}, err
	}
	r.Suite.HostingEnvironment, r.Suite.Name = capabilityprofile.SplitID(j.CapabilityProfile)
	r.Owner = j.Owner
	// Offboarding needs the server, which the destroy removes, so a run
	// whose gherkin feature scenarios ended before Finish finishes here.
	finished := p.Finish(ctx, r)
	stage, err := p.stage(ctx, r.Directory, j.Terraform, r)
	if err != nil {
		return journal.Cleanup{}, errors.Join(finished, err)
	}
	destroyed, err := stage.Destroy(ctx, j.Owner, terraform.Timeout)
	if err != nil {
		return journal.Cleanup{}, errors.Join(finished, fmt.Errorf("cleanup: %w", err))
	}
	after, err := p.Owned(ctx, j.Owner)
	if err != nil {
		return journal.Cleanup{}, err
	}
	c := journal.Cleanup{
		Owner: j.Owner, Before: &before, After: &after, EmptyState: &destroyed.EmptyState,
		Passed: destroyed.EmptyState && after.Absent(),
	}
	if c.Passed {
		for _, file := range privateInputs {
			if err := os.Remove(filepath.Join(r.Directory, filepath.FromSlash(file))); err != nil && !errors.Is(err, os.ErrNotExist) {
				return c, fmt.Errorf("cleanup: %w", err)
			}
		}
		if p.Deployed != nil {
			if err := p.Deployed.Remove(ctx, r); err != nil {
				return c, errors.Join(finished, fmt.Errorf("cleanup: %w", err))
			}
		}
		c.PrivateInputsRemoved = true
	}
	if err := journal.WriteJSON(filepath.Join(r.Directory, journal.CleanupFile), c); err != nil {
		return c, errors.Join(finished, fmt.Errorf("cleanup record: %w", err))
	}
	if !c.Passed {
		return c, errors.Join(finished, fmt.Errorf("%w: empty state %t; still labelled %s: containers %v, volumes %v, networks %v",
			ErrAbsence, destroyed.EmptyState, j.Owner, after.Containers, after.Volumes, after.Networks))
	}
	return c, finished
}

// Owned lists the containers, volumes and networks that carry owner's
// label, refusing an owner outside journal.CheckOwner's pattern before any filter
// reaches Docker.
func (p *Provisioner) Owned(ctx context.Context, owner string) (journal.Resources, error) {
	if err := journal.CheckOwner(owner); err != nil {
		return journal.Resources{}, fmt.Errorf("owned resources: %w", err)
	}
	filter := "label=" + journal.OwnerLabel + "=" + owner
	var r journal.Resources
	for _, kind := range []struct {
		args []string
		into *[]string
	}{
		{[]string{"ps", "-aq"}, &r.Containers},
		{[]string{"volume", "ls", "-q"}, &r.Volumes},
		{[]string{"network", "ls", "-q"}, &r.Networks},
	} {
		var out bytes.Buffer
		if err := command.Run(ctx, p.runner(), command.Spec{
			Path: p.Docker, Args: append(kind.args, "--filter", filter), Stdout: &out, Bound: dockerBound,
		}); err != nil {
			return journal.Resources{}, fmt.Errorf("owned resources: %w", err)
		}
		*kind.into = strings.Fields(out.String())
	}
	return r, nil
}
