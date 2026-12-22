package assembly

import (
	"context"
	"errors"
	"slices"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// modules is registryapi.Modules over the store.
type modules struct {
	store    *pg.Store
	versions *version.Service
}

// Modules is the domain's registryapi.Modules, which internal/app hands
// the domains that read modules.
func (d *Domain) Modules() registryapi.Modules { return modules{store: d.store, versions: d.ver} }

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
	return module.SourceOf(mod), nil
}

func (m modules) UsersOfIntegration(ctx context.Context, acct kernel.AccountID, integration kernel.ULID, defaults []string) ([]registryapi.IntegrationUser, error) {
	if defaults == nil {
		defaults = []string{}
	}
	ms, err := m.store.UsersOf(ctx, acct, integration, defaults)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make([]registryapi.IntegrationUser, len(ms))
	for i, mod := range ms {
		out[i] = registryapi.IntegrationUser{
			ID: mod.ID, Slug: mod.Slug, Name: mod.Name, Space: mod.Space, Description: mod.Description,
			Labels: slices.Clone(mod.Labels), Repository: mod.Repository, Branch: mod.Branch,
			ProjectRoot: mod.ProjectRoot, Provider: mod.Provider, Disabled: mod.Disabled, CreatedAt: mod.CreatedAt,
		}
	}
	return out, nil
}

func (m modules) DetachVCS(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) error {
	return m.store.DetachVCS(ctx, acct, integration) //nolint:wrapcheck // the store names the write
}

func (m modules) CreateVersion(ctx context.Context, nv registryapi.NewVersion) (registryapi.Version, error) {
	v, err := m.versions.CreateVersion(ctx, nv)
	if err != nil {
		return registryapi.Version{}, err //nolint:wrapcheck // the service names the refusal
	}
	return versionOf(v), nil
}

func (m modules) DeleteVersion(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (registryapi.Version, error) {
	v, err := m.versions.Delete(ctx, acct, module, id)
	if err != nil {
		return registryapi.Version{}, err //nolint:wrapcheck // the service names the write
	}
	return versionOf(v), nil
}

// versionOf is v as the port answers it.
func versionOf(v version.Version) registryapi.Version {
	return registryapi.Version{
		ID: v.ID, Module: v.Module, Number: v.Number.String(), State: string(v.State),
		Commit: v.Commit, TriggeredBy: v.TriggeredBy, CreatedAt: v.CreatedAt,
	}
}

func (m modules) TriggerVersion(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, triggeredBy string) (registryapi.Version, error) {
	v, err := m.versions.TriggerVersion(ctx, acct, module, id, triggeredBy)
	if err != nil {
		return registryapi.Version{}, err //nolint:wrapcheck // the service names the refusal
	}
	return versionOf(v), nil
}
