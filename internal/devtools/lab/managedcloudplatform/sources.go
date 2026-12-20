package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// ErrSources is returned when the run's sources repository cannot be
// created, or its stage reports a repository other than the run's.
var ErrSources = errors.New("the run's sources repository")

// The push credentials a cloud run's gherkin feature scenarios write their source files
// with: GitHub takes an owner's token as the password of the user
// x-access-token.
const (
	envSeedUser  = "SEED_USER"
	envSeedToken = "SEED_TOKEN" //nolint:gosec // a variable's name
	seedUser     = "x-access-token"
)

// sourcesVariables are the run-sources root's variables file: the run's
// ownership alone. The owner token and the organization reach the root as
// TF_VAR_token and TF_VAR_organization, so the file the run-state store
// keeps holds no credential.
type sourcesVariables struct {
	Ownership journal.Ownership `json:"ownership"`
}

// stageEnv is what st's Terraform commands start with beyond the
// providers' environments: for the run-sources stage, the test
// organization's owner token and login, which create and delete the
// repository; for a version control provider's stage, the provider's
// environment; nothing for any other stage.
func (p *Platform) stageEnv(st stages.Stage) []string {
	if st.Role != capabilityprofile.RootRunSources {
		return p.vcsEnv(st)
	}
	getenv := p.getenv()
	return []string{"TF_VAR_token=" + getenv(github.EnvAdminToken), "TF_VAR_organization=" + getenv(github.EnvOrganization)}
}

// redactAdminToken has r replace the owner token the run-sources stage
// starts with, wherever a stage's failure quotes it.
func (p *Platform) redactAdminToken(r *evidence.Redactor) {
	if r != nil {
		r.Secret(p.getenv()(github.EnvAdminToken), "["+github.EnvAdminToken+"]")
	}
}

// sourcesStage is the hosting environment's run-sources root, journalled
// under the hosting cloud and kept at runs/<owner>/run-sources/.
func sourcesStage(m *capabilityprofile.ManagedCloudPlatform) (stages.Stage, error) {
	root, ok := m.Root(capabilityprofile.RootRunSources, "")
	if !ok {
		return stages.Stage{}, fmt.Errorf("%w: the hosting environment has no %s root", ErrSources, capabilityprofile.RootRunSources)
	}
	return stages.Stage{Role: root.Role, Root: root.Path}, nil
}

// sources applies the run-sources root once the hosting deployment is
// ready, holds its sources output to the run's repository and journals it
// and the stage's inventory under the hosting cloud.
func (p *Platform) sources(ctx context.Context, e *stages.Engine, m *capabilityprofile.ManagedCloudPlatform) error {
	st, err := sourcesStage(m)
	if err != nil {
		return err
	}
	raw, err := e.Apply(ctx, st, sourcesVariables{Ownership: e.Journal.Ownership()})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSources, err)
	}
	if _, err := checkSources(raw, p.getenv()(github.EnvOrganization), e.Journal.Owner()); err != nil {
		return err
	}
	inventory, err := e.Output(ctx, st, "inventory")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSources, err)
	}
	_, entries, err := e.Inventory(inventory)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSources, err)
	}
	if err := e.Journal.Record(e.Journal.HostingEnvironment(), func(c *journal.Cloud) {
		c.Sources, c.SourcesInventory = raw, entries
	}); err != nil {
		return fmt.Errorf("%w: %w", ErrSources, err)
	}
	return nil
}

// checkSources decodes raw, a run-sources stage's sources output, and
// holds it to owner's repository of organization at its HTTPS clone URL.
func checkSources(raw json.RawMessage, organization, owner string) (deployment.Sources, error) {
	var s deployment.Sources
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, fmt.Errorf("%w: the sources output: %w", ErrSources, err)
	}
	if s.Organization != organization {
		return s, fmt.Errorf("%w: the sources output names another organization than %s", ErrSources, github.EnvOrganization)
	}
	if err := s.Validate(owner); err != nil {
		return s, fmt.Errorf("%w: %w", ErrSources, err)
	}
	return s, nil
}

// sourcesTestEnv is what a cloud run's Go test process adds to its
// environment: the hosting environment's test GitHub App, which the
// gherkin feature scenarios' integration authenticates as, the organization and the
// run's repository as the hosted github provider's test environment names
// them, and the owner token the gherkin feature scenarios push their source files with.
// The run has one repository, so it is also the one the provider's
// environment calls the other.
func (p *Platform) sourcesTestEnv(owner string) ([]string, error) {
	getenv := p.getenv()
	name := journal.SourcesRepository(owner)
	env, err := github.Provider{}.TestEnv(hostedvcsproviders.Host{Getenv: getenv}, map[string]string{
		"namespace": getenv(github.EnvOrganization), "repository": name, "other": name,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: the tests' environment: %w", ErrSources, err)
	}
	if getenv(github.EnvAdminToken) == "" {
		return nil, fmt.Errorf("%w: the tests' environment: %s is not set", ErrSources, github.EnvAdminToken)
	}
	env[envSeedUser], env[envSeedToken] = seedUser, getenv(github.EnvAdminToken)
	out := make([]string, 0, len(env))
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = append(out, k+"="+env[k])
	}
	return out, nil
}

// restoreAppHooks parks the hosting environment's test GitHub App
// webhook from every cleanup journal a gherkin feature scenario left in directory, as the
// hosted github provider restores it. A directory without journals needs
// no App credentials and parks nothing.
func (p *Platform) restoreAppHooks(ctx context.Context, directory string) error {
	pv := github.Provider{Hooks: p.AppHooks}
	if err := pv.Restore(ctx, hostedvcsproviders.Host{Getenv: p.getenv()}, directory); err != nil {
		return fmt.Errorf("%w: %w", ErrCleanup, err)
	}
	return nil
}

// journalledSources is the sources repository the hosting cloud's entry
// c journals, held to owner's repository.
func journalledSources(c *journal.Cloud, owner string) (deployment.Sources, error) {
	var s deployment.Sources
	if c == nil || len(c.Sources) == 0 || json.Unmarshal(c.Sources, &s) != nil {
		return s, fmt.Errorf("%w: the journal records no sources repository", ErrManifest)
	}
	if err := s.Validate(owner); err != nil {
		return s, fmt.Errorf("%w: the journalled sources repository: %w", ErrManifest, err)
	}
	return s, nil
}
