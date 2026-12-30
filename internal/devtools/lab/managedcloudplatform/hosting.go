package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// OnboardingDirectory, in the run directory, receives the key of every
// tenant onboarding mints.
const OnboardingDirectory = "onboarding"

// ServicesDirectory, in the run directory, is the services root's run.
const ServicesDirectory = "services"

// ReadySteady is how long a new deployment must answer without a failure
// before the run uses it. Google Cloud says a load balancer may take 30
// minutes more to use a certificate it has issued.
// ref: https://docs.cloud.google.com/load-balancing/docs/ssl-certificates/troubleshooting
const ReadySteady = time.Minute

// ErrHosting is returned when the hosting deployment cannot be brought up
// or onboarded.
var ErrHosting = errors.New("the hosting deployment")

// Onboarder waits for a deployment and onboards and offboards it through
// its public API, and lists what a gherkin feature scenario left in the
// run space; the onboard package is the one a run uses.
type Onboarder interface {
	WaitReady(ctx context.Context, c onboard.Config, deadline time.Time) error
	Onboard(ctx context.Context, c onboard.Config, owner, directory string, journal func(onboard.Record) error) (onboard.Record, error)
	Offboard(ctx context.Context, c onboard.Config, record onboard.Record) (onboard.Offboarded, error)
	Leftovers(ctx context.Context, c onboard.Config, keyFile, runSpace string) ([]string, error)
}

// onboardPackage is the Onboarder of the onboard package.
type onboardPackage struct{}

func (onboardPackage) WaitReady(ctx context.Context, c onboard.Config, deadline time.Time) error {
	return onboard.WaitReady(ctx, c, deadline) //nolint:wrapcheck // the caller names the step
}

func (onboardPackage) Onboard(ctx context.Context, c onboard.Config, owner, directory string, journal func(onboard.Record) error) (onboard.Record, error) {
	return onboard.Onboard(ctx, c, owner, directory, journal) //nolint:wrapcheck // the caller names the step
}

func (onboardPackage) Offboard(ctx context.Context, c onboard.Config, record onboard.Record) (onboard.Offboarded, error) {
	return onboard.Offboard(ctx, c, record) //nolint:wrapcheck // the caller names the step
}

func (onboardPackage) Leftovers(ctx context.Context, c onboard.Config, keyFile, runSpace string) ([]string, error) {
	return onboard.Leftovers(ctx, c, keyFile, runSpace) //nolint:wrapcheck // the caller names the step
}

func (p *Platform) onboarder() Onboarder {
	if p.Onboarder != nil {
		return p.Onboarder
	}
	return onboardPackage{}
}

// hosted is the hosting deployment a run brought up: its validated
// platform output, what onboarding created, and the configuration
// offboarding reuses.
type hosted struct {
	Platform PlatformOutput
	Record   onboard.Record
	Config   onboard.Config
}

// PlatformOutput is the part of the hosting root's platform output a run
// checks before it trusts the deployment.
type PlatformOutput struct {
	Schema             int    `json:"schema"`
	Kind               string `json:"kind"`
	Owner              string `json:"owner"`
	HostingEnvironment string `json:"hosting_environment"` //nolint:tagliatelle // the hosting root's output
	PublicURL          string `json:"public_url"`          //nolint:tagliatelle // the hosting root's output
	// Issuer is the Dex the hosting root deploys beside the server.
	Issuer string `json:"issuer"`
}

// host brings up the hosting deployment and onboards it: it generates the
// run's secrets, starts the runner's services, applies the hosting
// root with the domain derived from the owner, the operator key's hash and
// the Dex that signs the run's test user in, holds the platform output to the run, journals it
// and the root's inventory, waits up to Bounds.ReadinessSeconds for the
// deployment's and Dex's discovery documents as the internet reaches them,
// and onboards the run through Dex, journalling each partial record.
//
// On an error the returned hosted still carries what onboarding
// journalled, so the caller's teardown can offboard; host removes nothing
// itself.
func (p *Platform) host(ctx context.Context, r testinfrastructure.Run, e *stages.Engine, clouds inputs.Clouds, rel inputs.Release) (hosted, error) {
	var h hosted
	in := clouds[r.Suite.HostingEnvironment]
	st, err := p.hostingStage(r.Suite.HostingEnvironment)
	if err != nil {
		return h, err
	}
	zone, err := in.Zone()
	if err != nil {
		return h, fmt.Errorf("%w: %w", ErrHosting, err)
	}
	domain := inputs.DomainName(r.Owner, zone)
	s, err := p.generateSecrets(r.Directory)
	if err != nil {
		return h, err
	}
	s.redact(e.Redactor)

	err = p.startServices(ctx, r)
	if jerr := p.recordServices(r, e.Journal); jerr != nil {
		err = errors.Join(err, jerr)
	}
	if err != nil {
		return h, err
	}

	cloud := e.Journal.HostingEnvironment()
	server, err := clouds.Server(r.Suite.HostingEnvironment)
	if err != nil {
		return h, fmt.Errorf("%w: %w", ErrHosting, err)
	}
	variables := hostingVariables(in, server, e.Journal.Ownership(), rel, domain, s)
	p.withFIPS(variables)
	if err := p.withCoverage(variables, st.Root); err != nil {
		return h, err
	}
	e.Env = withIdentityProvider(e.Env, s.identityProvider(domain))
	raw, err := e.Apply(ctx, st, variables)
	if err != nil {
		return h, fmt.Errorf("%w: %w", ErrHosting, err)
	}
	out, err := checkPlatform(raw, e.Journal.Owner(), r.Suite.HostingEnvironment, domain)
	if err != nil {
		return h, err
	}
	h.Platform = out
	if err := e.Journal.RecordIssuer(cloud, out.Issuer, func(c *journal.Cloud) { c.Platform = raw }); err != nil {
		return h, fmt.Errorf("%w: %w", ErrHosting, err)
	}
	inventory, err := e.Output(ctx, st, "inventory")
	if err != nil {
		return h, fmt.Errorf("%w: %w", ErrHosting, err)
	}
	_, entries, err := e.Inventory(inventory)
	if err != nil {
		return h, fmt.Errorf("%w: %w", ErrHosting, err)
	}
	if err := e.Journal.Record(cloud, func(c *journal.Cloud) { c.PlatformInventory = entries }); err != nil {
		return h, fmt.Errorf("%w: %w", ErrHosting, err)
	}

	// No RootCAs and no Dial: the deployment's certificate and Dex's come
	// from public CAs, and both names resolve in public DNS, so onboarding reaches them as the internet does.
	m, err := p.managedCloudPlatform(e.Journal.HostingEnvironment())
	if err != nil {
		return h, fmt.Errorf("%w: %w", ErrHosting, err)
	}
	// The limit caps the organization's private workers on every cloud at
	// once, so the grant is the slots of every pool the run attaches
	// together: each attached slot registers, and one worker more is
	// refused. The other organizations keep their tier's limit.
	granted := 0
	for _, c := range m.WorkerPoolClouds {
		granted += clouds[c].PoolCapacity()
	}
	h.Config = onboard.Config{
		Platform:       onboard.Platform{PublicURL: out.PublicURL, Issuer: out.Issuer},
		Secrets:        s.onboarding(),
		Progress:       func(step string) { progress(r, e.Progress, "onboarding: "+step) },
		PrivateWorkers: granted,
	}
	bound := time.Duration(e.Bounds.ReadinessSeconds) * time.Second
	progress(r, e.Progress, "waiting for the deployment and Dex to answer (bound "+evidence.Duration(bound)+")")
	started := time.Now()
	ready := h.Config
	ready.Steady = ReadySteady
	if err := p.onboarder().WaitReady(ctx, ready, started.Add(bound)); err != nil {
		return h, fmt.Errorf("%w: %w", ErrHosting, err)
	}
	progress(r, e.Progress, "ready after "+evidence.Duration(time.Since(started)))

	keys := filepath.Join(r.Directory, OnboardingDirectory)
	if err := mkdirPrivate(keys); err != nil {
		return h, fmt.Errorf("%w: %w", ErrHosting, err)
	}
	record, err := p.onboarder().Onboard(ctx, h.Config, r.Owner, keys, func(record onboard.Record) error {
		h.Record = record
		raw, err := json.Marshal(record)
		if err != nil {
			return fmt.Errorf("onboarding journal: %w", err)
		}
		return e.Journal.Record(cloud, func(c *journal.Cloud) { c.Onboarding = raw }) //nolint:wrapcheck // onboarding names the journal
	})
	if err != nil {
		return h, fmt.Errorf("%w: onboarding: %w", ErrHosting, err)
	}
	h.Record = record
	if err := evidence.Publish(r.Directory, onboard.EvidenceFile, record.Evidence(), nil); err != nil {
		return h, fmt.Errorf("%w: %w", ErrHosting, err)
	}
	progress(r, e.Progress, "onboarded organization "+record.Evidence().Organization)
	return h, nil
}

// hostingStage is the hosting environment's hosting-deployment root.
func (p *Platform) hostingStage(environment string) (stages.Stage, error) {
	env, err := p.environment(environment)
	if err != nil {
		return stages.Stage{}, fmt.Errorf("%w: %w", ErrHosting, err)
	}
	if env.ManagedCloudPlatform != nil {
		for _, root := range env.ManagedCloudPlatform.Roots {
			if root.Role == capabilityprofile.RootHostingDeployment {
				return stages.Stage{Role: root.Role, Root: root.Path}, nil
			}
		}
	}
	return stages.Stage{}, fmt.Errorf("%w: %s has no %s root", ErrHosting, environment, capabilityprofile.RootHostingDeployment)
}

// hostingVariables are the hosting root's variables: the inputs' hosting
// object, and the run's ownership, the pinned server image, the derived
// domain, the operator key's hash and the server identity the clouds'
// inputs compose, which the tool alone sets. No secret is among them:
// identityProviderVariable carries Dex's.
func hostingVariables(in inputs.Cloud, server inputs.Server, ownership journal.Ownership, rel inputs.Release, domain string, s Secrets) map[string]any {
	v := make(map[string]any, len(in.Hosting)+7)
	for k, value := range in.Hosting {
		v[k] = value
	}
	for k, value := range server.Variables() {
		v[k] = value
	}
	v["ownership"] = ownership
	v["image"] = rel.ServerImage
	v["domain_name"] = domain
	v["operator_keys"] = s.operatorKeys()
	return v
}

// checkPlatform decodes the hosting root's platform output and holds it to
// the run: schema 1 of kind platform, the run's owner and hosting
// environment, and a public URL that is exactly https:// and the derived
// domain, with no path, query, fragment or credentials, and Dex's issuer
// at another origin.
func checkPlatform(raw json.RawMessage, owner, environment, domain string) (PlatformOutput, error) {
	var out PlatformOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return PlatformOutput{}, fmt.Errorf("%w: the platform output is not an object: %w", ErrHosting, err)
	}
	if out.Schema != 1 || out.Kind != "platform" {
		return PlatformOutput{}, fmt.Errorf("%w: the platform output is not schema 1 of kind platform", ErrHosting)
	}
	if out.Owner != owner || out.HostingEnvironment != environment {
		return PlatformOutput{}, fmt.Errorf("%w: the platform output belongs to another owner or hosting environment", ErrHosting)
	}
	u, err := url.Parse(out.PublicURL)
	if err != nil || out.PublicURL != "https://"+domain || u.Scheme != "https" || u.Host != domain ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return PlatformOutput{}, fmt.Errorf("%w: the platform output's public_url is not https://%s", ErrHosting, domain)
	}
	if err := checkIssuer(out.Issuer, out.PublicURL); err != nil {
		return PlatformOutput{}, err
	}
	return out, nil
}

// startServices applies the runner's services and holds their section for
// Attach. The services root, once its journal is written, is left to the
// run's teardown.
func (p *Platform) startServices(ctx context.Context, r testinfrastructure.Run) error {
	sr := testinfrastructure.Run{
		Suite: r.Suite, Platform: r.Platform, Directory: filepath.Join(r.Directory, ServicesDirectory),
		Owner: r.Owner, Progress: r.Progress,
	}
	if err := mkdirPrivate(sr.Directory); err != nil {
		return fmt.Errorf("%w: the runner's services: %w", ErrHosting, err)
	}
	services := p.services()
	j, err := services.Up(ctx, sr)
	if err != nil {
		return fmt.Errorf("%w: the runner's services: %w", ErrHosting, err)
	}
	m, err := services.Attach(ctx, sr, j)
	if err != nil {
		return fmt.Errorf("%w: the runner's services: %w", ErrHosting, err)
	}
	p.attach(r.Owner, *m.Services)
	return nil
}

// recordServices copies the services root's status into the cloud run's
// journal, under the hosting environment: applied once its readiness.json says it passed, and applying while
// anything it applied may remain. A services root that never wrote its
// journal applied nothing and is not recorded.
func (p *Platform) recordServices(r testinfrastructure.Run, j *journal.Journal) error {
	directory := filepath.Join(r.Directory, ServicesDirectory)
	_, err := journal.Read(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: the services journal: %w", ErrHosting, err)
	}
	status := stages.StatusApplying
	var ready struct {
		Passed    bool              `json:"passed"`
		Resources journal.Resources `json:"resources"`
	}
	if err := journal.ReadJSON(filepath.Join(directory, localdockerservices.ReadinessFile), &ready); err == nil && ready.Passed {
		status = stages.StatusApplied
	}
	role := string(capabilityprofile.RootRunnerServices)
	if err := j.Record(j.HostingEnvironment(), func(c *journal.Cloud) {
		if c.Stages == nil {
			c.Stages = map[string]string{}
		}
		c.Stages[role] = status
	}); err != nil {
		return fmt.Errorf("%w: %w", ErrHosting, err)
	}
	return nil
}

func progress(r testinfrastructure.Run, p *evidence.Progress, message string) {
	if p != nil {
		p.Line(r.Suite.HostingEnvironment, "hosting deployment: "+message)
	}
}
