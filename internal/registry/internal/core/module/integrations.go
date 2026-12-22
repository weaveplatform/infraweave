package module

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// BindIntegrations binds the vcs domain's check of the integration a
// module's write names, which internal/app hands the registry once the
// vcs domain is constructed.
func (s *Service) BindIntegrations(i registryapi.ModuleIntegrations) { s.integrations = i }

// BindSources binds the vcs domain's reads of a module's repository,
// which internal/app hands the registry once the vcs domain is
// constructed.
func (s *Service) BindSources(m registryapi.ModuleSources) { s.sources = m }

// bindIntegration binds m to the integration named, which must be of m's
// provider and in m's space or one it inherits from; a refusal points at
// vcsIntegrationId. A write that names none leaves m on its provider's
// default, which is read whenever the module's source is.
//
// ref: decision 0012 § "Integrations, the default and spaces"
func (s *Service) bindIntegration(ctx context.Context, m *port.Module, named *string) error {
	m.VCSIntegration = nil
	if named == nil {
		return nil
	}
	refused := &kernel.Invalid{Detail: invalidDetail, Errors: []kernel.FieldError{{
		Pointer: "/vcsIntegrationId", Reason: kernel.ReasonNotFound,
		Message: fmt.Sprintf("No %s VCS integration %q that the module's space reaches.",
			m.Provider, *named),
	}}}
	id, err := kernel.ParseULID(*named)
	if err != nil || s.integrations == nil {
		return refused
	}
	err = s.integrations.Bindable(ctx, m.Account, m.Space, m.Provider, id)
	if errors.Is(err, registryapi.ErrNoIntegration) {
		return refused
	}
	if err != nil {
		return err //nolint:wrapcheck // the vcs domain names the read
	}
	m.VCSIntegration = &id
	return nil
}

// checkBranch resolves m's branch on m's repository, before m is
// written and outside its transaction, since it calls the provider; it
// answers the branch's head, which m tracks. A branch the repository
// lacks is refused at pointer; a provider that does not answer is
// kernel.ErrUnavailable, as a stack's tracking answers it.
//
// ref: Spacelift as observed, 2026-12-19: branch 'no-such-branch' not found
func (s *Service) checkBranch(ctx context.Context, m port.Module, pointer string) (*string, error) {
	if s.sources == nil {
		return nil, nil //nolint:nilnil // no vcs domain is bound to resolve the branch
	}
	head, err := s.sources.Check(ctx, m.Account, SourceOf(m), m.Branch)
	if errors.Is(err, registryapi.ErrRefNotFound) {
		return nil, &kernel.Invalid{
			Detail: fmt.Sprintf("The module's repository has no branch %q.", m.Branch),
			Errors: []kernel.FieldError{{
				Pointer: pointer, Reason: kernel.ReasonNotFound,
				Message: fmt.Sprintf("The repository has no branch %q.", m.Branch),
			}},
		}
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // the vcs domain names the read
	}
	return &head, nil
}

// Resolve resolves ref of acct's module id's repository to its commit,
// through the bound reads of a module's repository; kernel.ErrUnavailable
// while none is bound.
func (s *Service) Resolve(ctx context.Context, acct kernel.AccountID, id kernel.ULID, ref string) (registryapi.Commit, error) {
	if s.sources == nil {
		return registryapi.Commit{}, fmt.Errorf("%w: no vcs domain reads module sources", kernel.ErrUnavailable)
	}
	return s.sources.Resolve(ctx, acct, id, ref) //nolint:wrapcheck // the vcs domain names the read
}

// SourceOf is m's source as the vcs domain reads it.
func SourceOf(m port.Module) registryapi.ModuleSource {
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
