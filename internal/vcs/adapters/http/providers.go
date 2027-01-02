package vcshttp

import (
	"context"
	"slices"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	cursors "github.com/weaveplatform/infraweave/internal/platform/httpkit/page"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// Providers lists the VCS providers a source in the caller's account
// may name.
func (s Server) Providers(ctx context.Context, req api.ProvidersRequestObject) (api.ProvidersResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	names, err := s.svc.Providers(ctx, p)
	if err != nil {
		return nil, integrationError(err)
	}
	body, err := providerPage(names, req.Params.Cursor, req.Params.Limit)
	if err != nil {
		return nil, err
	}
	return api.Providers200JSONResponse{Body: body}, nil
}

// ProvidersInSpace lists the VCS providers a source in the space the
// query names may name.
func (s Server) ProvidersInSpace(ctx context.Context, req api.ProvidersInSpaceRequestObject) (api.ProvidersInSpaceResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	names, err := s.svc.ProvidersInSpace(ctx, p, req.Params.Id)
	if err != nil {
		return nil, integrationError(err)
	}
	body, err := providerPage(names, req.Params.Cursor, req.Params.Limit)
	if err != nil {
		return nil, err
	}
	return api.ProvidersInSpace200JSONResponse{Body: body}, nil
}

// providersList names the VCS provider lists' cursors.
const providersList = "vcs-providers"

// providerPage is the page of names after cursor, up to limit long; a
// *problem.Error of type invalid-cursor for a cursor the list did not
// issue or whose provider the list no longer holds.
func providerPage(names []string, cursor *api.Cursor, limit *api.Limit) (api.VCSProviderPage, error) {
	from := 0
	if cursor != nil {
		c, err := cursors.Decode[string](providersList, *cursor)
		if err != nil {
			return api.VCSProviderPage{}, err //nolint:wrapcheck // a problem, answered as it is
		}
		i := slices.Index(names, c.Key)
		if i < 0 {
			//nolint:wrapcheck // a problem, answered as it is
			return api.VCSProviderPage{}, problem.InvalidCursor.Error("The cursor's position is not a VCS provider.")
		}
		from = i + 1
	}
	rest := names[from:]
	n := min(len(rest), int(kernel.PageLimit(limit)))
	out := api.VCSProviderPage{Items: make([]api.VCSProvider, 0, n)}
	for _, name := range rest[:n] {
		out.Items = append(out.Items, api.VCSProvider(name))
	}
	if n < len(rest) {
		next, err := cursors.Encode(providersList, kernel.Cursor[string]{Key: rest[n-1], ID: rest[n-1]})
		if err != nil {
			return api.VCSProviderPage{}, err //nolint:wrapcheck // encoding a string cannot fail
		}
		out.NextCursor = &next
	}
	return out, nil
}
