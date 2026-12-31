package hostedchatservices

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// ErrPlatform is returned for what hosted-chat-services cannot do.
var ErrPlatform = errors.New("hosted-chat-services")

// Settings are what New builds the platform from: infraweave-lab's run.root,
// run.terraform, run.docker and run.chat-service.
type Settings struct {
	Services localdockerservices.Settings
	// Service is the chat service a run reaches, as its @chat-service: tag's
	// suffix names it.
	Service string
}

// Provisioner runs the chat-service-integration capability profile against
// one chat service.
type Provisioner struct {
	// Service is the service a run reaches, and Registry holds them all.
	Service  string
	Registry *Registry
	// Environ is the run's environment; nil is the process's.
	Environ func() []string
	// Client reaches the services; nil is a client with a one-minute timeout.
	Client *http.Client
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Wait waits for a service's rate limit; nil waits on a timer.
	Wait func(ctx context.Context, d time.Duration) error
	// Docker is the platform of the run's Docker services, whose manifest
	// carries chat; nil is localdockerservices.
	Docker func(chat *deployment.Chat) testinfrastructure.Provisioner
	// Out receives the lines GitHub Actions reads from a step's output: the
	// masks of what the run publishes nowhere.
	Out io.Writer

	mu sync.Mutex
	// redactor replaces credentials and identifiers, and names what people
	// call the workspace and the member.
	redactor, names evidence.Redactor
}

var (
	_ testinfrastructure.Provisioner = (*Provisioner)(nil)
	_ acceptancerun.SuiteRunner      = (*Provisioner)(nil)
)

// New returns the platform of s for the repository at repo, with the
// services of r.
func New(s Settings, repo string, r *Registry) *Provisioner {
	p := &Provisioner{Service: s.Service, Registry: r}
	p.Docker = func(chat *deployment.Chat) testinfrastructure.Provisioner {
		d := localdockerservices.New(s.Services, repo)
		d.Chat = chat
		d.Environ = func() []string { return p.withoutSettings(p.environ()) }
		return d
	}
	return p
}

func (p *Provisioner) environ() []string {
	if p.Environ != nil {
		return p.Environ()
	}
	return os.Environ()
}

func (p *Provisioner) getenv(name string) string {
	value := ""
	for _, kv := range p.environ() {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			value = v
		}
	}
	return value
}

// withoutSettings is environ without any service's settings, for the
// commands a run starts: the test process, the server under test and
// Terraform reach the service only through the relay.
func (p *Provisioner) withoutSettings(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(p.Registry.Services(), func(s Service) bool {
			return slices.ContainsFunc(s.Spec().Prerequisites, func(q Prerequisite) bool { return q.Env == name })
		})
	})
}

func (p *Provisioner) host() Host {
	h := Host{Getenv: p.getenv, Client: p.Client, Now: p.Now, Wait: p.Wait, Secret: func(value string) { p.private(value, "credential") }, Identifier: p.private}
	if h.Client == nil {
		h.Client = &http.Client{Timeout: time.Minute}
	}
	if h.Now == nil {
		h.Now = time.Now
	}
	if h.Wait == nil {
		h.Wait = wait
	}
	return h
}

func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", ErrPlatform, context.Cause(ctx))
	case <-t.C:
		return nil
	}
}

// private keeps value out of every record of the run, which has what it is
// in its place, and, in GitHub Actions, out of the job's log.
func (p *Provisioner) private(value, what string) {
	if value == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.redactor.Secret(value, "["+what+"]")
	if p.Out != nil && p.getenv("GITHUB_ACTIONS") == "true" {
		_, _ = fmt.Fprintf(p.Out, "::add-mask::%s\n", value)
	}
}

// keepOut keeps what t names out of what the run publishes.
func (p *Provisioner) keepOut(t Target) {
	for _, i := range t.Identifiers {
		p.private(i.Value, i.Key)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range t.Names {
		p.names.Secret(n.Value, "["+n.Key+"]")
	}
}

func (p *Provisioner) redact(text string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.redactor.Redact(text)
}

// published is text as the run's evidence and its log keep it.
func (p *Provisioner) published(text string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.names.Redact(p.redactor.Redact(text))
}

// Preflight requires the settings of the service the run reaches, what the
// service says of them, and the Docker services' prerequisites.
func (p *Provisioner) Preflight(ctx context.Context, r testinfrastructure.Run) (testinfrastructure.Prerequisites, error) {
	return p.leg().Preflight(ctx, r)
}

// Up refuses: the relay lives in the process that runs the gherkin feature
// scenarios, so only run provisions the platform.
func (*Provisioner) Up(context.Context, testinfrastructure.Run) (journal.Deployment, error) {
	return journal.Deployment{}, fmt.Errorf("%w holds the service's relay while the gherkin feature scenarios run, so only run provisions it: "+
		"infraweave-lab run --hosting-environment local-machine --capability-profile chat-service-integration --chat-service <service>", ErrPlatform)
}

// Attach refuses, as Up does.
func (*Provisioner) Attach(context.Context, testinfrastructure.Run, journal.Deployment) (deployment.Manifest, error) {
	return deployment.Manifest{}, fmt.Errorf("%w hands its manifest to its own run", ErrPlatform)
}

// Diagnostics keeps the Docker services' evidence.
func (p *Provisioner) Diagnostics(ctx context.Context, r testinfrastructure.Run) error {
	return p.leg().Diagnostics(ctx, r)
}
