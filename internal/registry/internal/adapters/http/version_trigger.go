package http

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// VersionTrigger tests a FAILED version of the module the path names
// again, as a new version of its number, by the caller. A version that is
// not FAILED answers as one the module lacks.
//
// ref: Spacelift as observed, 2026-12-19: on an ACTIVE version "not found"; while another record of the number is PENDING "version already exists for this stack/module"
func (s Server) VersionTrigger(ctx context.Context, req api.VersionTriggerRequestObject) (api.VersionTriggerResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Module(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleError(err)
	}
	id, err := kernel.ParseULID(req.VersionId)
	if err != nil {
		return nil, versionMissing(req.VersionId)
	}
	v, err := s.versions.TriggerVersion(ctx, p.AccountID, m.ID, id, p.Login)
	if _, inUse := errors.AsType[*version.InUseError](err); inUse {
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.AlreadyExists.Error("version already exists for this stack/module")
	}
	if errors.Is(err, registryapi.ErrModuleDisabled) {
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.InvalidState.Error("couldn't trigger version: can not trigger version on a disabled module")
	}
	if errors.Is(err, version.ErrNotFound) {
		return nil, versionMissing(req.VersionId)
	} else if err != nil {
		return nil, err //nolint:wrapcheck // a *kernel.Invalid is answered as it is
	}
	view, err := s.versionView(ctx, p, m, v)
	if err != nil {
		return nil, err
	}
	return api.VersionTrigger200JSONResponse{Body: view}, nil
}
