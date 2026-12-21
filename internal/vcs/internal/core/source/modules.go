package source

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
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
// uses, through the integration src binds or its provider's default.
func (m Modules) Check(ctx context.Context, acct kernel.AccountID, src registryapi.ModuleSource, branch string) (string, error) {
	s, repo, err := m.reach(ctx, acct, src)
	if err != nil {
		return "", err
	}
	c, err := s.ResolveRef(ctx, repo, branch)
	if err != nil {
		return "", moduleError(branch, err)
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

// Tree implements registryapi.ModuleSources: it fetches with a token
// minted for the fetch that reads the module's repository alone, where
// its provider is a port.Minter and the integration may mint one, and
// revokes it once the fetch ends; otherwise with the integration's own
// token, where its provider is a port.Lender, or with none for a
// repository reached through no integration.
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
		cred, revoke, err := m.fetchCredential(ctx, src, repo, module)
		if err != nil {
			return nil, err
		}
		defer revoke()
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

// fetchCredential is the credential a fetch of repo reads it with, and
// what revokes it once the fetch ends, by a context the fetch's deadline
// does not end, so a fetch that runs out of time still revokes its token.
// A token that fails to revoke is logged and expires alone.
func (m Modules) fetchCredential(ctx context.Context, src port.Source, repo port.Repository, module kernel.ULID) (*port.Credential, func(), error) {
	if minter, ok := src.(port.Minter); ok {
		c, err := minter.Mint(ctx, repo, "infraweave-module-"+module.String(), m.fetchExpiry(ctx))
		switch {
		case err == nil:
			revoke := func() {
				if c.ID == "" {
					return
				}
				if err := minter.Revoke(context.WithoutCancel(ctx), repo, c.ID); err != nil {
					m.log.WarnContext(ctx, "a module fetch's token was not revoked and expires alone",
						slog.String("module", module.String()), slog.Any("error", err))
				}
			}
			return &c, revoke, nil
		case !errors.Is(err, port.ErrCannotMint):
			return nil, nil, fmt.Errorf("vcs: mint module %s's fetch token: %w", module, err)
		}
	}
	l, ok := src.(port.Lender)
	if !ok {
		return nil, nil, fmt.Errorf("%w: %s for module %s", ErrNoCredential, repo.Integration.Provider, module)
	}
	c := l.Lend(*repo.Integration)
	return &c, func() {}, nil
}

// fetchExpiry is when a fetch's token expires: the UTC midnight after
// ctx's deadline, or after a TokenLife from now for a fetch with none. A
// provider that takes an expiry date rounds the time down to its day and
// expires the token at that day's start, which for a deadline later today
// has already passed; a fetch revokes its token as it ends, so the day it
// may outlive the deadline by is never used.
//
// ref: https://docs.gitlab.com/user/project/settings/project_access_tokens/ "The token expires at midnight UTC on that date."
func (m Modules) fetchExpiry(ctx context.Context) time.Time {
	end, ok := ctx.Deadline()
	if !ok {
		end = m.now().Add(TokenLife)
	}
	end = end.UTC()
	return time.Date(end.Year(), end.Month(), end.Day()+1, 0, 0, 0, 0, time.UTC)
}

// ModuleRuns is Modules as the runs domain's runsapi.ModuleRunSources: a
// module's run's source at its handover. Runs.Release releases its
// credential, as it does a stack's run's.
type ModuleRuns struct{ Modules }

var _ runsapi.ModuleRunSources = ModuleRuns{}

// Source implements runsapi.ModuleRunSources: the URL the module's
// repository serves commit at, the module's project root, and the run's
// credential, minted and kept under the module where its provider
// narrows one, as a stack's run's is under its stack.
//
// ref: decision 0012 § "Source access for runs"
func (m ModuleRuns) Source(ctx context.Context, acct kernel.AccountID, module, run kernel.ULID, commit string) (runsapi.Source, error) {
	src, repo, ms, err := m.module(ctx, acct, module)
	if err != nil {
		return runsapi.Source{}, err
	}
	out := runsapi.Source{URL: src.SourceURL(repo, commit), Root: ms.ProjectRoot}
	c, err := m.runCredential(ctx, src, repo, Token{Account: acct, Run: run, Module: module})
	if err != nil || c == nil {
		return out, err
	}
	out.Credential = &runsapi.SourceCredential{Username: c.Username, Token: c.Token, Narrowed: c.Narrowed}
	return out, nil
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
