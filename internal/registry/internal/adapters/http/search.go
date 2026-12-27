package http

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/apisearch"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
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
	tags, err := s.pageTags(ctx, p, res.Edges)
	if err != nil {
		return nil, err
	}
	out := api.ModulePage{Items: make([]api.Module, 0, len(res.Edges))}
	for _, e := range res.Edges {
		v, err := s.tagged(ctx, p, e.Node, tags[e.Node.ID])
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

// pageTags reads the tags of a page's modules' repositories, by module.
func (s Server) pageTags(ctx context.Context, p kernel.Principal, page []search.Edge[port.Module]) (map[kernel.ULID][]string, error) {
	modules := make([]port.Module, len(page))
	for i, e := range page {
		modules[i] = e.Node
	}
	return s.svc.RepositoryTags(ctx, p.AccountID, modules) //nolint:wrapcheck // the vcs domain names the read
}

// SearchModules searches the modules of the caller's account in the
// spaces it may read, each answered as the module's view. With
// returnModuleSharing, the last page goes on with the modules shared to
// the caller, each as a consumer reads it; their edges carry the cursor
// of the page's last own edge, so no page follows them.
//
// ref: decision 0014 § "Sharing"; DV-150
func (s Server) SearchModules(ctx context.Context, req api.SearchModulesRequestObject) (api.SearchModulesResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	in := apisearch.Input(req.Body.Input)
	res, err := s.svc.Search(ctx, p, in)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read; a refusal is answered as it is
	}
	tags, err := s.pageTags(ctx, p, res.Edges)
	if err != nil {
		return nil, err
	}
	out := api.SearchModulesOutput{
		Edges: make([]api.ModuleConnection, 0, len(res.Edges)), PageInfo: apisearch.PageInfo(res),
	}
	for _, e := range res.Edges {
		v, err := s.tagged(ctx, p, e.Node, tags[e.Node.ID])
		if err != nil {
			return nil, err
		}
		out.Edges = append(out.Edges, api.ModuleConnection{Cursor: e.Cursor, Node: v})
	}
	if res.HasNext || !returnsSharing(req.Body.ReturnModuleSharing) || s.sharing == nil {
		return api.SearchModules200JSONResponse{Body: out}, nil
	}
	shared, err := s.sharing.Searched(ctx, p, in.Predicates, in.FullText)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	for _, sm := range shared {
		v, err := s.consumerView(ctx, sm.Module)
		if err != nil {
			return nil, err
		}
		out.Edges = append(out.Edges, api.ModuleConnection{Cursor: res.End, Node: v})
	}
	return api.SearchModules200JSONResponse{Body: out}, nil
}

// returnsSharing reports whether a search's returnModuleSharing is set.
func returnsSharing(flag *bool) bool { return flag != nil && *flag }

// SearchModulesSuggestions lists the values the modules of the caller's
// account in the spaces it may read hold; with returnModuleSharing, its
// count also counts the modules shared to the caller that the predicates
// keep.
func (s Server) SearchModulesSuggestions(ctx context.Context, req api.SearchModulesSuggestionsRequestObject) (api.SearchModulesSuggestionsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	in := apisearch.SuggestionsInput(req.Body.Input)
	got, err := s.svc.Suggest(ctx, p, in)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	if returnsSharing(req.Body.ReturnModuleSharing) && s.sharing != nil {
		shared, err := s.sharing.Searched(ctx, p, in.Predicates, in.FullText)
		if err != nil {
			return nil, err //nolint:wrapcheck // the store names the read
		}
		got.Count += len(shared)
	}
	return api.SearchModulesSuggestions200JSONResponse{Body: apisearch.Suggestions(got)}, nil
}
