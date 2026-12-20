package hostedvcsproviders

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// Delivery is how a provider's webhooks reach the run's listener.
type Delivery int

const (
	// Tunnel is the run's account-free quick tunnel to the listener on the
	// runner's loopback: the hosted services reach the runner no other way.
	Tunnel Delivery = iota + 1
	// Bridge is the Docker bridge's gateway, which a provider the run
	// starts as a container reaches the listener through.
	Bridge
)

func (d Delivery) String() string {
	switch d {
	case Tunnel:
		return "tunnel"
	case Bridge:
		return "bridge"
	}
	return "none"
}

// Prerequisite is one variable a provider reads from the run's
// environment, and the hosted-vcs-providers environment's secret or
// variable that sets it in CI, which a missing prerequisite's error names.
type Prerequisite struct {
	Env, Setting string
	// Secret is set for a credential, or a value as private as one, which
	// the hosted-vcs-providers environment keeps as a secret and the run
	// keeps out of its evidence and masks; the rest are the environment's
	// variables, such as the names of the test organization and projects,
	// which the evidence and the logs keep.
	Secret bool
}

// Spec is what a provider is, which the platform reads without starting
// anything.
type Spec struct {
	// Name is the suffix of the provider's @version-control-provider: tag,
	// which --provider and a capability profile's optional list name it by,
	// and its directory below test/terraform/hosted-vcs-providers, its
	// Terraform root.
	Name string
	// Adapter is the provider's package directory below
	// internal/vcs/internal/adapters, which holds Test. A Go package
	// directory takes no hyphen, so it can differ from Name.
	Adapter string
	// Test is the provider's source contract, TestE2E<Provider>SourceContract, in its
	// adapter's package.
	Test string
	// Prerequisites are the variables the provider reads; every one must
	// be set.
	Prerequisites []Prerequisite
	// Delivery is how the provider's webhooks reach the run.
	Delivery Delivery
}

// Host is what the platform gives a provider for one run.
type Host struct {
	// Getenv reads the run's environment.
	Getenv func(string) string
	// Directory is the provider's private directory in the run directory,
	// which exists.
	Directory string
	// Owner is the run's owner, which labels every container it starts.
	Owner string
	// Docker is the Docker CLI, which Commands starts.
	Docker   string
	Commands command.Runner
	// Client reaches the provider's API.
	Client *http.Client
	// Now is the clock a sweep reads a repository's age against.
	Now func() time.Time
	// Wait waits d or until ctx ends, between a provider's polls and
	// retries.
	Wait func(ctx context.Context, d time.Duration) error
	// Progress receives the provider's progress lines.
	Progress *evidence.Progress
	// Secret registers a value the run generated for the provider, which
	// evidence, progress and the job's log must never show.
	Secret func(value string)
}

// Line prints a progress line for the provider.
func (h Host) Line(message string) {
	if h.Progress != nil {
		h.Progress.Line("vcs", message)
	}
}

// Readback is what a provider reads back after its root is destroyed: the
// run's repository names and the public URL its hooks were delivered to.
type Readback struct {
	Repositories []string
	PublicURL    string
}

// Remaining is what a provider's readback found of the run: what still
// exists, and what it purged on the way.
type Remaining struct {
	// Repositories and Hooks are the run's repositories and hooks that
	// still exist.
	Repositories []string `json:"repositories"`
	Hooks        []string `json:"hooks"`
	// Purged are the run's repositories the readback deleted for good,
	// such as Azure DevOps keeps in its recycle bin after a delete.
	Purged []string `json:"purged,omitempty"`
	// ContainerGone is set for a provider whose server is the run's
	// container when the readback found that container gone: the
	// repositories and hooks lived in it, so its absence is the proof
	// that none remains, and its API has nothing left to answer.
	ContainerGone bool `json:"containerGone,omitempty"`
}

// Absent reports whether nothing of the run remains.
func (r Remaining) Absent() bool { return len(r.Repositories) == 0 && len(r.Hooks) == 0 }

// Provider is one VCS provider the vcs-provider-integration capability
// profile runs against.
// Adding a provider is a package that implements it and one line of
// infraweave-lab's registry.
type Provider interface {
	// Spec is what the provider is.
	Spec() Spec
	// Check checks what the provider can check of its live setup before
	// anything starts, failing naming what is wrong.
	Check(ctx context.Context, h Host) error
	// Start starts what the provider runs on the runner for the run, such
	// as its container, keeping what it made in h.Directory.
	Start(ctx context.Context, h Host) error
	// Environment is what the provider's root, infraweave-lab
	// seed-repository and the tests read beside the run's own
	// environment: the provider's credentials as Terraform and git take
	// them, and what Start made. It reads only h,
	// so a cleanup in another process destroys the root with it too.
	Environment(h Host) (map[string]string, error)
	// Sweep deletes the provider's repositories that an earlier run left
	// more than a day ago, returning their names.
	Sweep(ctx context.Context, h Host) ([]string, error)
	// TestEnv returns the tests' INFRAWEAVE_TEST_VCS_* variables from the
	// root's outputs, as strings, and the environment.
	TestEnv(h Host, outputs map[string]string) (map[string]string, error)
	// Remaining reads back what of the run still exists once its root is
	// destroyed, deleting for good what the provider keeps after a delete.
	Remaining(ctx context.Context, h Host, r Readback) (Remaining, error)
	// Stop removes what Start started. It finds it from h alone, so a
	// cleanup in another process stops it too, and succeeds when there is
	// nothing to stop.
	Stop(ctx context.Context, h Host) error
}

// AppHook is a provider whose webhooks are an App's hook, which the
// gherkin feature scenarios lease and the run parks again, rather than repository hooks
// its root sets.
type AppHook interface {
	// Section is the App's part of the manifest's vcs section.
	Section(h Host) *deployment.GitHubApp
	// Restore parks the App's hook again from the
	// gherkin feature scenarios' cleanup journals in journals.
	Restore(ctx context.Context, h Host, journals string) error
}

// Adopter is a provider whose root can lose a repository it created: the
// create succeeds, the provider's read straight after it answers not
// found, and Terraform drops the repository from the state while the
// service keeps it. Its root takes an adopt variable, the keys of the
// repositories it imports rather than creates.
type Adopter interface {
	// Adopt returns the keys of the run's repositories, those whose names
	// end suffix, that the service holds and managed, the addresses in
	// the root's state, lacks.
	Adopt(ctx context.Context, h Host, suffix string, managed []string) ([]string, error)
}

// Bridged is a provider that runs as a container on the runner, whose
// webhooks reach the run over the Docker bridge.
type Bridged interface {
	// Container is the name of the provider's container.
	Container(h Host) string
}

// Attachable is a provider that a run attached to a cloud deployment
// reaches in another form than a run on the local machine does: a
// container on the runner there, which the deployment cannot reach, and a
// hosted service here.
type Attachable interface {
	// Attached is the provider as a run attached to a cloud deployment
	// reaches it.
	Attached() Provider
}

// attachedForm is pv as a run attached to a cloud deployment reaches it:
// its attached form, or pv itself for a provider with one form.
func attachedForm(pv Provider) Provider {
	if a, ok := pv.(Attachable); ok {
		return a.Attached()
	}
	return pv
}

// validateAttached refuses an attached form that is another provider, by
// its name, or that runs as a container on the runner after all.
func validateAttached(pv Provider) error {
	a, ok := pv.(Attachable)
	if !ok {
		return nil
	}
	name, form := pv.Spec().Name, a.Attached()
	s := form.Spec()
	if err := s.Validate(); err != nil {
		return err
	}
	if _, bridged := form.(Bridged); bridged || s.Delivery == Bridge || s.Name != name {
		return fmt.Errorf("%w %s: its attached form is %s delivering over the %s, not %s reached without a container", ErrProvider, name, s.Name, s.Delivery, name)
	}
	return nil
}

// The errors a provider's run fails, or is skipped, with.
var (
	// ErrPrerequisite is returned, naming every one, for a required
	// provider's missing prerequisites.
	ErrPrerequisite = errors.New("missing prerequisite")
	// ErrSkipped is returned, naming every one, for an optional provider's
	// missing prerequisites: its run is skipped, never passed.
	ErrSkipped = errors.New("skipped")
	// ErrProvider is returned for a provider the platform does not have.
	ErrProvider = errors.New("VCS provider")
	// ErrAPI is returned for a provider API call that failed.
	ErrAPI = errors.New("VCS provider API")
)

var (
	tagSuffix        = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	packageDirectory = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
	testName         = regexp.MustCompile(`^TestE2E[A-Za-z0-9]+SourceContract$`)
	envName          = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
)

// Validate refuses a spec the platform cannot run: a name that is no tag
// suffix, and so no directory name, an adapter that is no Go package
// directory, a test that is no TestE2E source contract, a prerequisite without its
// variable or secret, or no delivery.
func (s Spec) Validate() error {
	switch {
	case !tagSuffix.MatchString(s.Name):
		return fmt.Errorf("%w %q: the name is no @version-control-provider: tag suffix", ErrProvider, s.Name)
	case !packageDirectory.MatchString(s.Adapter):
		return fmt.Errorf("%w %s: adapter %q is no package directory", ErrProvider, s.Name, s.Adapter)
	case !testName.MatchString(s.Test):
		return fmt.Errorf("%w %s: test %q is no TestE2E<Provider>SourceContract", ErrProvider, s.Name, s.Test)
	case s.Delivery != Tunnel && s.Delivery != Bridge:
		return fmt.Errorf("%w %s: no delivery", ErrProvider, s.Name)
	}
	for _, p := range s.Prerequisites {
		if !envName.MatchString(p.Env) || !envName.MatchString(p.Setting) {
			return fmt.Errorf("%w %s: prerequisite %q set by %q is no variable name", ErrProvider, s.Name, p.Env, p.Setting)
		}
	}
	return nil
}

// Missing returns the secrets of the spec's prerequisites that getenv
// finds unset or blank.
func (s Spec) Missing(getenv func(string) string) []string {
	var out []string
	for _, p := range s.Prerequisites {
		if strings.TrimSpace(getenv(p.Env)) == "" {
			out = append(out, p.Setting)
		}
	}
	return out
}

// Admit decides whether a run of the spec's provider can start,
// given the capability profile's optional providers: nil when every prerequisite is
// set, ErrSkipped naming the missing ones when the capability profile lists the
// provider as optional, and ErrPrerequisite naming them otherwise.
func (s Spec) Admit(getenv func(string) string, optional []string) error {
	missing := s.Missing(getenv)
	if len(missing) == 0 {
		return nil
	}
	reason := fmt.Sprintf("%s needs the hosted-vcs-providers environment's %s, which %s not set", s.Name, strings.Join(missing, ", "), plural(len(missing)))
	if slices.Contains(optional, s.Name) {
		return fmt.Errorf("%w: %s; the capability profile file lists %s as optional", ErrSkipped, reason, s.Name)
	}
	return fmt.Errorf("%w: %s", ErrPrerequisite, reason)
}

func plural(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// Registry holds the providers the platform can run, by name.
type Registry struct {
	providers []Provider
}

// NewRegistry returns the registry of providers, refusing an invalid spec
// and a name, adapter or test two providers share.
func NewRegistry(providers ...Provider) (*Registry, error) {
	r := &Registry{}
	seen := map[string]string{}
	for _, p := range providers {
		s := p.Spec()
		if err := s.Validate(); err != nil {
			return nil, err
		}
		if _, ok := p.(Bridged); ok != (s.Delivery == Bridge) {
			return nil, fmt.Errorf("%w %s: a provider delivers over the Docker bridge exactly when it names its container", ErrProvider, s.Name)
		}
		if err := validateAttached(p); err != nil {
			return nil, err
		}
		for _, key := range []string{"name " + s.Name, "adapter " + s.Adapter, "test " + s.Test} {
			if other, ok := seen[key]; ok {
				return nil, fmt.Errorf("%w: %s and %s share %s", ErrProvider, other, s.Name, key)
			}
			seen[key] = s.Name
		}
		r.providers = append(r.providers, p)
	}
	return r, nil
}

// MustRegistry returns the registry of providers, and panics on one
// NewRegistry refuses: the providers infraweave-lab registers are its
// own, and a unit test runs this registry.
func MustRegistry(providers ...Provider) *Registry {
	r, err := NewRegistry(providers...)
	if err != nil {
		panic(err)
	}
	return r
}

// Lookup returns the provider called name, or ErrProvider naming the
// providers there are.
func (r *Registry) Lookup(name string) (Provider, error) {
	for _, p := range r.providers {
		if p.Spec().Name == name {
			return p, nil
		}
	}
	return nil, fmt.Errorf("%w %q: --provider names one of %s", ErrProvider, name, strings.Join(r.Names(), ", "))
}

// Names are the providers' names in registration order.
func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.providers))
	for _, p := range r.providers {
		out = append(out, p.Spec().Name)
	}
	return out
}

// Providers are the registered providers in registration order.
func (r *Registry) Providers() []Provider { return slices.Clone(r.providers) }

// The tests' variables, which internal/vcs/labrepo reads.
const (
	EnvTestHost       = "INFRAWEAVE_TEST_VCS_HOST"
	EnvTestUser       = "INFRAWEAVE_TEST_VCS_USER"
	EnvTestToken      = "INFRAWEAVE_TEST_VCS_TOKEN" //nolint:gosec // a variable's name
	EnvTestNamespace  = "INFRAWEAVE_TEST_VCS_NAMESPACE"
	EnvTestRepository = "INFRAWEAVE_TEST_VCS_REPOSITORY"
	EnvTestOther      = "INFRAWEAVE_TEST_VCS_OTHER"
	EnvTestCAFile     = "INFRAWEAVE_TEST_VCS_CA_FILE"
	// EnvTestContainer names the provider's container, for a provider whose
	// own logs the tests read when a delivery fails.
	EnvTestContainer = "INFRAWEAVE_TEST_VCS_CONTAINER"
)

// ErrOutputs is returned for a root whose outputs or a provider whose
// environment leaves a test variable empty.
var ErrOutputs = errors.New("the tests' environment")

// Outputs returns the tests' variables: the namespace, repository and
// other outputs every root has, and extra, each of which must be set.
func Outputs(outputs, extra map[string]string) (map[string]string, error) {
	env := map[string]string{
		EnvTestNamespace: outputs["namespace"], EnvTestRepository: outputs["repository"], EnvTestOther: outputs["other"],
	}
	for k, v := range extra {
		env[k] = v
	}
	var empty []string
	for k, v := range env {
		if v == "" {
			empty = append(empty, k)
		}
	}
	if len(empty) > 0 {
		slices.Sort(empty)
		return nil, fmt.Errorf("%w: %s %s empty", ErrOutputs, strings.Join(empty, ", "), plural(len(empty)))
	}
	return env, nil
}
