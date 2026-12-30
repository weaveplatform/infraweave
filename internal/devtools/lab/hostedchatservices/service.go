package hostedchatservices

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/chatlive"
)

// Environment is the GitHub environment that holds the services' settings.
const Environment = "hosted-chat-services"

// Prerequisite is one variable a service reads from the run's environment,
// and the secret or variable of Environment that sets it in CI, which its
// absence is reported by.
type Prerequisite struct {
	Env, Setting string
	// Secret is set for a credential, which is a secret of Environment; the
	// rest are its variables. The run publishes neither: a variable names a
	// channel or a person.
	Secret bool
}

// Spec is what a service is, which the platform reads without calling it.
type Spec struct {
	// Name is the suffix of the service's @chat-service: tag, which
	// --chat-service names it by.
	Name          string
	Prerequisites []Prerequisite
}

// Host is what the platform gives a service for one run.
type Host struct {
	// Getenv reads the run's environment.
	Getenv func(string) string
	// Client reaches the service.
	Client *http.Client
	// Now is the clock reads are spaced by.
	Now func() time.Time
	// Wait waits d or until ctx ends, for the service's rate limit.
	Wait func(ctx context.Context, d time.Duration) error
	// Secret registers a value the run must never publish.
	Secret func(value string)
}

// Target is where a run posts, as the service itself reports it.
type Target struct {
	Workspace chatlive.Workspace
	// Channel is the ID of the channel the run posts to, and Member that of
	// the member the gherkin feature scenarios name as acting.
	Channel, Member string
	// Identifiers are the values that name the workspace, the channel, the
	// app and the member, and Names what people call them. No record of the
	// run keeps the former, nor its evidence the latter, which can be words
	// that a record needs.
	Identifiers, Names []evidence.Identifier
}

// Service is one chat service the chat-service-integration capability
// profile runs against. Adding a service is a package that implements it and
// one line of infraweave-lab's registry.
type Service interface {
	// Spec is what the service is.
	Spec() Spec
	// Check asks the service about the run's app, its permissions, the
	// channel and the member, failing with ErrPrerequisite and the setting
	// that is wrong.
	Check(ctx context.Context, h Host) (Target, error)
	// Relay serves what infraweave and the gherkin feature scenarios reach
	// the service through, which alone holds the service's credentials.
	Relay(h Host, t Target) http.Handler
	// Clean deletes every message the run's app has in the channel and
	// returns how many it deleted.
	Clean(ctx context.Context, h Host) (int, error)
}

var (
	// ErrPrerequisite is returned for a setting that is missing, or that the
	// service refuses, which it names.
	ErrPrerequisite = errors.New("missing prerequisite")
	// ErrService is returned for a service the platform does not have.
	ErrService = errors.New("chat service")
)

var (
	tagSuffix = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	envName   = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
)

// Validate refuses a name that is no tag suffix, and a prerequisite without
// its variable or its setting.
func (s Spec) Validate() error {
	if !tagSuffix.MatchString(s.Name) {
		return fmt.Errorf("%w %q: the name is no @chat-service: tag suffix", ErrService, s.Name)
	}
	for _, p := range s.Prerequisites {
		if !envName.MatchString(p.Env) || !envName.MatchString(p.Setting) {
			return fmt.Errorf("%w %s: prerequisite %q set by %q is no variable name", ErrService, s.Name, p.Env, p.Setting)
		}
	}
	return nil
}

// Admit refuses a run of s whose settings are not all there, naming each one
// that is missing. It keeps their values out of what the run publishes.
func Admit(s Service, h Host) error {
	spec := s.Spec()
	var missing []string
	for _, p := range spec.Prerequisites {
		value := strings.TrimSpace(h.Getenv(p.Env))
		if value == "" {
			missing = append(missing, p.Setting)
			continue
		}
		h.Secret(value)
	}
	if len(missing) == 0 {
		return nil
	}
	verb := "is"
	if len(missing) > 1 {
		verb = "are"
	}
	return fmt.Errorf("%w: %s needs the %s environment's %s, which %s not set", ErrPrerequisite, spec.Name, Environment, strings.Join(missing, ", "), verb)
}

// Registry holds the services the platform can run, by name.
type Registry struct{ services []Service }

// NewRegistry returns the registry of services, refusing an invalid spec and
// a name two services share.
func NewRegistry(services ...Service) (*Registry, error) {
	r := &Registry{}
	for _, s := range services {
		spec := s.Spec()
		if err := spec.Validate(); err != nil {
			return nil, err
		}
		if slices.Contains(r.Names(), spec.Name) {
			return nil, fmt.Errorf("%w: two services are called %s", ErrService, spec.Name)
		}
		r.services = append(r.services, s)
	}
	return r, nil
}

// MustRegistry returns the registry of services, and panics on one
// NewRegistry refuses: the services infraweave-lab registers are its own.
func MustRegistry(services ...Service) *Registry {
	r, err := NewRegistry(services...)
	if err != nil {
		panic(err)
	}
	return r
}

// Lookup returns the service called name, or ErrService with the services
// there are.
func (r *Registry) Lookup(name string) (Service, error) {
	for _, s := range r.services {
		if s.Spec().Name == name {
			return s, nil
		}
	}
	return nil, fmt.Errorf("%w %q: --chat-service names one of %s", ErrService, name, strings.Join(r.Names(), ", "))
}

// Names are the services' names in registration order.
func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.services))
	for _, s := range r.services {
		out = append(out, s.Spec().Name)
	}
	return out
}

// Services are the registered services in registration order.
func (r *Registry) Services() []Service { return slices.Clone(r.services) }
