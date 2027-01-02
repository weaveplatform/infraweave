package vcshttp

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
)

// WithModules binds the registry's modules, whose source the module
// operations of this partial read.
func (s Server) WithModules(m registryapi.Modules) Server { s.modules = m; return s }

// ModuleAttachableVcsIntegrations lists the integrations a module may
// bind, as attachableVCSIntegrationsForProviderInSpace lists them for the
// module's space and provider. The route has decided SPACE_READ on the
// module's space.
func (s Server) ModuleAttachableVcsIntegrations(
	ctx context.Context,
	req api.ModuleAttachableVcsIntegrationsRequestObject,
) (api.ModuleAttachableVcsIntegrationsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if s.modules == nil {
		return nil, missingModule(req.ModuleId)
	}
	m, err := s.modules.BySlug(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleError(req.ModuleId, err)
	}
	src, err := s.modules.Source(ctx, p.AccountID, m.ID)
	if err != nil {
		return nil, moduleError(req.ModuleId, err)
	}
	res, err := s.svc.AttachableIn(ctx, p, src.Space, src.Provider, page(req.Params.Cursor, req.Params.Limit))
	if err != nil {
		return nil, integrationError(err)
	}
	out, err := s.page(ctx, p, res)
	if err != nil {
		return nil, err
	}
	return api.ModuleAttachableVcsIntegrations200JSONResponse{Body: out}, nil
}

// moduleError answers a module the account lacks as one that does not
// exist.
func moduleError(slug string, err error) error {
	if errors.Is(err, registryapi.ErrNotFound) {
		return missingModule(slug)
	}
	return err //nolint:wrapcheck // the registry names the read
}

func missingModule(slug string) error {
	//nolint:wrapcheck // a problem, answered as it is
	return problem.NotFound.Error(fmt.Sprintf("No module %q in this account.", slug))
}
