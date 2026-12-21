package source

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// Modules is a Service as the registry reads a module's repository,
// through registryapi.ModuleSources, over the registry's modules.
type Modules struct {
	*Service
	Modules registryapi.Modules
}

var _ registryapi.ModuleSources = Modules{}

// Resolve implements registryapi.ModuleSources.
func (m Modules) Resolve(ctx context.Context, acct kernel.AccountID, module kernel.ULID, ref string) (registryapi.Commit, error) {
	src, repo, _, err := m.module(ctx, acct, module)
	if err != nil {
		return registryapi.Commit{}, err
	}
	c, err := src.ResolveRef(ctx, repo, ref)
	if err != nil {
		return registryapi.Commit{}, moduleError(ref, err)
	}
	return moduleCommit(c), nil
}

// File implements registryapi.ModuleSources.
func (m Modules) File(ctx context.Context, acct kernel.AccountID, module kernel.ULID, commit, path string) ([]byte, bool, error) {
	src, repo, _, err := m.module(ctx, acct, module)
	if err != nil {
		return nil, false, err
	}
	data, err := src.ReadFile(ctx, repo, commit, path)
	switch {
	case errors.Is(err, port.ErrNotFound):
		return nil, false, nil
	case errors.Is(err, port.ErrTooLarge), err == nil && len(data) > registryapi.MaxFileSize:
		return nil, false, fmt.Errorf("%w: %s at %s", registryapi.ErrTooLarge, path, commit)
	case err != nil:
		return nil, false, moduleError(commit, err)
	}
	return data, true, nil
}

// moduleCommit is c as the registry reads it.
func moduleCommit(c vcsapi.Commit) registryapi.Commit {
	return registryapi.Commit{
		Hash: c.Hash, Tag: c.Tag, URL: c.URL, Message: c.Message, AuthorName: c.AuthorName,
		AuthorLogin: c.AuthorLogin, Timestamp: c.Timestamp,
	}
}

// moduleError is a provider's failure to read ref of a module's
// repository as registryapi names it.
func moduleError(ref string, err error) error {
	switch {
	case errors.Is(err, port.ErrNotFound):
		return fmt.Errorf("%w: %s: %w", registryapi.ErrRefNotFound, ref, err)
	case errors.Is(err, port.ErrNoIntegration):
		return &kernel.Invalid{
			Detail: "The module's repository is reached only through a VCS integration.",
			Errors: []kernel.FieldError{{
				Pointer: "/vcsIntegrationId", Reason: kernel.ReasonRequired,
				Message: "The module names no integration and its provider has no default.",
			}},
		}
	case errors.Is(err, port.ErrRepositoryURL):
		return &kernel.Invalid{
			Detail: "The module's repository URL is not one infraweave reaches.",
			Errors: []kernel.FieldError{{
				Pointer: "/repositoryURL", Reason: kernel.ReasonRule,
				Message: "The repository URL must be an https URL without a credential, query or fragment.",
			}},
		}
	}
	return fmt.Errorf("vcs: read %s of a module's repository: %w", ref, err)
}

// module is the Source of the provider acct's module names, the module's
// repository as it reaches it, with the integration the module binds or
// its provider's default as it is now, and the module's source.
//
// ref: decision 0012 § "Integrations, the default and spaces"
func (m Modules) module(ctx context.Context, acct kernel.AccountID, module kernel.ULID) (port.Source, port.Repository, registryapi.ModuleSource, error) {
	ms, err := m.Modules.Source(ctx, acct, module)
	if err != nil {
		return nil, port.Repository{}, ms, err //nolint:wrapcheck // the registry names the read
	}
	src, repo, err := m.reach(ctx, acct, ms)
	return src, repo, ms, err
}

// reach is the Source of ms's provider and ms's repository as it reaches
// it, for a module's source whether or not a module row holds it yet.
func (m Modules) reach(ctx context.Context, acct kernel.AccountID, ms registryapi.ModuleSource) (port.Source, port.Repository, error) {
	src, ok := m.providers[ms.Provider]
	if !ok {
		return nil, port.Repository{}, &kernel.Invalid{
			Detail: fmt.Sprintf("The module's provider %s has no source infraweave reads.", ms.Provider),
			Errors: []kernel.FieldError{{
				Pointer: "/provider", Reason: kernel.ReasonRule,
				Message: fmt.Sprintf("Provider %s has no source infraweave reads.", ms.Provider),
			}},
		}
	}
	if ms.Detached {
		return nil, port.Repository{}, &kernel.Invalid{
			Detail: "The module's VCS integration was deleted.",
		}
	}
	repo := port.Repository{Namespace: ms.Namespace, Name: ms.Repository, URL: ms.URL}
	in, ok, err := m.integrations.Use(ctx, acct, ms.Provider, ms.Integration)
	if err != nil {
		return nil, port.Repository{}, err //nolint:wrapcheck // the store names the read
	}
	if ok {
		repo.Integration = &in
		if m.identities != nil {
			if err := m.identities.Check(ctx, acct, in.ID, repo.Namespace, repo.Name); err != nil {
				return nil, port.Repository{}, err //nolint:wrapcheck // the called boundary names the failed operation
			}
		}
	}
	return src, repo, nil
}
