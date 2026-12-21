package http

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/apisearch"
)

// Modules lists the modules of the caller's account in the spaces it may
// read, by slug.
func (s Server) Modules(ctx context.Context, req api.ModulesRequestObject) (api.ModulesResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	in := search.Input{First: req.Params.Limit}
	if req.Params.Cursor != nil {
		in.After = *req.Params.Cursor
	}
	res, err := s.svc.Search(ctx, p, in)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read; a bad cursor is a problem
	}
	out := api.ModulePage{Items: make([]api.Module, 0, len(res.Edges))}
	for _, e := range res.Edges {
		v, err := s.view(ctx, p, e.Node)
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, v)
	}
	if res.HasNext {
		out.NextCursor = &res.End
	}
	return api.Modules200JSONResponse{Body: out}, nil
}

// SearchModules searches the modules of the caller's account in the
// spaces it may read. returnModuleSharing is accepted and changes
// nothing, since every module answered is the account's own.
func (s Server) SearchModules(ctx context.Context, req api.SearchModulesRequestObject) (api.SearchModulesResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.svc.Search(ctx, p, apisearch.Input(req.Body.Input))
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read; a refusal is answered as it is
	}
	out := api.SearchModulesOutput{
		Edges: make([]api.ModuleConnection, 0, len(res.Edges)), PageInfo: apisearch.PageInfo(res),
	}
	for _, e := range res.Edges {
		out.Edges = append(out.Edges, api.ModuleConnection{
			Cursor: e.Cursor, Node: api.ModuleRef{Id: e.Node.Slug},
		})
	}
	return api.SearchModules200JSONResponse{Body: out}, nil
}

// SearchModulesSuggestions lists the values the modules of the caller's
// account in the spaces it may read hold.
func (s Server) SearchModulesSuggestions(ctx context.Context, req api.SearchModulesSuggestionsRequestObject) (api.SearchModulesSuggestionsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	got, err := s.svc.Suggest(ctx, p, apisearch.SuggestionsInput(req.Body.Input))
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return api.SearchModulesSuggestions200JSONResponse{Body: apisearch.Suggestions(got)}, nil
}
