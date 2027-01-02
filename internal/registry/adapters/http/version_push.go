package registryhttp

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
)

// VersionPush releases a version of the module the path names from the
// tarball the body's URL serves, by the caller.
//
// ref: decision 0014 § "Constraints"
// ref: capture C131
func (s Server) VersionPush(ctx context.Context, req api.VersionPushRequestObject) (api.VersionPushResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Module(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleError(err)
	}
	pv := registryapi.PushedVersion{Account: p.AccountID, Module: m.ID, TriggeredBy: p.Login, By: p}
	if b := req.Body; b != nil {
		pv.Number, pv.CommitSHA, pv.CommitMessage, pv.TarballURL = b.Version, b.CommitSha, b.CommitMessage, b.TarballURL
	}
	v, err := s.versions.PushVersion(ctx, pv)
	if err != nil {
		return nil, err //nolint:wrapcheck // a *kernel.Invalid is answered as it is
	}
	view, err := s.versionView(ctx, p, m, v)
	if err != nil {
		return nil, err
	}
	return api.VersionPush200JSONResponse{Body: view}, nil
}
