package http

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/external"
)

// WithExternal is s serving the marking of external dependencies through
// e.
func (s Server) WithExternal(e *external.Service) Server {
	s.external = e
	return s
}

// RunExternalDependencyMarkAsCompleted marks an external dependency on
// every run of the caller's account that carries it. The route has
// decided SPACE_WRITE in some space of the account; the marking decides it
// in the space of each carrying run's stack.
func (s Server) RunExternalDependencyMarkAsCompleted(
	ctx context.Context, req api.RunExternalDependencyMarkAsCompletedRequestObject,
) (api.RunExternalDependencyMarkAsCompletedResponseObject, error) {
	p, ok := kernel.PrincipalFrom(ctx)
	if !ok {
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.Unauthenticated.Error("The request carries no valid credential.")
	}
	var status external.Status
	if req.Body != nil {
		status = external.Status(req.Body.Status)
	}
	got, err := s.external.Mark(ctx, p, req.DependencyId, status)
	if denied, ok := errors.AsType[*external.Denied](err); ok {
		return nil, forbidden(denied.Action,
			"Marking the external dependency needs SPACE_WRITE in the space of each run that carries it.")
	}
	if errors.Is(err, external.ErrCompleted) {
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.InvalidState.Error("The external dependency is already completed.")
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // a *kernel.Invalid or the store's failure, answered as it is
	}
	return api.RunExternalDependencyMarkAsCompleted200JSONResponse{
		Body: api.RunExternalDependencyMarkResult{
			Phantom: got.Phantom, Status: api.RunExternalDependencyStatus(got.Status),
		},
	}, nil
}

// externalOf is deps as the API answers a run's external dependencies.
func externalOf(deps []external.Dependency) []api.RunExternalDependency {
	out := make([]api.RunExternalDependency, len(deps))
	for i, d := range deps {
		out[i] = api.RunExternalDependency{
			Id: d.ID, Status: api.RunExternalDependencyStatus(d.Status),
			CreatedAt: unix(d.CreatedAt.Unix()),
		}
		if d.CompletedAt != nil {
			at := unix(d.CompletedAt.Unix())
			out[i].CompletedAt = &at
		}
	}
	return out
}
