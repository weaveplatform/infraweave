package assembly

import (
	"context"
	"errors"
	"fmt"
	"slices"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// moduleOwners is runsapi.ModuleOwners over the store, the module
// service's reads of a module's repository, and the configuration
// domain's contexts and environment, which resolve a module's elements.
type moduleOwners struct {
	store       *pg.Store
	svc         *module.Service
	contexts    configapi.ModuleConfiguration
	environment configapi.Environment
}

// ModuleOwners reads the module a run is created for, the back edge
// internal/app binds in the runs domain, whose tasks name a module by
// its ID.
func (d *Domain) ModuleOwners() runsapi.ModuleOwners {
	return moduleOwners{store: d.store, svc: d.svc, contexts: d.contexts, environment: d.environment}
}

func (o moduleOwners) BySlug(ctx context.Context, acct kernel.AccountID, slug string) (runsapi.ModuleRef, error) {
	m, err := o.store.BySlug(ctx, acct, slug, port.NoLock)
	if errors.Is(err, port.ErrNotFound) {
		return runsapi.ModuleRef{}, fmt.Errorf("%w: %s", runsapi.ErrNoModule, slug)
	}
	if err != nil {
		return runsapi.ModuleRef{}, err //nolint:wrapcheck // the store names the read
	}
	return runsapi.ModuleRef{ID: m.ID, Space: m.Space}, nil
}

// Request reads the module's row and its tracked commit, whose message,
// author and time the row does not hold, so the module's repository
// answers them for the hash the row holds.
func (o moduleOwners) Request(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (runsapi.Module, []runsapi.ConfigElement, error) {
	m, err := o.store.ByID(ctx, acct, id)
	if errors.Is(err, port.ErrNotFound) {
		return runsapi.Module{}, nil, fmt.Errorf("%w: %s", runsapi.ErrNoModule, id)
	}
	if err != nil {
		return runsapi.Module{}, nil, err //nolint:wrapcheck // the store names the read
	}
	if m.TrackedCommit == nil {
		return runsapi.Module{}, nil, fmt.Errorf("%w: %s", runsapi.ErrModuleNoCommit, m.Slug)
	}
	c, err := o.svc.Resolve(ctx, acct, m.ID, *m.TrackedCommit)
	if err != nil {
		return runsapi.Module{}, nil, err //nolint:wrapcheck // the vcs domain names the read
	}
	elements, err := o.elements(ctx, acct, m.ID)
	if err != nil {
		return runsapi.Module{}, nil, err
	}
	out := runsapi.Module{
		ID: m.ID, Slug: m.Slug, Name: m.Name, TerraformProvider: m.TerraformProvider, Provider: m.Provider,
		Space:  m.Space,
		Labels: slices.Clone(m.Labels), Administrative: m.Administrative, WorkerPool: m.WorkerPool,
		Namespace: m.Namespace, Repository: m.Repository, Branch: m.Branch,
		TrackedCommit: runsapi.Commit{
			Hash: c.Hash, Tag: c.Tag, URL: c.URL, Message: c.Message, AuthorName: c.AuthorName,
			AuthorLogin: c.AuthorLogin, Timestamp: c.Timestamp,
		},
		SparsePaths: slices.Clone(m.SparsePaths), WorkflowTool: m.WorkflowTool,
	}
	if m.ProjectRoot != nil {
		out.ProjectRoot = *m.ProjectRoot
	}
	if m.RunnerImage != nil {
		out.RunnerImage = *m.RunnerImage
	}
	return out, elements, nil
}

// elements resolves acct's module's own elements and those of the
// contexts attached to it, by the precedence the module's view shows.
// Without the configuration domain no run can carry the module's
// environment, so it is kernel.ErrUnavailable rather than none.
func (o moduleOwners) elements(ctx context.Context, acct kernel.AccountID, id kernel.ULID) ([]runsapi.ConfigElement, error) {
	if o.contexts == nil || o.environment == nil {
		return nil, fmt.Errorf("%w: no configuration domain resolves module %s's environment", kernel.ErrUnavailable, id)
	}
	as, own, err := o.svc.Configuration(ctx, acct, id)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	attached, err := o.contexts.AttachedContexts(ctx, acct, as)
	if err != nil {
		return nil, err //nolint:wrapcheck // the configuration domain names the read
	}
	in := configapi.ResolveRequest{Elements: own}
	for _, c := range attached {
		in.Contexts = append(in.Contexts, configapi.ContextPriority{
			Context: c.Attachment.Context, Priority: c.Attachment.Priority, Auto: c.Attachment.Auto,
		})
	}
	resolved, err := o.environment.ResolveFor(ctx, acct, in)
	if err != nil {
		return nil, err //nolint:wrapcheck // the configuration domain names the read
	}
	out := make([]runsapi.ConfigElement, 0, len(resolved.Elements))
	for _, e := range resolved.Elements {
		var value []byte
		if e.Value != nil {
			value = e.Value.Reveal()
		}
		out = append(out, runsapi.ConfigElement{
			Name: e.Name, FileMount: e.FileMount, WriteOnly: e.WriteOnly, FileMode: e.FileMode,
			Checksum: e.Checksum, Value: value,
		})
	}
	return out, nil
}
