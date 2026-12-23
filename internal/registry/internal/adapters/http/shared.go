package http

import (
	"bytes"
	"context"
	"slices"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/page"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// sharedList names sharedModulesV2's cursors.
const sharedList = "sharedModulesV2"

// SharedModulesV2 lists the shares the caller consumes a module through,
// by share ID, each answered with only the members a consumer reads.
// The route decides nothing: the read rule filters what is listed.
//
// ref: decision 0014 § "Sharing"
func (s Server) SharedModulesV2(ctx context.Context, req api.SharedModulesV2RequestObject) (api.SharedModulesV2ResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var after kernel.ULID
	if req.Params.Cursor != nil {
		c, err := page.Decode[string](sharedList, *req.Params.Cursor)
		if err != nil {
			return nil, err //nolint:wrapcheck // a problem, answered as it is
		}
		if after, err = kernel.ParseULID(c.ID); err != nil {
			//nolint:wrapcheck // as above
			return nil, problem.InvalidCursor.Error("The cursor's position is not of its list.")
		}
	}
	all, err := s.sharing.SharedWith(ctx, p)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	slices.SortFunc(all, func(a, b port.SharedModule) int { return bytes.Compare(a.Share.ID[:], b.Share.ID[:]) })
	if req.Params.Cursor != nil {
		all = slices.DeleteFunc(all, func(sm port.SharedModule) bool {
			return bytes.Compare(sm.Share.ID[:], after[:]) <= 0
		})
	}
	out := api.ModuleSharePage{Items: []api.ModuleShare{}}
	if n := int(kernel.PageLimit(req.Params.Limit)); len(all) > n {
		all = all[:n]
		last := all[n-1].Share.ID.String()
		next, err := page.Encode(sharedList, kernel.Cursor[string]{Key: last, ID: last})
		if err != nil {
			return nil, err //nolint:wrapcheck // encoding a string cannot fail
		}
		out.NextCursor = &next
	}
	for _, sm := range all {
		v, err := s.sharesView(ctx, sm.Module, []port.ModuleShare{sm.Share})
		if err != nil {
			return nil, err
		}
		out.Items = append(out.Items, v...)
	}
	return api.SharedModulesV2200JSONResponse{Body: out}, nil
}
