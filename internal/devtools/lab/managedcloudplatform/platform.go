package managedcloudplatform

import (
	"net/http"
	"os"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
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
	// Client reaches Dex's issuer as the internet reaches it; nil is a
	// client that trusts the system's roots.
	Client *http.Client
	// DiscoveryBound bounds the wait for Dex's discovery document through
	// the tunnel; zero is DiscoveryBound.
	DiscoveryBound time.Duration
	// Poll is the interval between discovery requests; zero is Poll.
	Poll time.Duration
}

// The defaults of the Platform's bounds.
const (
	// DiscoveryBound bounds the wait for Dex's discovery document.
	DiscoveryBound = 2 * time.Minute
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

func (p *Platform) tunnel() Tunnel {
	if p.Tunnel != nil {
		return p.Tunnel
	}
	return tunnel.Quick{}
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
