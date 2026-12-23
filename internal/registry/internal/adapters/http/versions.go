package http

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/apisearch"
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
	switch {
	case errors.Is(err, registryapi.ErrNoIntegration):
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.InvalidState.Error("The module's VCS integration no longer reaches its repository.")
	case errors.Is(err, registryapi.ErrModuleDisabled):
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.InvalidState.Error("couldn't create version: could not create runs: module is disabled")
	case err != nil:
		return nil, err //nolint:wrapcheck // a *kernel.Invalid is answered as it is
	}
	view, err := s.versionView(ctx, p, m, v)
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
	view, err := s.versionView(ctx, p, m, v)
	if err != nil {
		return nil, err
	}
	return api.ModuleVersion200JSONResponse{Body: view}, nil
}

// VersionAnnotate sets or, when the body names none, clears the notes of
// a version of the module the path names.
func (s Server) VersionAnnotate(ctx context.Context, req api.VersionAnnotateRequestObject) (api.VersionAnnotateResponseObject, error) {
	var notes *string
	if req.Body != nil {
		notes = req.Body.Notes
	}
	view, err := s.versionWrite(ctx, req.ModuleId, req.VersionId, func(acct kernel.AccountID, m port.Module, id kernel.ULID) (version.Version, error) {
		return s.versions.Annotate(ctx, acct, m.ID, id, notes)
	})
	if err != nil {
		return nil, err
	}
	return api.VersionAnnotate200JSONResponse{Body: view}, nil
}

// VersionYank marks a version of the module the path names as bad, with
// the body's note, by the caller.
func (s Server) VersionYank(ctx context.Context, req api.VersionYankRequestObject) (api.VersionYankResponseObject, error) {
	var note *string
	if req.Body != nil {
		note = req.Body.Note
	}
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	view, err := s.versionWrite(ctx, req.ModuleId, req.VersionId, func(acct kernel.AccountID, m port.Module, id kernel.ULID) (version.Version, error) {
		return s.versions.Yank(ctx, acct, m.ID, id, p.Login, note)
	})
	if err != nil {
		return nil, err
	}
	return api.VersionYank200JSONResponse{Body: view}, nil
}

// VersionDelete deletes a version of the module the path names, with
// its archive, and answers it as it was.
func (s Server) VersionDelete(ctx context.Context, req api.VersionDeleteRequestObject) (api.VersionDeleteResponseObject, error) {
	view, err := s.versionWrite(ctx, req.ModuleId, req.VersionId, func(acct kernel.AccountID, m port.Module, id kernel.ULID) (version.Version, error) {
		return s.versions.Delete(ctx, acct, m.ID, id)
	})
	if err != nil {
		return nil, err
	}
	return api.VersionDelete200JSONResponse{Body: view}, nil
}

// versionWrite runs write on the version the path names of the module it
// names and answers the version write answers; a version the module
// lacks is not-found.
func (s Server) versionWrite(ctx context.Context, moduleID, versionID string,
	write func(kernel.AccountID, port.Module, kernel.ULID) (version.Version, error),
) (api.Version, error) {
	p, err := principal(ctx)
	if err != nil {
		return api.Version{}, err
	}
	m, err := s.svc.Module(ctx, p.AccountID, moduleID)
	if err != nil {
		return api.Version{}, moduleError(err)
	}
	id, err := kernel.ParseULID(versionID)
	if err != nil {
		return api.Version{}, versionMissing(versionID)
	}
	v, err := write(p.AccountID, m, id)
	if errors.Is(err, version.ErrNotFound) {
		return api.Version{}, versionMissing(versionID)
	} else if err != nil {
		return api.Version{}, err //nolint:wrapcheck // the store names the write
	}
	return s.versionView(ctx, p, m, v)
}

// ModuleVersionFind answers the version of the module the path names
// whose ID or number is the term.
func (s Server) ModuleVersionFind(ctx context.Context, req api.ModuleVersionFindRequestObject) (api.ModuleVersionFindResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Module(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleError(err)
	}
	v, err := s.versions.FindVersion(ctx, p.AccountID, m.ID, req.Params.Term)
	if errors.Is(err, version.ErrNotFound) {
		return nil, versionMissing(req.Params.Term)
	} else if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	view, err := s.versionView(ctx, p, m, v)
	if err != nil {
		return nil, err
	}
	return api.ModuleVersionFind200JSONResponse{Body: view}, nil
}

// ModuleVersionsCount counts the versions of the module the path names
// in the state the query names, ACTIVE when it names none.
func (s Server) ModuleVersionsCount(ctx context.Context, req api.ModuleVersionsCountRequestObject) (api.ModuleVersionsCountResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Module(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleError(err)
	}
	var st version.State
	if req.Params.State != nil {
		st = version.State(*req.Params.State)
	}
	n, err := s.versions.CountVersions(ctx, p.AccountID, m.ID, st)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	return api.ModuleVersionsCount200JSONResponse{Body: int32(min(n, math.MaxInt32))}, nil //nolint:gosec // bounded above
}

// ModuleSearchModuleVersions searches the versions of the module the
// path names.
func (s Server) ModuleSearchModuleVersions(ctx context.Context, req api.ModuleSearchModuleVersionsRequestObject) (api.ModuleSearchModuleVersionsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Module(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleError(err)
	}
	res, err := s.versions.Search(ctx, p.AccountID, m.ID, m.Space, apisearch.Input(req.Params.Input))
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read; a refusal is answered as it is
	}
	out := api.SearchVersionsOutput{
		Edges: make([]api.VersionsConnection, 0, len(res.Edges)), PageInfo: apisearch.PageInfo(res),
	}
	for _, e := range res.Edges {
		view, err := s.versionView(ctx, p, m, e.Node)
		if err != nil {
			return nil, err
		}
		out.Edges = append(out.Edges, api.VersionsConnection{Cursor: e.Cursor, Node: view})
	}
	return api.ModuleSearchModuleVersions200JSONResponse{Body: out}, nil
}

// ModuleSearchModuleVersionsSuggestions lists the fields that search the
// versions of the module the path names, and the values they hold.
func (s Server) ModuleSearchModuleVersionsSuggestions(
	ctx context.Context,
	req api.ModuleSearchModuleVersionsSuggestionsRequestObject,
) (api.ModuleSearchModuleVersionsSuggestionsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.svc.Module(ctx, p.AccountID, req.ModuleId)
	if err != nil {
		return nil, moduleError(err)
	}
	got, err := s.versions.Suggest(ctx, p.AccountID, m.ID, m.Space, apisearch.SuggestionsInput(req.Params.Input))
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return api.ModuleSearchModuleVersionsSuggestions200JSONResponse{Body: apisearch.Suggestions(got)}, nil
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
		if out.Items[i], err = s.versionView(ctx, p, m, v); err != nil {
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

// metadataView is md as the API answers it; nil until the version's
// source is read.
// parseRunView names the PARSE run that parses a version's metadata, nil
// for a version the server describes.
func parseRunView(run *kernel.ULID) *api.RunRef {
	if run == nil {
		return nil
	}
	return &api.RunRef{Id: run.String()}
}

func metadataView(md *modulemetadata.Metadata) *api.ModuleRepositoryMetadata {
	if md == nil {
		return nil
	}
	out := api.ModuleRepositoryMetadata{
		Root:       moduleMetadataView(md.Root),
		Submodules: make([]api.ModuleMetadata, len(md.Submodules)),
		Examples:   make([]api.ModuleMetadata, len(md.Examples)),
	}
	for i, m := range md.Submodules {
		out.Submodules[i] = moduleMetadataView(m)
	}
	for i, m := range md.Examples {
		out.Examples[i] = moduleMetadataView(m)
	}
	return &out
}

func moduleMetadataView(m modulemetadata.ModuleMetadata) api.ModuleMetadata {
	out := api.ModuleMetadata{
		Path: m.Path, Name: m.Name, Readme: m.Readme, Changelog: m.Changelog, Empty: m.Empty,
		Inputs:               make([]api.ModuleInput, len(m.Inputs)),
		Outputs:              make([]api.ModuleOutput, len(m.Outputs)),
		Dependencies:         append([]string{}, m.Dependencies...),
		ProviderDependencies: make([]api.ModuleProviderDependency, len(m.ProviderDependencies)),
		Resources:            make([]api.ModuleResource, len(m.Resources)),
	}
	for i, in := range m.Inputs {
		out.Inputs[i] = api.ModuleInput{
			Name: in.Name, Type: in.Type, Description: in.Description, Default: in.Default, Required: in.Required,
		}
	}
	for i, o := range m.Outputs {
		out.Outputs[i] = api.ModuleOutput{Name: o.Name, Description: o.Description}
	}
	for i, p := range m.ProviderDependencies {
		out.ProviderDependencies[i] = api.ModuleProviderDependency{
			Name: p.Name, Namespace: p.Namespace, Source: p.Source, Version: p.Version,
		}
	}
	for i, r := range m.Resources {
		out.Resources[i] = api.ModuleResource{Name: r.Name, Type: r.Type}
	}
	return out
}

// versionView is v of m as the API answers it to p, with its test runs in
// the order they started and the stacks that consume it. A version of
// another account's module, which a stack of p's uses, names no run or
// login. The members another capability fills answer their empty value
// until it does.
func (s Server) versionView(ctx context.Context, p kernel.Principal, m port.Module, v version.Version) (api.Version, error) {
	owner, err := s.accounts.Slug(ctx, m.Account)
	if err != nil {
		return api.Version{}, err //nolint:wrapcheck // the access domain names the read
	}
	var by, yankedBy *string
	if v.TriggeredBy != "" {
		by = &v.TriggeredBy
	}
	if v.YankedAt != nil && v.YankedBy != "" {
		yankedBy = &v.YankedBy
	}
	ids, err := s.versions.TestRuns(ctx, m.Account, m.ID, v.ID)
	if err != nil {
		return api.Version{}, err //nolint:wrapcheck // the store names the read
	}
	parse := v.ParseRun
	if p.AccountID != m.Account {
		// Another account's runs and logins are not the caller's to read.
		by, yankedBy, ids, parse = nil, nil, nil, nil
	}
	runs := make([]api.RunRef, len(ids))
	for i, id := range ids {
		runs[i] = api.RunRef{Id: id.String()}
	}
	consumers, count, err := s.consumersView(ctx, p, v)
	if err != nil {
		return api.Version{}, err
	}
	return api.Version{
		Metadata: metadataView(v.Metadata), MetadataParsingRun: parseRunView(parse),
		Id: v.ID.String(), Number: v.Number.String(), State: api.VersionState(v.State),
		Commit: api.Commit{
			Hash: v.Commit.Hash, Tag: v.Commit.Tag, Url: v.Commit.URL, Message: v.Commit.Message,
			AuthorName: v.Commit.AuthorName, AuthorLogin: v.Commit.AuthorLogin,
			Timestamp: unix(v.Commit.Timestamp.Unix()),
		},
		SourceURL: v.Commit.URL, TriggeredBy: by, CreatedAt: unix(v.CreatedAt.Unix()), Notes: v.Notes,
		Yanked: v.YankedAt != nil, YankedBy: yankedBy, YankNote: v.YankNote, LastPulledAt: unixOf(v.LastPulledAt),
		Module:    api.VersionModuleInfo{Id: m.Slug, Name: m.Name, Owner: owner},
		Consumers: consumers, ConsumerCount: count, Runs: runs,
		VersionCount: int32(v.VersionCount), //nolint:gosec // a version's test cases name few tool versions
	}, nil
}
