package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// WithRunViews returns s rendering a module's runs through v.
func (s Server) WithRunViews(v runsapi.ModuleRunViews) Server { s.runViews = v; return s }

// VersionProposeLocalWorkspace starts the test cases of the module's
// uploaded local workspace as TESTING runs by the caller, and answers
// them as the runs domain serves a module's run. No version is created.
//
// ref: report 15 § 5.2
// ref: capture C354
func (s Server) VersionProposeLocalWorkspace(ctx context.Context, req api.VersionProposeLocalWorkspaceRequestObject) (api.VersionProposeLocalWorkspaceResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Module(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleError(err)
	}
	var upload string
	var ids []string
	if req.Body != nil {
		upload = req.Body.Workspace
		if req.Body.TestIds != nil {
			ids = *req.Body.TestIds
		}
	}
	by := p.Login
	if by == "" {
		by = p.Caller()
	}
	runs, err := s.versions.ProposeWorkspace(ctx, p.AccountID, m.ID, upload, ids, by)
	switch {
	case errors.Is(err, registryapi.ErrLocalPreview):
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.Forbidden.Error("you have to enable local preview on this Module before you can trigger local workspace based Runs")
	case errors.Is(err, registryapi.ErrModuleDisabled):
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.InvalidState.Error("could not create runs: module is disabled")
	case err != nil:
		return nil, err //nolint:wrapcheck // a *kernel.Invalid is answered as it is
	}
	out, err := s.runs(ctx, p, m.ID, runs)
	if err != nil {
		return nil, err
	}
	return api.VersionProposeLocalWorkspace200JSONResponse{Body: out}, nil
}

// runs are p's runs of module as the runs domain serves them.
func (s Server) runs(ctx context.Context, p kernel.Principal, module kernel.ULID, ids []kernel.ULID) ([]api.Run, error) {
	out := make([]api.Run, 0, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	if s.runViews == nil {
		return nil, fmt.Errorf("%w: no runs domain renders a module's runs", kernel.ErrUnavailable)
	}
	views, err := s.runViews.Views(ctx, p, module, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the runs domain names the read
	}
	for _, v := range views {
		var r api.Run
		if err := json.Unmarshal(v, &r); err != nil {
			return nil, fmt.Errorf("registry: decode a run of module %s: %w", module, err)
		}
		out = append(out, r)
	}
	return out, nil
}
