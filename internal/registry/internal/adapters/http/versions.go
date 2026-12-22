package http

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/page"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// WithVersions returns s serving module versions through v.
func (s Server) WithVersions(v *version.Service) Server { s.versions = v; return s }

// VersionCreate releases a version of the module the path names.
func (s Server) VersionCreate(ctx context.Context, req api.VersionCreateRequestObject) (api.VersionCreateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Module(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleError(err)
	}
	nv := registryapi.NewVersion{Account: p.AccountID, Module: m.ID, TriggeredBy: p.Login}
	if req.Body != nil && req.Body.Version != nil {
		nv.Number = *req.Body.Version
	}
	if req.Body != nil && req.Body.CommitSha != nil {
		nv.CommitSHA = *req.Body.CommitSha
	}
	v, err := s.versions.CreateVersion(ctx, nv)
	if errors.Is(err, registryapi.ErrNoIntegration) {
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.InvalidState.Error("The module's VCS integration no longer reaches its repository.")
	} else if err != nil {
		return nil, err //nolint:wrapcheck // a *kernel.Invalid is answered as it is
	}
	view, err := s.versionView(ctx, m, v)
	if err != nil {
		return nil, err
	}
	return api.VersionCreate201JSONResponse{Body: view}, nil
}

// ModuleVersion answers one version of the module the path names.
func (s Server) ModuleVersion(ctx context.Context, req api.ModuleVersionRequestObject) (api.ModuleVersionResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Module(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleError(err)
	}
	id, err := kernel.ParseULID(req.Params.Id)
	if err != nil {
		return nil, versionMissing(req.Params.Id)
	}
	v, err := s.versions.Version(ctx, p.AccountID, m.ID, id)
	if errors.Is(err, version.ErrNotFound) {
		return nil, versionMissing(req.Params.Id)
	} else if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	view, err := s.versionView(ctx, m, v)
	if err != nil {
		return nil, err
	}
	return api.ModuleVersion200JSONResponse{Body: view}, nil
}

// versionsList names the versions list in its cursors.
const versionsList = "module-versions"

// ModuleVersions answers a page of the module's versions, highest number
// first, after the version before names or the one the cursor ends a
// page at.
func (s Server) ModuleVersions(ctx context.Context, req api.ModuleVersionsRequestObject) (api.ModuleVersionsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Module(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleError(err)
	}
	q := version.Page{Limit: int(kernel.PageLimit(req.Params.Limit))}
	if req.Params.IncludeFailed != nil {
		q.IncludeFailed = *req.Params.IncludeFailed
	}
	if req.Params.Cursor != nil {
		c, err := page.Decode[string](versionsList, *req.Params.Cursor)
		if err != nil {
			return nil, err //nolint:wrapcheck // a problem, answered as it is
		}
		id, err := kernel.ParseULID(c.ID)
		if err != nil {
			//nolint:wrapcheck // as above
			return nil, problem.InvalidCursor.Error("The cursor names no version.")
		}
		q.After = &id
	}
	if req.Params.Before != nil {
		id, err := kernel.ParseULID(*req.Params.Before)
		if err != nil {
			return nil, &kernel.Invalid{
				Detail: "The page of versions does not hold.",
				Errors: []kernel.FieldError{{
					Pointer: "#/query/before", Reason: kernel.ReasonFormat, Message: "before is not a version ID.",
				}},
			}
		}
		q.After = &id
	}
	vs, more, err := s.versions.Versions(ctx, p.AccountID, m.ID, q)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := api.VersionPage{Items: make([]api.Version, len(vs))}
	for i, v := range vs {
		if out.Items[i], err = s.versionView(ctx, m, v); err != nil {
			return nil, err
		}
	}
	if more {
		// Encoding a string cannot fail.
		next, _ := page.Encode(versionsList, kernel.Cursor[string]{ID: vs[len(vs)-1].ID.String()})
		out.NextCursor = &next
	}
	return api.ModuleVersions200JSONResponse{Body: out}, nil
}

// versionMissing answers a version the module lacks.
func versionMissing(id string) error {
	//nolint:wrapcheck // a problem, answered as it is
	return problem.NotFound.Error(fmt.Sprintf("No version %q of this module.", id))
}

// versionView is v of m as the API answers it. The members another
// capability fills answer their empty value until it does.
func (s Server) versionView(ctx context.Context, m port.Module, v version.Version) (api.Version, error) {
	owner, err := s.accounts.Slug(ctx, m.Account)
	if err != nil {
		return api.Version{}, err //nolint:wrapcheck // the access domain names the read
	}
	var by *string
	if v.TriggeredBy != "" {
		by = &v.TriggeredBy
	}
	return api.Version{
		Id: v.ID.String(), Number: v.Number.String(), State: api.VersionState(v.State),
		Commit: api.Commit{
			Hash: v.Commit.Hash, Tag: v.Commit.Tag, Url: v.Commit.URL, Message: v.Commit.Message,
			AuthorName: v.Commit.AuthorName, AuthorLogin: v.Commit.AuthorLogin,
			Timestamp: unix(v.Commit.Timestamp.Unix()),
		},
		SourceURL: v.Commit.URL, TriggeredBy: by, CreatedAt: unix(v.CreatedAt.Unix()),
		Module:    api.VersionModuleInfo{Id: m.Slug, Name: m.Name, Owner: owner},
		Consumers: []api.StackRef{}, Runs: []api.RunRef{},
	}, nil
}
