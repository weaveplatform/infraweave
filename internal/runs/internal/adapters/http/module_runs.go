package http

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/page"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
)

// ModuleRun answers one run of the module the path names, a test run or
// a task. A run of another module or of a stack, and an ID that names no
// run, answer as a run the module lacks. The route has decided SPACE_READ
// on the module's space.
func (s Server) ModuleRun(ctx context.Context, req api.ModuleRunRequestObject) (api.ModuleRunResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	ref, err := s.trigger.ModuleRef(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleRunError(err, req.ModuleId, req.Params.Id)
	}
	id, err := kernel.ParseULID(req.Params.Id)
	if err != nil {
		return nil, moduleRunMissing(req.ModuleId, req.Params.Id)
	}
	views, err := s.read.ModuleRuns(ctx, p, ref.ID, []kernel.ULID{id})
	if err != nil {
		return nil, moduleRunError(err, req.ModuleId, req.Params.Id)
	}
	body, err := s.traced(ctx, views[0])
	if err != nil {
		return nil, moduleRunError(err, req.ModuleId, req.Params.Id)
	}
	return api.ModuleRun200JSONResponse{Body: body}, nil
}

// WithModuleRange returns s listing a module's runs in a range through r.
func (s Server) WithModuleRange(r *read.ModuleRange) Server {
	s.moduleRange = r
	return s
}

// ModuleRunsInRange lists the runs of the module the path names created
// from start, inclusive, until end, exclusive, both Unix seconds at most
// eight days apart, oldest first. The route has decided SPACE_READ on the
// module's space.
func (s Server) ModuleRunsInRange(ctx context.Context, req api.ModuleRunsInRangeRequestObject) (api.ModuleRunsInRangeResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if s.moduleRange == nil {
		return nil, fmt.Errorf("%w: no module run reads", kernel.ErrUnavailable)
	}
	from, to, err := span(req.Params.Start, req.Params.End)
	if err != nil {
		return nil, err
	}
	ref, err := s.trigger.ModuleRef(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleRunError(err, req.ModuleId, "")
	}
	q := read.Query{Limit: kernel.PageLimit(req.Params.Limit), From: from, To: to}
	if c := req.Params.Cursor; c != nil {
		cur, err := page.Decode[string](moduleRangeList, *c)
		if err != nil {
			return nil, err //nolint:wrapcheck // a problem, answered as it is
		}
		id, err := kernel.ParseULID(cur.ID)
		if err != nil {
			//nolint:wrapcheck // as above
			return nil, problem.InvalidCursor.Error("The cursor names no run.")
		}
		q.After = &id
	}
	pg, err := s.moduleRange.Runs(ctx, p, ref.ID, q)
	if err != nil {
		return nil, err //nolint:wrapcheck // the read names the failure
	}
	out := api.RunPage{Items: make([]api.Run, len(pg.Views))}
	for i, v := range pg.Views {
		out.Items[i] = runOf(v)
	}
	if pg.More {
		// Encoding a string cannot fail.
		next, _ := page.Encode(moduleRangeList, kernel.Cursor[string]{ID: pg.Views[len(pg.Views)-1].Run.ID.String()})
		out.NextCursor = &next
	}
	return api.ModuleRunsInRange200JSONResponse{Body: out}, nil
}

// moduleRangeList names the cursors of a module's runs in a range.
const moduleRangeList = "module-runs-in-range"

// moduleRunError answers a module that is gone and a run the module
// lacks as not found.
func moduleRunError(err error, module, run string) error {
	if errors.Is(err, runsapi.ErrNoModule) {
		//nolint:wrapcheck // a problem, answered as it is
		return problem.NotFound.Error(fmt.Sprintf("No module %q in this account.", module))
	}
	if errors.Is(err, runsapi.ErrModuleRunNotFound) {
		return moduleRunMissing(module, run)
	}
	return err
}

func moduleRunMissing(module, run string) error {
	//nolint:wrapcheck // a problem, answered as it is
	return problem.NotFound.Error(fmt.Sprintf("No run %q of module %q.", run, module))
}
