package configurationhttp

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

// ModuleConfigElement reads a module's config element by its ID.
func (s Server) ModuleConfigElement(ctx context.Context, req api.ModuleConfigElementRequestObject) (api.ModuleConfigElementResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	e, err := s.svc.ModuleElement(ctx, p.AccountID, req.ModuleId, req.Params.Id)
	if err != nil {
		return nil, elementError(err, req.Params.Id, "module")
	}
	return api.ModuleConfigElement200JSONResponse{Body: elementView(e)}, nil
}
