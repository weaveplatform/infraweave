package lab

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// runStore opens the run-state store c names, refusing a run without one.
func (t tools) runStore(ctx context.Context, c *Config) (runstate.Store, error) {
	if err := checkRunState(capabilityprofile.InfrastructureManagedCloudPlatform, c.Run); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	environ := t.environ
	if environ == nil {
		environ = os.Environ
	}
	s, err := runstate.Open(ctx, c.Run.RunState, c.Run.RunStateRole, c.Run.RunStateRegion, environ())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	return s, nil
}

// cloudPlatform is the managed cloud platform that tears down a run of the
// repository at root through the run-state store c names.
func (t tools) cloudPlatform(ctx context.Context, c *Config, root string) (*managedcloudplatform.Platform, error) {
	store, err := t.runStore(ctx, c)
	if err != nil {
		return nil, err
	}
	providers := &provider.Registry{}
	if t.cloudProviders != nil {
		providers = t.cloudProviders()
	}
	return &managedcloudplatform.Platform{
		Root: root, Terraform: c.Run.Terraform, Commands: t.commands, Git: t.git, Providers: providers, RunState: store,
		RunStateRole: c.Run.RunStateRole,
	}, nil
}

// downByOwner rebuilds the run of --owner from the run-state store into a
// new or empty --directory and tears it down from there. The run's own
// process is gone with its tunnel and front, so offboarding is skipped.
func (t tools) downByOwner(cmd *cobra.Command, c *Config) (journal.Cleanup, error) {
	if c.Run.Directory == "" {
		return journal.Cleanup{}, fmt.Errorf("%w: --directory is required", ErrDeployment)
	}
	if err := journal.CheckOwner(c.Run.Owner); err != nil {
		return journal.Cleanup{}, fmt.Errorf("%w: --owner: %w", ErrDeployment, err)
	}
	directory, err := filepath.Abs(c.Run.Directory)
	if err != nil {
		return journal.Cleanup{}, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	root, err := repositoryRoot(t.dir)
	if err != nil {
		return journal.Cleanup{}, err
	}
	p, err := t.cloudPlatform(cmd.Context(), c, root)
	if err != nil {
		return journal.Cleanup{}, err
	}
	if _, err := runstate.Resume(cmd.Context(), p.RunState, c.Run.Owner, directory); err != nil {
		return journal.Cleanup{}, fmt.Errorf("%w: %w", ErrDeployment, err)
	}
	return p.DownWith(cmd.Context(), testinfrastructure.Run{ //nolint:wrapcheck // down names the command
		Platform: capabilityprofile.InfrastructureManagedCloudPlatform, Directory: directory, Owner: c.Run.Owner,
		Progress: evidence.NewProgress(cmd.ErrOrStderr(), &evidence.Redactor{}),
	}, managedcloudplatform.DownOptions{Resumed: true})
}
