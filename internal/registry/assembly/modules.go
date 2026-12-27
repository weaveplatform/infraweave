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

func (m modules) Hold(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error {
	err := m.store.Hold(ctx, acct, id)
	if errors.Is(err, port.ErrNotFound) {
		return registryapi.ErrNotFound
	}
	return err //nolint:wrapcheck // the store names the lock
}

// moduleOf is a store read as the port answers it.
func moduleOf(m port.Module, err error) (registryapi.Module, error) {
	if errors.Is(err, port.ErrNotFound) {
		return registryapi.Module{}, registryapi.ErrNotFound
	}
	if err != nil {
		return registryapi.Module{}, err //nolint:wrapcheck // the store names the read
	}
	var description string
	if m.Description != nil {
		description = *m.Description
	}
	return registryapi.Module{
		ID: m.ID, Slug: m.Slug, Name: m.Name, Description: description, Provider: m.TerraformProvider, Space: m.Space,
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
			Labels: slices.Clone(mod.Labels), Namespace: mod.Namespace, Repository: mod.Repository, Branch: mod.Branch,
			ProjectRoot: mod.ProjectRoot, Provider: mod.Provider, Disabled: mod.Disabled, CreatedAt: mod.CreatedAt,
		}
	}
	return out, nil
}

func (m modules) ByRepository(ctx context.Context, acct kernel.AccountID, integration kernel.ULID, defaults []string, namespace, name string) ([]registryapi.Module, error) {
	if defaults == nil {
		defaults = []string{}
	}
	ms, err := m.store.ByRepository(ctx, acct, integration, defaults, namespace, name)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make([]registryapi.Module, len(ms))
	for i, mod := range ms {
		out[i], _ = moduleOf(mod, nil)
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

func (m modules) PushVersion(ctx context.Context, pv registryapi.PushedVersion) (registryapi.Version, error) {
	v, err := m.versions.PushVersion(ctx, pv)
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

func (m modules) Pushed(ctx context.Context, p registryapi.Push) error {
	err := m.versions.Pushed(ctx, p)
	if errors.Is(err, port.ErrNotFound) {
		return registryapi.ErrNotFound
	}
	return err //nolint:wrapcheck // the service names the write
}

// PushFacts reads acct's module id as a push policy reads it.
//
// ref: decision 0009 § "Push input"; Spacelift as observed, 2026-12-19
func (m modules) PushFacts(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (registryapi.PushFacts, error) {
	mod, err := m.store.ByID(ctx, acct, id)
	if errors.Is(err, port.ErrNotFound) {
		return registryapi.PushFacts{}, registryapi.ErrNotFound
	} else if err != nil {
		return registryapi.PushFacts{}, err //nolint:wrapcheck // the store names the read
	}
	current := "0.0.0"
	latest, err := m.versions.Latest(ctx, acct, id)
	switch {
	case err == nil:
		current = latest.Number.String()
	case !errors.Is(err, version.ErrNotFound):
		return registryapi.PushFacts{}, err //nolint:wrapcheck // the store names the read
	}
	facts := registryapi.PushFacts{
		ID: mod.ID, Slug: mod.Slug, Name: mod.Name, Namespace: mod.Namespace, Repository: mod.Repository,
		Branch: mod.Branch, TerraformProvider: mod.TerraformProvider, Administrative: mod.Administrative,
		Labels: slices.Clone(mod.Labels), Space: mod.Space, WorkerPool: mod.WorkerPool, CurrentVersion: current,
	}
	if mod.ProjectRoot != nil {
		facts.ProjectRoot = *mod.ProjectRoot
	}
	return facts, nil
}

func (m modules) ProposeWorkspace(ctx context.Context, acct kernel.AccountID, module kernel.ULID, upload string, testIDs []string, by string) ([]kernel.ULID, error) {
	return m.versions.ProposeWorkspace(ctx, acct, module, upload, testIDs, by) //nolint:wrapcheck // the service names the refusal
}

func (m modules) CommitTests(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID, sha string) ([]registryapi.CommitTest, error) {
	runs, err := m.versions.CommitTestRuns(ctx, acct, ids, sha)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make([]registryapi.CommitTest, len(runs))
	for i, r := range runs {
		out[i] = registryapi.CommitTest{Module: r.Module, Name: r.Name, Run: r.Run, Negative: r.Negative, Passed: r.Passed}
	}
	return out, nil
}
