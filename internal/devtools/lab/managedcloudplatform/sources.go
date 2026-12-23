package managedcloudplatform

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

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

const (
	// SourcesBound bounds the wait for the run's sources repository to read
	// present once its stage is applied: GitHub answers 404 for a new
	// repository until every replica holds it.
	SourcesBound = 2 * time.Minute
	// SourcesPoll spaces the reads.
	SourcesPoll = 5 * time.Second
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
	listed, entries, err := e.Inventory(inventory)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSources, err)
	}
	if err := e.Journal.Record(e.Journal.HostingEnvironment(), func(c *journal.Cloud) {
		c.Sources, c.SourcesInventory = raw, entries
	}); err != nil {
		return fmt.Errorf("%w: %w", ErrSources, err)
	}
	return p.awaitSources(ctx, e, listed)
}

// awaitSources waits, within SourcesBound, until each repository of
// entries reads present, so nothing that follows meets its 404. A read
// that fails ends the wait.
func (p *Platform) awaitSources(ctx context.Context, e *stages.Engine, entries []stages.Entry) error {
	bound, poll := cmp.Or(p.SourcesBound, SourcesBound), cmp.Or(p.SourcesPoll, SourcesPoll)
	for _, x := range p.externals() {
		for _, entry := range entries {
			if entry.Kind != x.Kind() {
				continue
			}
			for deadline := time.Now().Add(bound); ; {
				found, err := x.Present(ctx, entry.ID)
				if err != nil {
					return fmt.Errorf("%w: %w", ErrSources, err)
				}
				if found {
					break
				}
				if !time.Now().Before(deadline) {
					return fmt.Errorf("%w: %s still reads absent after %s", ErrSources, entry.ID, evidence.Duration(bound))
				}
				if e.Progress != nil {
					e.Progress.Line(e.Journal.HostingEnvironment(), "run sources: the new repository is not readable yet; reading again in "+evidence.Duration(poll))
				}
				if err := sleepUntil(ctx, poll); err != nil {
					return fmt.Errorf("%w: %w", ErrSources, err)
				}
			}
		}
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
