package dockerservices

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
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// DefaultRoot is the services root, relative to the repository, that a run
// applies unless its settings name another.
const DefaultRoot = "test/terraform/dockerservices"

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
	"pki/gitea-key.pem", "pki/kubernetes.json", "pki/kubernetes-key.pem",
	"pki/kubernetes-cert.pem", "pki/kubernetes-ca.pem", terraform.PlanFile, terraform.StateFile + ".backup",
	PKIDirectory + "/" + pki.DexKey, PKIDirectory + "/" + pki.ServerKey,
	PKIDirectory + "/" + dexConfigFile, PKIDirectory + "/" + serverConfigFile,
	PKIDirectory + "/" + serverKEKFile,
}

var (
	// ErrPrerequisite is returned by Preflight, naming the prerequisite
	// that is missing.
	ErrPrerequisite = errors.New("missing prerequisite")
	// ErrAdopt is returned for a run directory that already holds a
	// journal; an existing deployment is never adopted.
	ErrAdopt = errors.New("the run directory already holds a deployment journal; an existing deployment is never adopted")
	// ErrOutput is returned for a services output that does not decode or
	// names another owner or suite.
	ErrOutput = errors.New("the services output")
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

// Platform applies the services root for a run and removes it.
type Platform struct {
	repository string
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
	// Cluster, when set, makes this the kubecluster platform: the root
	// applies the k3s cluster beside the services, and Cluster waits for
	// it and diagnoses it.
	Cluster Cluster

	mu       sync.Mutex
	services map[string]Services
	deployed map[string]*deployedRun
	dexLogs  map[string]*evidence.Redactor
}

var _ platform.Platform = (*Platform)(nil)

// Cluster is what the kubecluster platform adds to the services: the k3s
// cluster the root applies beside them.
type Cluster interface {
	// Ready waits for the cluster of the services s Up applied for r.
	Ready(ctx context.Context, r platform.Run, s Services) error
	// Diagnostics retains the cluster's evidence after a failed run.
	Diagnostics(ctx context.Context, r platform.Run) error
}

// Name is the platform this is: kubecluster with a Cluster, else
// dockerservices.
func (p *Platform) Name() suite.Platform {
	if p.Cluster != nil {
		return suite.PlatformKubeCluster
	}
	return suite.PlatformDockerServices
}

// New returns the platform of s for the repository at repo.
func New(s Settings, repo string) *Platform {
	p := &Platform{repository: repo, Root: s.Root, Terraform: s.Terraform, Docker: s.Docker}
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

func (p *Platform) runner() command.Runner {
	if p.Runner != nil {
		return p.Runner
	}
	return command.Exec{}
}

func (p *Platform) environ() []string {
	if p.Environ != nil {
		return p.Environ()
	}
	return os.Environ()
}

// Services is the services root's output: what it applied for the owner
// and suite it names.
type Services struct {
	Schema      int                            `json:"schema"`
	Owner       string                         `json:"owner"`
	Suite       string                         `json:"batch"`
	Postgres    deployment.DeployedPostgres    `json:"postgres"`
	ObjectStore deployment.DeployedObjectStore `json:"objectstore"`
	Gitea       deployment.DeployedGitea       `json:"gitea"`
	Dex         *deployment.DeployedDex        `json:"dex,omitempty"`
	Server      *serverOutput                  `json:"server,omitempty"`
	Kubernetes  *deployment.DeployedKubernetes `json:"kubernetes,omitempty"`
}

// Variables are the services root's variables: the image pins of
// test/deps, the owner and suite every resource is labelled with, and the
// directory of the Gitea TLS fixture.
type Variables struct {
	PostgresImage     string           `json:"postgres_image"`    //nolint:tagliatelle // the root's variable
	ObjectStoreImage  string           `json:"objectstore_image"` //nolint:tagliatelle // the root's variable
	GiteaImage        string           `json:"gitea_image"`       //nolint:tagliatelle // the root's variable
	K3sImage          string           `json:"k3s_image"`         //nolint:tagliatelle // the root's variable
	Owner             string           `json:"owner"`
	Suite             string           `json:"batch"`
	PKIDirectory      string           `json:"pki_directory"`      //nolint:tagliatelle // the root's variable
	KubernetesEnabled bool             `json:"kubernetes_enabled"` //nolint:tagliatelle // the root's variable
	Dex               *dexVariables    `json:"dex,omitempty"`
	Server            *serverVariables `json:"server,omitempty"`
}

// Pins are the service images the root runs, by their variable names.
func Pins() map[string]string {
	return map[string]string{
		"postgres_image": deps.ImagePostgres, "objectstore_image": deps.ImageObjectStore,
		"gitea_image": deps.ImageGitea, "k3s_image": deps.ImageK3s,
	}
}

// Preflight requires a suite that declares nothing optional, a reachable
// Docker daemon, the Terraform release test/deps pins and the services
// root, and returns that Terraform's version.
func (p *Platform) Preflight(ctx context.Context, r platform.Run) (platform.Prerequisites, error) {
	if len(r.Suite.Optional) > 0 {
		return platform.Prerequisites{}, fmt.Errorf("%w: suite %s declares optional providers %v, and nothing on platform %s is optional",
			ErrPrerequisite, r.Suite.Name, r.Suite.Optional, p.Name())
	}
	var out bytes.Buffer
	if err := command.Run(ctx, p.runner(), command.Spec{
		Path: p.Docker, Args: []string{"version", "--format", "{{.Server.Version}}"}, Stdout: &out, Bound: dockerBound,
	}); err != nil || strings.TrimSpace(out.String()) == "" {
		return platform.Prerequisites{}, fmt.Errorf("%w: Docker: %s cannot reach a daemon: %w", ErrPrerequisite, p.Docker, orEmpty(err))
	}
	version, err := terraform.Version(ctx, p.runner(), p.Terraform)
	if err != nil {
		return platform.Prerequisites{}, fmt.Errorf("%w: Terraform %s, the release test/deps/tools.go pins: %w",
			ErrPrerequisite, deps.Terraform.Version, err)
	}
	if version != deps.Terraform.Version {
		return platform.Prerequisites{}, fmt.Errorf("%w: Terraform %s, the release test/deps/tools.go pins; %s is %s",
			ErrPrerequisite, deps.Terraform.Version, p.Terraform, version)
	}
	if _, err := os.Stat(filepath.Join(p.Root, "main.tf")); err != nil {
		return platform.Prerequisites{}, fmt.Errorf("%w: the services root %s: %w", ErrPrerequisite, p.Root, err)
	}
	return platform.Prerequisites{TerraformVersion: version}, nil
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
func (p *Platform) Up(ctx context.Context, r platform.Run) (journal.Deployment, error) {
	return p.start(ctx, r, nil)
}

func (p *Platform) start(ctx context.Context, r platform.Run, dex *DexFixture) (journal.Deployment, error) {
	if _, err := os.Lstat(filepath.Join(r.Directory, journal.File)); !errors.Is(err, os.ErrNotExist) {
		return journal.Deployment{}, fmt.Errorf("%w: %s", ErrAdopt, r.Directory)
	}
	j := journal.Deployment{Schema: journal.Schema, Owner: r.Owner, Suite: r.Suite.Name, Terraform: p.Terraform}
	if err := journal.Write(r.Directory, &j); err != nil {
		return journal.Deployment{}, fmt.Errorf("deployment journal: %w", err)
	}
	return j, p.up(ctx, r, j, dex)
}

func (p *Platform) up(ctx context.Context, r platform.Run, j journal.Deployment, dex *DexFixture) error {
	directory := filepath.Join(r.Directory, PKIDirectory)
	pins := Pins()
	vars := Variables{
		PostgresImage: pins["postgres_image"], ObjectStoreImage: pins["objectstore_image"],
		GiteaImage: pins["gitea_image"], K3sImage: pins["k3s_image"],
		Owner: j.Owner, Suite: j.Suite, PKIDirectory: directory, KubernetesEnabled: p.Cluster != nil,
	}
	if dex != nil {
		p.mu.Lock()
		if p.dexLogs == nil {
			p.dexLogs = make(map[string]*evidence.Redactor)
		}
		p.dexLogs[j.Owner] = dex.Redactor
		p.mu.Unlock()
		configured, err := dex.prepare(directory)
		if err != nil {
			return err
		}
		vars.Dex = configured
	} else if r.Suite.Target == suite.TargetDeployed {
		if err := p.prepareDeployed(ctx, r, &vars); err != nil {
			return err
		}
	} else if err := pki.Issue(directory); err != nil {
		return fmt.Errorf("services TLS fixture: %w", err)
	}
	stage, err := p.stage(ctx, r.Directory, j.Terraform, r)
	if err != nil {
		return err
	}
	stage.Redactor = p.logRedactor(j.Owner)
	raw, err := stage.Up(ctx, terraform.Up{
		Variables: vars,
		Bound:     terraform.Timeout, Output: Output,
	})
	if err != nil {
		return fmt.Errorf("services: %w", err)
	}
	services, err := decodeServices(raw, j)
	if err != nil {
		return err
	}
	if dex != nil && (services.Dex == nil || services.Dex.Issuer != dex.Issuer) {
		return fmt.Errorf("%w: runner Dex must report its configured issuer", ErrOutput)
	}
	if (services.Kubernetes != nil) != (p.Cluster != nil) {
		return fmt.Errorf("%w: platform %s, and the output has a kubernetes section: %t", ErrOutput, p.Name(), services.Kubernetes != nil)
	}
	if err := p.ready(ctx, r, services); err != nil {
		return err
	}
	if d := p.deployedFor(j.Owner); d != nil {
		if err := p.startDeployed(ctx, r, d, services); err != nil {
			return err
		}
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

// readiness is readiness.json: the services passed readiness, and the
// Docker resources then carrying the owner label.
type readiness struct {
	Passed    bool              `json:"passed"`
	Resources journal.Resources `json:"resources"`
}

// decodeServices decodes the services output, refusing an unknown key and
// an output that names another owner or suite than the journal's.
func decodeServices(raw json.RawMessage, j journal.Deployment) (Services, error) {
	var s Services
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Services{}, fmt.Errorf("%w: %w", ErrOutput, err)
	}
	if s.Owner != j.Owner || s.Suite != j.Suite {
		return Services{}, fmt.Errorf("%w names owner %q and suite %q, not the journal's", ErrOutput, s.Owner, s.Suite)
	}
	return s, nil
}

// stage is the services root as a Terraform stage of the run directory,
// with the Docker host the Docker CLI selects.
func (p *Platform) stage(ctx context.Context, directory, executable string, r platform.Run) (*terraform.Stage, error) {
	env, err := p.environment(ctx)
	if err != nil {
		return nil, err
	}
	where := r.Suite.Name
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
func (p *Platform) environment(ctx context.Context) ([]string, error) {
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
// journal Up returned.
func (p *Platform) Attach(_ context.Context, j journal.Deployment) (deployment.Deployment, error) {
	p.mu.Lock()
	s, ok := p.services[j.Owner]
	p.mu.Unlock()
	if !ok {
		return deployment.Deployment{}, fmt.Errorf("%w: %s", ErrNotUp, j.Owner)
	}
	manifest := Manifest(s, p.Name())
	if d := p.deployedFor(j.Owner); d != nil {
		section := d.section()
		manifest.Platform = &section
	}
	return manifest, nil
}

// Manifest is the deployment manifest of the services s, which the
// platform on applied: its services and, on kubecluster, its cluster.
func Manifest(s Services, on suite.Platform) deployment.Deployment {
	return deployment.Deployment{
		Schema: deployment.DeploymentSchema, Owner: s.Owner, Suite: s.Suite, DeployedOn: on,
		Services:   &deployment.Services{Postgres: s.Postgres, ObjectStore: s.ObjectStore, Gitea: s.Gitea, Dex: s.Dex},
		Kubernetes: s.Kubernetes,
	}
}

// Diagnostics keeps the run's Terraform log as evidence/terraform.log,
// with the Gitea key, in each form a log can carry it, and every private
// key block redacted, and then the cluster's diagnostics. A run that never
// ran Terraform keeps no log.
func (p *Platform) Diagnostics(ctx context.Context, r platform.Run) error {
	err := p.terraformLog(r)
	if p.Cluster != nil {
		err = errors.Join(err, p.Cluster.Diagnostics(ctx, r))
	}
	return err
}

func (p *Platform) terraformLog(r platform.Run) error {
	raw, err := os.ReadFile(filepath.Join(r.Directory, terraform.LogFile)) //nolint:gosec // the run's own log
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("diagnostics: %w", err)
	}
	redactor := p.logRedactor(r.Owner)
	if key, err := os.ReadFile(filepath.Join(r.Directory, PKIDirectory, pki.Key)); err == nil { //nolint:gosec // the run's own fixture
		redactor.Secret(string(key), PrivateKeyMarker)
	}
	text := evidence.PrivateKeyBlock.ReplaceAllLiteralString(redactor.Redact(string(raw)), PrivateKeyMarker)
	if err := evidence.Publish(r.Directory, terraform.LogFile, text, nil); err != nil {
		return fmt.Errorf("diagnostics: %w", err)
	}
	return nil
}

func (p *Platform) logRedactor(owner string) *evidence.Redactor {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d := p.deployed[owner]; d != nil {
		return &d.redactor
	}
	if redactor := p.dexLogs[owner]; redactor != nil {
		return redactor
	}
	return &evidence.Redactor{}
}

// Down destroys what the journal in the run directory owns, verifies an
// empty state and no Docker resource carrying the owner label, deletes
// the private inputs once it has, and writes cleanup.json. A run's Down
// refuses a journal of another owner; a Down without one cleans whatever
// owner the journal names.
func (p *Platform) Down(ctx context.Context, r platform.Run) (journal.Cleanup, error) {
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
	r.Suite.Name = j.Suite
	stage, err := p.stage(ctx, r.Directory, j.Terraform, r)
	if err != nil {
		return journal.Cleanup{}, err
	}
	var deployedErr error
	stage.Redactor = p.logRedactor(j.Owner)
	d := p.deployedFor(j.Owner)
	if d != nil {
		deployedErr = p.finishDeployed(ctx, r, d)
	}
	destroyed, err := stage.Destroy(ctx, j.Owner, terraform.Timeout)
	if err != nil {
		return journal.Cleanup{}, errors.Join(deployedErr, fmt.Errorf("cleanup: %w", err))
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
		if d != nil || j.Suite == "deployed" {
			deployedErr = errors.Join(deployedErr, p.removeServerImage(ctx, j.Owner))
			if err := os.RemoveAll(filepath.Join(r.Directory, keyDirectory)); err != nil {
				deployedErr = errors.Join(deployedErr, fmt.Errorf("remove deployed tenant key files: %w", err))
			}
		}
		for _, file := range privateInputs {
			if err := os.Remove(filepath.Join(r.Directory, filepath.FromSlash(file))); err != nil && !errors.Is(err, os.ErrNotExist) {
				return c, fmt.Errorf("cleanup: %w", err)
			}
		}
		c.PrivateInputsRemoved = true
		p.mu.Lock()
		delete(p.deployed, j.Owner)
		delete(p.services, j.Owner)
		delete(p.dexLogs, j.Owner)
		p.mu.Unlock()
	}
	if err := journal.WriteJSON(filepath.Join(r.Directory, journal.CleanupFile), c); err != nil {
		return c, fmt.Errorf("cleanup record: %w", err)
	}
	if !c.Passed {
		return c, fmt.Errorf("%w: empty state %t; still labelled %s: containers %v, volumes %v, networks %v",
			ErrAbsence, destroyed.EmptyState, j.Owner, after.Containers, after.Volumes, after.Networks)
	}
	return c, deployedErr
}

// Owned lists the containers, volumes and networks that carry owner's
// label, refusing an owner outside the lab's pattern before any filter
// reaches Docker.
func (p *Platform) Owned(ctx context.Context, owner string) (journal.Resources, error) {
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
