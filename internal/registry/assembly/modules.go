package assembly

import (
	"context"
	"errors"
	"slices"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// modules is registryapi.Modules over the store.
type modules struct{ store *pg.Store }

// Modules is the domain's registryapi.Modules, which internal/app hands
// the domains that read modules.
func (d *Domain) Modules() registryapi.Modules { return modules{store: d.store} }

func (m modules) Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (registryapi.Module, error) {
	return moduleOf(m.store.ByID(ctx, acct, id))
}

func (m modules) BySlug(ctx context.Context, acct kernel.AccountID, slug string) (registryapi.Module, error) {
	return moduleOf(m.store.BySlug(ctx, acct, slug, port.NoLock))
}

// moduleOf is a store read as the port answers it.
func moduleOf(m port.Module, err error) (registryapi.Module, error) {
	if errors.Is(err, port.ErrNotFound) {
		return registryapi.Module{}, registryapi.ErrNotFound
	}
	if err != nil {
		return registryapi.Module{}, err //nolint:wrapcheck // the store names the read
	}
	return registryapi.Module{
		ID: m.ID, Slug: m.Slug, Name: m.Name, Provider: m.TerraformProvider, Space: m.Space,
		Labels: slices.Clone(m.Labels), WorkerPool: m.WorkerPool, Disabled: m.Disabled,
	}, nil
}

func (m modules) Source(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (registryapi.ModuleSource, error) {
	mod, err := m.store.ByID(ctx, acct, id)
	if errors.Is(err, port.ErrNotFound) {
		return registryapi.ModuleSource{}, registryapi.ErrNotFound
	}
	if err != nil {
		return registryapi.ModuleSource{}, err //nolint:wrapcheck // the store names the read
	}
	return sourceOf(mod), nil
}

func (m modules) DetachVCS(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) error {
	return m.store.DetachVCS(ctx, acct, integration) //nolint:wrapcheck // the store names the write
}

// sourceOf is where m's source lives.
func sourceOf(m port.Module) registryapi.ModuleSource {
	src := registryapi.ModuleSource{
		Provider: m.Provider, Namespace: m.Namespace, Repository: m.Repository, Branch: m.Branch,
		Space: m.Space, Integration: m.VCSIntegration, Detached: m.VCSDetached,
	}
	if m.RepositoryURL != nil {
		src.URL = *m.RepositoryURL
	}
	if m.ProjectRoot != nil {
		src.ProjectRoot = *m.ProjectRoot
	}
	return src
}
