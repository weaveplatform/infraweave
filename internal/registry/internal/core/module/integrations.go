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
