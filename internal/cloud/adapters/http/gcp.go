package cloudhttp

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	api "github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

// StackIntegrationGcpCreate gives a stack its Google Cloud integration, or
// replaces its scopes and members.
func (s Server) StackIntegrationGcpCreate(ctx context.Context, req api.StackIntegrationGcpCreateRequestObject) (api.StackIntegrationGcpCreateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	b := req.Body
	i, err := s.svc.SetGCP(ctx, p, req.StackId, integration.GCPInput{
		TokenScopes: b.TokenScopes, Worker: deref(b.GenerateCredentialsInWorker),
		WorkloadIdentityProvider: deref(b.WorkloadIdentityProvider), ServiceAccountEmail: deref(b.ServiceAccountEmail),
		Audience: deref(b.Audience),
	})
	if err != nil {
		return nil, cloudError(err)
	}
	return api.StackIntegrationGcpCreate200JSONResponse{Body: gcpView(i, true)}, nil
}

// StackIntegrationGcpDelete deletes a stack's Google Cloud integration
// with the service account the installation created for it and answers it
// not activated.
func (s Server) StackIntegrationGcpDelete(ctx context.Context, req api.StackIntegrationGcpDeleteRequestObject) (api.StackIntegrationGcpDeleteResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if _, _, err := s.svc.DeleteGCP(ctx, p, req.StackId); err != nil {
		return nil, cloudError(err)
	}
	return api.StackIntegrationGcpDelete200JSONResponse{Body: gcpView(integration.GCPIntegration{}, false)}, nil
}

// gcpView is a stack's Google Cloud integration i as the API answers it,
// activated when found, naming its provider when its worker generates the
// token; one not found answers no account and no scopes.
func gcpView(i integration.GCPIntegration, found bool) api.StackIntegrationGcp {
	if !found {
		return api.StackIntegrationGcp{TokenScopes: []string{}}
	}
	email := i.ServiceAccountEmail
	v := api.StackIntegrationGcp{
		Activated: true, ServiceAccountEmail: &email, TokenScopes: i.TokenScopes, GenerateCredentialsInWorker: i.Worker,
	}
	if i.Worker {
		provider := i.WorkloadIdentityProvider
		v.WorkloadIdentityProvider = &provider
	}
	return v
}
