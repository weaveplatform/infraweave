package http

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

// ModuleAttachableContexts lists the contexts the module may attach that
// the caller may read, by slug.
func (s Server) ModuleAttachableContexts(ctx context.Context, req api.ModuleAttachableContextsRequestObject) (api.ModuleAttachableContextsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.svc.ModuleAttachable(ctx, p, req.ModuleId, page(req.Params.Cursor, req.Params.Limit))
	if err != nil {
		return nil, contextError(err)
	}
	out, err := s.page(ctx, p, res)
	if err != nil {
		return nil, err
	}
	return api.ModuleAttachableContexts200JSONResponse{Body: out}, nil
}
