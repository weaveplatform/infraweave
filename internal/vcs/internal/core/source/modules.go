package source

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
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

// Check implements registryapi.ModuleSources over the resolver Resolve
// uses, through the integration src binds or its provider's default. A
// module's write checks its source, so its repository's tags are listed from
// here.
func (m Modules) Check(ctx context.Context, acct kernel.AccountID, src registryapi.ModuleSource, branch string) (string, error) {
	s, repo, err := m.reach(ctx, acct, src)
	if err != nil {
		return "", err
	}
	c, err := s.ResolveRef(ctx, repo, branch)
	if err != nil {
		return "", moduleError(branch, err)
	}
	if m.tags != nil {
		if err := m.tags.Use(ctx, acct, repo); err != nil {
			return "", err //nolint:wrapcheck // the tag service names the write
		}
	}
	return c.Hash, nil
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

// Tree implements registryapi.ModuleSources: it fetches with the
// integration's credential, as its provider's port.GitCredentials gives
// it, or with none for a repository reached through no integration.
func (m Modules) Tree(ctx context.Context, acct kernel.AccountID, module kernel.ULID, commit, root string, limit int64) (registryapi.Tree, error) {
	src, repo, _, err := m.module(ctx, acct, module)
	if err != nil {
		return nil, err
	}
	f := port.Fetch{URL: src.SourceURL(repo, commit), Commit: commit, Root: root, Limit: limit}
	if wh, ok := src.(port.WholeHistory); ok {
		f.WholeHistory = wh.WholeHistory()
	}
	if repo.Integration != nil {
		ctx = outbound.About(ctx, repo.Integration.Subject())
		cred, err := m.fetchCredential(ctx, src, repo, "module "+module.String())
		if err != nil {
			return nil, err
		}
		f.Credential = cred
	}
	t, err := m.fetcher.Fetch(ctx, f)
	if errors.Is(err, port.ErrTooLarge) {
		return nil, fmt.Errorf("%w: %s at %s: %w", registryapi.ErrTooLarge, root, commit, err)
	}
	if err != nil {
		return nil, moduleError(commit, err)
	}
	return t, nil
}

// ModuleRuns is Modules as the runs domain's runsapi.ModuleRunSources: a
// module's run's source at its handover. Runs.Release deletes its
// archive, as it does a stack's run's.
type ModuleRuns struct{ Modules }

var _ runsapi.ModuleRunSources = ModuleRuns{}

// Source implements runsapi.ModuleRunSources: the run's archive of req's
// commit of the module's repository, as Runs.Source builds a stack's
// run's, of the module's project root's tree alone with no .git.
//
// ref: decision 0012 § "Source access for runs"
func (m ModuleRuns) Source(ctx context.Context, acct kernel.AccountID, module, run kernel.ULID, req runsapi.SourceRequest) (runsapi.Source, error) {
	src, repo, ms, err := m.module(ctx, acct, module)
	if err != nil {
		return runsapi.Source{}, err
	}
	key := archiveKey(acct, run)
	if err := m.archive(ctx, src, repo, key, "module "+module.String(), ms.ProjectRoot, req); err != nil {
		return runsapi.Source{}, err
	}
	return runsapi.Source{Archive: key}, nil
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
