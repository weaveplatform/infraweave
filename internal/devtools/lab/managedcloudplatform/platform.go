package managedcloudplatform

import (
	"context"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

// Platform is the managed cloud platform: what a run that hosts the
// platform in a cloud starts on the runner and in the clouds.
type Platform struct {
	// Root is the repository's root, which the runner's services root is
	// relative to.
	Root string
	// Terraform and Docker are the executables; empty is terraform and
	// docker on the PATH.
	Terraform, Docker string
	// Commands starts Terraform and Docker; nil is command.Exec.
	Commands command.Runner
	// Environ is the environment Terraform starts from; nil is the
	// process's.
	Environ func() []string
	// Tunnel opens the run's quick tunnel; nil is tunnel.Quick.
	Tunnel Tunnel
	// Reached proves that the tunnel at public carries a request to the
	// origin it was opened to, whose server answers with the handler serve
	// is given; nil is tunnel.Reach within TunnelReachBound.
	Reached func(ctx context.Context, public string, serve func(http.Handler)) error
	// Client reaches Dex's issuer as the internet reaches it; nil is a
	// client that trusts the system's roots.
	Client *http.Client
	// DiscoveryBound bounds the wait for Dex's discovery document through
	// the tunnel; zero is DiscoveryBound.
	DiscoveryBound time.Duration
	// Poll is the interval between discovery requests; zero is Poll.
	Poll time.Duration
	// Git is the git executable that reads the module revision; empty is
	// git on the PATH.
	Git string
	// Providers are the cloud providers, one per cloud; nil registers
	// none, so every cloud reports that it has no provider.
	Providers *provider.Registry
	// Settings are the run's inputs and release pins.
	Settings Settings
	// Environment returns a hosting environment's environment.yaml; nil
	// reads the committed catalogue.
	Environment func(name string) (capabilityprofile.Environment, error)
	// ReadInputs reads one cloud's inputs file; nil is inputs.Read.
	ReadInputs func(path, cloud string, hosting bool, keys []provider.Key) (inputs.Cloud, error)
	// Resolver resolves the hosting environment's DNS zone; nil is
	// PublicNameServers' public resolvers.
	Resolver Resolver
	// Store opens the run state store; nil means no store is configured,
	// and the run state check has nothing to probe.
	Store func(ctx context.Context) (StateProbe, error)
	// Lookup finds an executable on the PATH; nil is exec.LookPath.
	Lookup func(name string) (string, error)
	// Prerequisites are the prerequisites by name; nil is Registered().
	Prerequisites map[string]Prerequisite
	// Getenv reads the run's environment; nil is os.Getenv.
	Getenv func(string) string
	// Onboarder waits for, onboards and offboards the hosting deployment;
	// nil is the onboard package.
	Onboarder Onboarder
	// Kube starts kubectl against each worker cluster; nil is Commands.
	Kube command.Runner
	// ClusterReachBound bounds the wait for a verified TLS handshake with
	// each worker cluster's API; zero is ClusterReachBound.
	ClusterReachBound time.Duration
	// PoolNodeBound bounds the wait for a Ready node of the pool of a
	// cloud that is a provider.PoolNodeWaiter, and PoolNodePoll spaces its
	// listings; zero is PoolNodeBound and kube.NodePoll.
	PoolNodeBound, PoolNodePoll time.Duration
	// SourcesBound bounds the wait for the run's sources repository to read
	// present, and SourcesPoll spaces its reads; zero is SourcesBound and
	// SourcesPoll.
	SourcesBound, SourcesPoll time.Duration
	// AuditBound bounds the wait for the audit records of the proven
	// credential federation combinations; zero is AuditBound.
	AuditBound time.Duration
	// AuditInterval is the pause between two reads of the audit records;
	// zero is AuditInterval.
	AuditInterval time.Duration
	// RunState is the run-state store a teardown destroys through: it
	// gives each stage its backend and keeps the state each destroy
	// leaves. Down fails without one.
	RunState runstate.Store
	// RunStateRole is the IAM role the run-state store assumes, empty for a
	// store that assumes none. Its ARN names an account the journal does not,
	// so evidence redacts it.
	RunStateRole string
	// Externals read back what a run owns outside the clouds; nil is the
	// GitHub repository reader.
	Externals []External
	// AppHooks builds the client of the hosting environment's test GitHub
	// App through which a teardown parks a webhook a gherkin feature scenario left
	// leased; nil is githubapp.NewAppHooks.
	AppHooks githubapp.Hooks
	// VersionControlProviders run the vcs-provider-integration capability
	// profile's providers against the deployment; nil runs none, and a run
	// that selects the profile fails its preflight.
	VersionControlProviders VersionControlProviders
	// Definition returns a capability profile of a hosting environment;
	// nil reads the committed catalogue.
	Definition func(hostingEnvironment, name string) (capabilityprofile.Definition, error)
	// Now is the clock Up's deadline and a whole run's gates read; nil is
	// time.Now.
	Now func() time.Time
	// NewOwner names a whole run's owner; nil is journal.NewOwner.
	NewOwner func() string

	// secrets generates the run's credentials into a directory; nil is
	// generateSecrets. It is the seam by which tests that assert nothing
	// about the hashes skip the PBKDF2 and bcrypt work.
	secrets func(directory string) (Secrets, error)
	// runStateOpener opens the run-state store Settings name with an
	// environment; nil is runstate.Open. It is the seam by which a test
	// reads the environment the store signs in with.
	runStateOpener func(ctx context.Context, uri, role, region string, environ []string) (runstate.Store, error)

	// running holds, by owner, the identity provider each run this
	// process hosted started, which its teardown stops.
	running sync.Map
	// hosted holds, by owner, the onboarding configuration of each
	// deployment this process hosted, which a whole run's health gate
	// waits for again.
	hosted sync.Map

	mu sync.Mutex
	// attached holds the services section of each run whose identity
	// provider this process started, by owner, for Attach.
	attached map[string]deployment.Services
}

// The defaults of the Platform's bounds.
const (
	// DiscoveryBound bounds the wait for Dex's discovery document.
	DiscoveryBound = 2 * time.Minute
	// TunnelAttempts is how many quick tunnels a run opens before it gives
	// up on one that carries requests, and TunnelReachBound how long each
	// has to. Some quick tunnels' names never appear in public DNS, however
	// long they are waited for, and a new tunnel has a new name.
	TunnelAttempts   = 3
	TunnelReachBound = 5 * time.Minute
	// Poll is the interval between discovery requests.
	Poll = time.Second
	// discoveryRequestBound bounds one discovery request.
	discoveryRequestBound = 10 * time.Second
)

// services is the runner's services root, applied with p's executables.
func (p *Platform) services() *localdockerservices.Provisioner {
	s := localdockerservices.New(localdockerservices.Settings{Terraform: p.Terraform, Docker: p.Docker}, p.Root)
	s.Runner = p.Commands
	s.Environ = p.Environ
	return s
}

// generateSecrets generates the run's credentials into directory.
func (p *Platform) generateSecrets(directory string) (Secrets, error) {
	if p.secrets != nil {
		return p.secrets(directory)
	}
	return generateSecrets(directory)
}

func (p *Platform) tunnel() Tunnel {
	if p.Tunnel != nil {
		return p.Tunnel
	}
	return tunnel.Quick{}
}

func (p *Platform) reached(ctx context.Context, public string, serve func(http.Handler)) error {
	if p.Reached != nil {
		return p.Reached(ctx, public, serve)
	}
	return tunnel.Reach{Client: p.Client, Bound: TunnelReachBound}.ProveServed(ctx, public, serve) //nolint:wrapcheck // the caller names the tunnel
}

func (p *Platform) client() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return &http.Client{Timeout: discoveryRequestBound}
}

func (p *Platform) discoveryBound() time.Duration {
	if p.DiscoveryBound > 0 {
		return p.DiscoveryBound
	}
	return DiscoveryBound
}

func (p *Platform) poll() time.Duration {
	if p.Poll > 0 {
		return p.Poll
	}
	return Poll
}

// mkdirPrivate creates directory, readable by its owner alone.
func mkdirPrivate(directory string) error {
	return os.Mkdir(directory, 0o700) //nolint:wrapcheck // the error names the directory
}

// attach records the services section of the run owner, which Attach
// builds the manifest's services from.
func (p *Platform) attach(owner string, s deployment.Services) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.attached == nil {
		p.attached = map[string]deployment.Services{}
	}
	p.attached[owner] = s
}

func (p *Platform) attachedServices(owner string) (deployment.Services, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.attached[owner]
	return s, ok
}
