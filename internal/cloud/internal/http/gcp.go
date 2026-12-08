package http

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/cloud/internal/core"
	api "github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

// StackIntegrationGcpCreate gives a stack its Google Cloud integration, or
// replaces its scopes.
func (s Server) StackIntegrationGcpCreate(ctx context.Context, req api.StackIntegrationGcpCreateRequestObject) (api.StackIntegrationGcpCreateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	i, err := s.svc.SetGCP(ctx, p, req.StackId, core.GCPInput{TokenScopes: req.Body.TokenScopes})
	if err != nil {
		return nil, cloudError(err)
	}
	return api.StackIntegrationGcpCreate200JSONResponse{Body: gcpView(i, true)}, nil
}

// StackIntegrationGcpDelete deletes a stack's Google Cloud integration
// with its service account and answers it not activated.
func (s Server) StackIntegrationGcpDelete(ctx context.Context, req api.StackIntegrationGcpDeleteRequestObject) (api.StackIntegrationGcpDeleteResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if _, _, err := s.svc.DeleteGCP(ctx, p, req.StackId); err != nil {
		return nil, cloudError(err)
	}
	return api.StackIntegrationGcpDelete200JSONResponse{Body: gcpView(core.GCPIntegration{}, false)}, nil
}

// gcpView is a stack's Google Cloud integration i as the API answers it,
// activated when found; one not found answers no account and no scopes.
func gcpView(i core.GCPIntegration, found bool) api.StackIntegrationGcp {
	if !found {
		return api.StackIntegrationGcp{TokenScopes: []string{}}
	}
	email := i.ServiceAccountEmail
	return api.StackIntegrationGcp{Activated: true, ServiceAccountEmail: &email, TokenScopes: i.TokenScopes}
}
