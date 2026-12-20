package hostedvcsproviders

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// Roots is the directory of the providers' Terraform roots, relative to
// the repository.
const Roots = "test/terraform/hosted-vcs-providers"

// Adapters is the directory of the providers' adapters, whose packages
// hold their source contracts, relative to the repository.
const Adapters = "internal/vcs/internal/adapters"

// The layout of a vcs run directory.
const (
	// RecordFile is the provider's journal beside deployment.json: what
	// the run started, opened and applied, which a cleanup reads.
	RecordFile = "vcs.json"
	// ProviderDirectory holds the provider's private files: what Start
	// writes, the tunnel's session and the Terraform stage.
	ProviderDirectory = "provider"
	// StageDirectory is the provider root's Terraform stage, below
	// ProviderDirectory.
	StageDirectory = "terraform"
	// TunnelDirectory is the quick tunnel's session, below
	// ProviderDirectory.
	TunnelDirectory = "tunnel"
	// HookDirectory holds the gherkin feature scenarios' hook cleanup journals.
	HookDirectory = "hooks"
	// SourcePhase is the source contract's phase and directory.
	SourcePhase = "source"
	// SourceLog is the source contract's log, in its phase's evidence.
	SourceLog = "source-contract.log"
	// TunnelLog and TunnelMetrics are the quick tunnel's cloudflared log and
	// one scrape of its metrics, in the evidence of a failed phase; a
	// tunnel that did not open keeps its log in the run's evidence.
	TunnelLog     = "tunnel-cloudflared.log"
	TunnelMetrics = "tunnel-metrics.txt"
)

// Phases are the feature files a provider's run runs, in order, each on a
// Docker services deployment of its own: the source history checks finish
// before a webhook gherkin feature scenario pushes to main.
var Phases = []string{"sources", "webhooks", "feedback"}

// FeatureFile is the feature file of phase, relative to test/acceptance.
// The source history scenarios share sources.feature with the scenarios
// on a raw Git repository; the webhook and feedback ones have feature
// files of their own, whose Background every target can run.
func FeatureFile(phase string) string {
	if phase == "sources" {
		return "features/vcs/sources.feature"
	}
	return "features/vcs/provider_" + phase + ".feature"
}

// Listener is the port the gherkin feature scenarios' webhook ingress
// listens on, which a tunnel or the Docker bridge reaches.
const Listener = "8765"

// Bounds and retries.
const (
	// ApplyAttempts is how many times the provider's root is planned and
	// applied, or destroyed, when an attempt fails with a transient error.
	ApplyAttempts = 3
	// ApplyBackoff is the wait before the second attempt, doubled before
	// the third.
	ApplyBackoff = 30 * time.Second
	// applyBound bounds one apply or destroy of the provider's root.
	applyBound = 20 * time.Minute
	// sourceBound bounds the source contract.
	sourceBound = 20 * time.Minute
)

// ErrPlatform is returned for what hosted-vcs-providers cannot do.
var ErrPlatform = errors.New("hosted-vcs-providers")

// Settings are what New builds the platform from: infraweave-lab's
// run.root, run.terraform, run.docker and run.version-control-provider.
type Settings struct {
	Services localdockerservices.Settings
	// Provider is the provider a run reaches, as its
	// @version-control-provider: tag's suffix names it.
	Provider string
	// Deployment, when set, is the manifest of the cloud deployment the run
	// is attached to: the provider's webhooks go to its public URL, so no
	// tunnel opens and no Docker services start, and the provider's root
	// is a Stage of the cloud run.
	Deployment *deployment.Manifest
}

// Tunnels opens and stops the run's quick tunnel.
type Tunnels interface {
	// Open opens a quick tunnel to origin with its session in directory,
	// and returns its public URL and what stops it.
	Open(ctx context.Context, directory, origin string) (string, func(context.Context) error, error)
	// Stop stops the session in directory, which another process opened.
	Stop(ctx context.Context, directory string) error
}

// Provisioner runs the vcs-provider-integration capability profile against
// one provider: its root applied for the run, its webhooks reaching the
// run, its source contract, and each feature file on a Docker services
// deployment of its own.
type Provisioner struct {
	// Repository is the repository's root.
	Repository string
	// Provider is the provider a run reaches.
	Provider string
	// Registry holds the providers.
	Registry *Registry
	// Services are the Docker services each phase deploys.
	Services localdockerservices.Settings
	// Terraform and Docker are the executables.
	Terraform, Docker string
	// Commands starts them; nil is command.Exec.
	Commands command.Runner
	// Environ is the run's environment; nil is the process's.
	Environ func() []string
	// Client reaches the providers' APIs; nil is a client with a
	// 30-second timeout.
	Client *http.Client
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Wait waits between retries and polls; nil waits on a timer.
	Wait func(ctx context.Context, d time.Duration) error
	// Tunnels opens the quick tunnel; nil is tunnel.Quick.
	Tunnels Tunnels
	// Reach proves an open quick tunnel's public URL reaches a listener
	// on listen before any webhook points at it; nil is tunnel.Reach's
	// Prove.
	Reach func(ctx context.Context, public, listen string) error
	// RunPhase runs one feature phase on a services platform; nil is
	// acceptancerun.Lab.Run.
	RunPhase func(ctx context.Context, l acceptancerun.Lab, p testinfrastructure.Provisioner, o acceptancerun.Options) (journal.Result, error)
	// Executable returns the path of the infraweave-lab executable each
	// root's seed provisioner runs; nil is os.Executable.
	Executable func() (string, error)
	// Out receives the lines GitHub Actions reads from a step's output:
	// the masks of the values the run treats as secrets.
	Out io.Writer
	// Deployment is Settings.Deployment.
	Deployment *deployment.Manifest
	// Stage is the provider root's stage of the cloud run a run attached
	// to its deployment applies and destroys the root as.
	Stage Stage
	// Profile runs one phase's Go test of a run attached to a cloud
	// deployment against its manifest; nil is acceptancerun.Lab.Profile.
	Profile func(ctx context.Context, l acceptancerun.Lab, o acceptancerun.Options) (journal.Result, error)

	mu       sync.Mutex
	redactor evidence.Redactor
	open     map[string]func(context.Context) error
}

var (
	_ testinfrastructure.Provisioner = (*Provisioner)(nil)
	_ acceptancerun.SuiteRunner      = (*Provisioner)(nil)
)

// New returns the vcs platform of s for the repository at repo, with the
// providers of r.
func New(s Settings, repo string, r *Registry) *Provisioner {
	services := localdockerservices.New(s.Services, repo)
	return &Provisioner{
		Repository: repo, Provider: s.Provider, Registry: r, Services: s.Services, Deployment: s.Deployment,
		Terraform: services.Terraform, Docker: services.Docker,
	}
}

func (p *Provisioner) runner() command.Runner {
	if p.Commands != nil {
		return p.Commands
	}
	return command.Exec{}
}

func (p *Provisioner) environ() []string {
	if p.Environ != nil {
		return p.Environ()
	}
	return os.Environ()
}

func (p *Provisioner) getenv() func(string) string {
	env := map[string]string{}
	for _, kv := range p.environ() {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	return func(k string) string { return env[k] }
}

func (p *Provisioner) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Provisioner) wait(ctx context.Context, d time.Duration) error {
	if p.Wait != nil {
		return p.Wait(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", ErrPlatform, context.Cause(ctx))
	case <-t.C:
		return nil
	}
}

func (p *Provisioner) tunnels() Tunnels {
	if p.Tunnels != nil {
		return p.Tunnels
	}
	return tunnel.Quick{}
}

func (p *Provisioner) reach(ctx context.Context, public, listen string) error {
	if p.Reach != nil {
		return p.Reach(ctx, public, listen)
	}
	return tunnel.Reach{}.Prove(ctx, public, listen) //nolint:wrapcheck // deliver names the tunnel
}

// secret keeps value out of the run's evidence, labelled as a credential,
// and, in GitHub Actions, masks it in the job's log, a line at a time as
// Actions matches them.
func (p *Provisioner) secret(value string) { p.mask(value, "[redacted VCS credential]") }

// tunnelHost is secret for a quick tunnel's URL or host name, labelled as a
// host so a reader of the evidence can tell it from a credential.
func (p *Provisioner) tunnelHost(value string) { p.mask(value, "[redacted tunnel host]") }

func (p *Provisioner) mask(value, label string) {
	if strings.TrimSpace(value) == "" {
		return
	}
	p.mu.Lock()
	p.redactor.Secret(value, label)
	p.mu.Unlock()
	if p.Out != nil && p.getenv()("GITHUB_ACTIONS") == "true" {
		for line := range strings.SplitSeq(value, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				_, _ = fmt.Fprintf(p.Out, "::add-mask::%s\n", line)
			}
		}
	}
}

// credential matches the names of the environment variables a provider
// sets that hold a credential: the rest name users, hosts, paths and
// projects, which the evidence keeps.
var credential = regexp.MustCompile(`(?i)token|password|secret`)

// secrets keeps the credentials of env out of the evidence, as secret
// does.
func (p *Provisioner) secrets(env map[string]string) {
	for k, v := range env {
		if credential.MatchString(k) {
			p.secret(v)
		}
	}
}

func (p *Provisioner) redact(text string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return evidence.PrivateKeyBlock.ReplaceAllLiteralString(p.redactor.Redact(text), evidence.PrivateKeyMarker)
}

// provider returns the provider the run reaches, or ErrProvider.
func (p *Provisioner) provider() (Provider, error) {
	if p.Provider == "" {
		return nil, fmt.Errorf("%w: hosted-vcs-providers reaches the provider --provider names, and none is named (one of %s)",
			ErrProvider, strings.Join(p.Registry.Names(), ", "))
	}
	return p.lookup(p.Provider)
}

// lookup returns the provider called name as the run reaches it: its
// attached form for a run attached to a cloud deployment.
func (p *Provisioner) lookup(name string) (Provider, error) {
	pv, err := p.Registry.Lookup(name)
	if err != nil || !p.attachedRun() {
		return pv, err
	}
	return attachedForm(pv), nil
}

func (p *Provisioner) host(r testinfrastructure.Run, owner string) Host {
	return Host{
		Getenv: p.getenv(), Directory: filepath.Join(r.Directory, ProviderDirectory), Owner: owner,
		Docker: p.Docker, Commands: p.runner(), Client: p.Client, Now: p.now, Wait: p.wait,
		Progress: r.Progress, Secret: p.secret,
	}
}

// Preflight requires a provider whose prerequisites are all set, or one
// the capability profile lists as optional, whose missing prerequisites skip the run
// with ErrSkipped; the provider's Terraform root; what the provider checks
// of its live setup; and the Docker services' prerequisites. A run attached
// to a cloud deployment refuses a provider that runs as a container on the
// runner, lists no provider as optional and starts no Docker services.
func (p *Provisioner) Preflight(ctx context.Context, r testinfrastructure.Run) (testinfrastructure.Prerequisites, error) {
	pv, err := p.provider()
	if err != nil {
		return testinfrastructure.Prerequisites{}, err
	}
	if p.attachedRun() {
		if err := admitAttached(pv, r.Suite.HostingEnvironment); err != nil {
			return testinfrastructure.Prerequisites{}, err
		}
	}
	spec := pv.Spec()
	getenv := p.getenv()
	for _, q := range spec.Prerequisites {
		if q.Secret {
			p.secret(getenv(q.Env))
		}
	}
	if err := spec.Admit(getenv, r.Suite.OptionalVersionControlProviders); err != nil {
		return testinfrastructure.Prerequisites{}, err
	}
	if _, err := os.Stat(filepath.Join(p.root(spec), "main.tf")); err != nil {
		return testinfrastructure.Prerequisites{}, fmt.Errorf("%w: %s's Terraform root: %w", ErrPrerequisite, spec.Name, err)
	}
	if err := pv.Check(ctx, p.host(r, "")); err != nil {
		return testinfrastructure.Prerequisites{}, fmt.Errorf("%w: %s: %w", ErrPrerequisite, spec.Name, err)
	}
	if p.attachedRun() {
		return testinfrastructure.Prerequisites{}, nil
	}
	required := r
	required.Suite.OptionalVersionControlProviders = nil
	pre, err := p.services(nil).Preflight(ctx, required)
	if err != nil {
		return testinfrastructure.Prerequisites{}, fmt.Errorf("the Docker services: %w", err)
	}
	return pre, nil
}

func (p *Provisioner) root(spec Spec) string {
	return filepath.Join(p.Repository, filepath.FromSlash(Roots), spec.Name)
}

// services is the Docker services platform of one phase, whose manifest
// carries section when it is set.
func (p *Provisioner) services(section *deployment.VCS) *localdockerservices.Provisioner {
	s := localdockerservices.New(p.Services, p.Repository)
	s.Runner = p.Commands
	s.Environ = p.Environ
	if section != nil {
		s.VCS = fixedSection(*section)
	}
	return s
}

// fixedSection is a vcs section the platform prepared.
type fixedSection deployment.VCS

func (f fixedSection) Section() (deployment.VCS, error) {
	v := deployment.VCS(f)
	if err := v.Validate(); err != nil {
		return v, fmt.Errorf("%w: %w", ErrPlatform, err)
	}
	return v, nil
}

// Up refuses: a vcs run deploys the Docker services once for each feature
// file, so only run provisions it.
func (p *Provisioner) Up(context.Context, testinfrastructure.Run) (journal.Deployment, error) {
	return journal.Deployment{}, fmt.Errorf(
		"%w provisions a Docker services deployment for each feature file as it runs it, so only run provisions it: infraweave-lab run --hosting-environment local-machine "+
			"--capability-profile vcs-provider-integration --version-control-provider <provider>",
		ErrPlatform,
	)
}

// Attach refuses, as Up does.
func (p *Provisioner) Attach(context.Context, testinfrastructure.Run, journal.Deployment) (deployment.Manifest, error) {
	return deployment.Manifest{}, fmt.Errorf("%w hands each feature file's deployment its own manifest", ErrPlatform)
}

// Diagnostics keeps the provider root's Terraform log as
// evidence/terraform.log, with every value the run treats as a secret and
// every private key block redacted. A run that never ran Terraform keeps
// no log.
func (p *Provisioner) Diagnostics(_ context.Context, r testinfrastructure.Run) error {
	log := filepath.Join(p.stageDirectory(r), terraform.LogFile)
	raw, err := os.ReadFile(log) //nolint:gosec // the run's own log
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("diagnostics: %w", err)
	}
	if err := evidence.Publish(r.Directory, terraform.LogFile, p.redact(string(raw)), nil); err != nil {
		return fmt.Errorf("diagnostics: %w", err)
	}
	return nil
}

// record is the provider's journal, RecordFile: what the run started,
// opened and applied, each written before it happens.
type record struct {
	Provider string `json:"provider"`
	// Suffix ends the run's repository names.
	Suffix string `json:"suffix"`
	// Started is set before the provider starts anything on the runner.
	Started bool `json:"started"`
	// Delivering is set before the webhook path opens.
	Delivering bool `json:"delivering"`
	// PublicURL is where the provider delivers the run's webhooks.
	PublicURL string `json:"publicUrl,omitempty"`
	// Applying is set before the root is first applied.
	Applying bool `json:"applying"`
	// Phases are the phases whose directories the run created.
	Phases []string `json:"phases,omitempty"`
}

func writeRecord(dir string, r *record) error {
	if err := journal.WriteJSON(filepath.Join(dir, RecordFile), r); err != nil {
		return fmt.Errorf("the provider's journal: %w", err)
	}
	return nil
}

func readRecord(dir string) (*record, error) {
	var r record
	if err := journal.ReadJSON(filepath.Join(dir, RecordFile), &r); err != nil {
		return nil, fmt.Errorf("the provider's journal: %w", err)
	}
	return &r, nil
}

// suffix ends the run's repository names: the Unix time and the run,
// GITHUB_RUN_ID in Actions and otherwise the owner's first characters. A
// run attached to a cloud deployment always takes the owner's: the cloud
// deployments of one workflow run share its GITHUB_RUN_ID and reach the
// same provider at once.
func (p *Provisioner) suffix(owner string) string {
	run := p.getenv()("GITHUB_RUN_ID")
	if run == "" || p.attachedRun() {
		run = strings.TrimPrefix(owner, "iw-lab-")
		run = run[:min(12, len(run))]
	}
	return fmt.Sprintf("%d-%s", p.now().Unix(), run)
}

// stage is the provider root's Terraform stage in the run directory, with
// its environment: the run's, the provider's and Terraform's own.
func (p *Provisioner) stage(r testinfrastructure.Run, pv Provider, env map[string]string) *terraform.Stage {
	spec := pv.Spec()
	base := p.environ()
	for _, k := range slices.Sorted(maps.Keys(env)) {
		base = append(base, k+"="+env[k])
	}
	return &terraform.Stage{
		Directory: filepath.Join(r.Directory, ProviderDirectory, StageDirectory), Root: p.root(spec),
		Terraform: p.Terraform, Name: "repositories", Where: spec.Name, Runner: p.runner(),
		Progress: r.Progress, Redactor: &p.redactor, Env: base,
	}
}

// variables are the root's variables: the owner, the suffix, the
// executable that seeds each repository and, for a root that sets
// repository hooks, none.
func (p *Provisioner) variables(pv Provider, owner, suffix string) (map[string]any, error) {
	executable := os.Executable
	if p.Executable != nil {
		executable = p.Executable
	}
	lab, err := executable()
	if err != nil {
		return nil, fmt.Errorf("the infraweave-lab executable that seeds the repositories: %w", err)
	}
	v := map[string]any{"owner": owner, "suffix": suffix, "lab_executable": lab}
	if _, app := pv.(AppHook); !app {
		v["hook_url"], v["hook_secret"] = "", ""
	}
	return v, nil
}
