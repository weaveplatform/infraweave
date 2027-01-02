package registryhttp_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	registryhttp "github.com/weaveplatform/infraweave/internal/registry/adapters/http"
	"github.com/weaveplatform/infraweave/internal/registry/core/version"
)

// oneVersion is a version store that holds v, failing the read or write
// of a version with err and the read of its test runs with runsErr.
type oneVersion struct {
	version.Store
	v            version.Version
	err, runsErr error
}

func (s *oneVersion) Version(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) (version.Version, error) {
	return s.v, s.err
}

func (s *oneVersion) AnnotateVersion(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID, *string) (version.Version, error) {
	return s.v, s.err
}

func (s *oneVersion) YankVersion(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID, time.Time, string, *string) (version.Version, error) {
	return s.v, s.err
}

func (s *oneVersion) FindVersion(context.Context, kernel.AccountID, kernel.ULID, *kernel.ULID, string) (version.Version, error) {
	return s.v, s.err
}

func (s *oneVersion) CountVersions(context.Context, kernel.AccountID, kernel.ULID, version.State) (int, error) {
	return 1, s.err
}

func (s *oneVersion) SearchVersions(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID, search.Input) (search.Result[version.Version], error) {
	return search.Result[version.Version]{Edges: []search.Edge[version.Version]{{Cursor: "c", Node: s.v}}}, s.err
}

func (s *oneVersion) SuggestVersions(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID, search.SuggestionsInput) (search.Suggestions, error) {
	return search.Suggestions{}, s.err
}

func (s *oneVersion) Versions(context.Context, kernel.AccountID, kernel.ULID, version.Page) ([]version.Version, error) {
	return []version.Version{s.v}, s.err
}

func (s *oneVersion) TestRuns(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) ([]version.TestRun, error) {
	return nil, s.runsErr
}

// reads are the version operations of srv that answer a version, each on
// the version id of terraform-aws-vpc in ctx.
func reads(ctx context.Context, srv registryhttp.Server, id string) map[string]func() error {
	result := func(_ any, err error) error { return err }
	const m = "terraform-aws-vpc"
	return map[string]func() error{
		"ModuleVersion": func() error {
			return result(srv.ModuleVersion(ctx, api.ModuleVersionRequestObject{ModuleId: m, Params: api.ModuleVersionParams{Id: id}}))
		},
		"VersionAnnotate": func() error {
			return result(srv.VersionAnnotate(ctx, api.VersionAnnotateRequestObject{ModuleId: m, VersionId: id}))
		},
		"VersionYank": func() error {
			return result(srv.VersionYank(ctx, api.VersionYankRequestObject{ModuleId: m, VersionId: id}))
		},
		"ModuleVersionFind": func() error {
			return result(srv.ModuleVersionFind(ctx, api.ModuleVersionFindRequestObject{
				ModuleId: m, Params: api.ModuleVersionFindParams{Term: id},
			}))
		},
		"ModuleSearchModuleVersions": func() error {
			return result(srv.ModuleSearchModuleVersions(ctx, api.ModuleSearchModuleVersionsRequestObject{ModuleId: m}))
		},
		"ModuleVersions": func() error {
			return result(srv.ModuleVersions(ctx, api.ModuleVersionsRequestObject{ModuleId: m}))
		},
	}
}

// operations are reads and every other version operation of srv.
func operations(ctx context.Context, srv registryhttp.Server, id string) map[string]func() error {
	result := func(_ any, err error) error { return err }
	const m = "terraform-aws-vpc"
	out := reads(ctx, srv, id)
	out["ModuleVersionsCount"] = func() error {
		return result(srv.ModuleVersionsCount(ctx, api.ModuleVersionsCountRequestObject{ModuleId: m}))
	}
	out["ModuleSearchModuleVersionsSuggestions"] = func() error {
		return result(srv.ModuleSearchModuleVersionsSuggestions(ctx, api.ModuleSearchModuleVersionsSuggestionsRequestObject{ModuleId: m}))
	}
	out["VersionDelete"] = func() error {
		return result(srv.VersionDelete(ctx, api.VersionDeleteRequestObject{ModuleId: m, VersionId: id}))
	}
	out["VersionTrigger"] = func() error {
		return result(srv.VersionTrigger(ctx, api.VersionTriggerRequestObject{ModuleId: m, VersionId: id}))
	}
	out["VersionCreate"] = func() error {
		return result(srv.VersionCreate(ctx, api.VersionCreateRequestObject{ModuleId: m}))
	}
	out["VersionPush"] = func() error {
		return result(srv.VersionPush(ctx, api.VersionPushRequestObject{ModuleId: m}))
	}
	out["VersionProposeLocalWorkspace"] = func() error {
		return result(srv.VersionProposeLocalWorkspace(ctx, api.VersionProposeLocalWorkspaceRequestObject{ModuleId: m}))
	}
	return out
}

// versionServer is f's server with terraform-aws-vpc created and s its
// versions.
func versionServer(ctx context.Context, t *testing.T, f *fixture, s version.Store) registryhttp.Server {
	t.Helper()
	f.create(ctx, t)
	if one, ok := s.(*oneVersion); ok {
		for _, m := range f.store.rows {
			one.v.Module = m.ID
		}
	}
	return f.srv.WithVersions(version.New(version.Deps{Store: s, Modules: f.store, DB: db{}}))
}

// TestUnitVersionOperationsRefuse checks that every version operation
// answers 401 with no principal and 404 for a module the account lacks,
// and that one naming a version answers 404 for an ID that is none.
func TestUnitVersionOperationsRefuse(t *testing.T) {
	t.Parallel()
	ctx := signedIn(t)
	f := newFixture(t)
	srv := versionServer(ctx, t, f, &oneVersion{err: version.ErrNotFound})
	id := kernel.NewULID().String()
	for name, call := range operations(t.Context(), srv, id) {
		if err := call(); status(err) != 401 {
			t.Errorf("%s with no principal = %v, want 401", name, err)
		}
	}
	for _, of := range []string{"not-an-id", id} {
		all := operations(ctx, srv, of)
		for _, name := range []string{"ModuleVersion", "VersionAnnotate", "VersionYank", "VersionTrigger", "ModuleVersionFind"} {
			if err := all[name](); status(err) != 404 {
				t.Errorf("%s of %s = %v, want 404", name, of, err)
			}
		}
	}
	clear(f.store.rows)
	for name, call := range operations(ctx, srv, id) {
		if err := call(); status(err) != 404 {
			t.Errorf("%s of a module the account lacks = %v, want 404", name, err)
		}
	}
}

// TestUnitVersionOperationsFail checks that a failing module store,
// version store, test run read or account read fails each version
// operation that reaches it, rather than answering a version without
// what the read carries.
func TestUnitVersionOperationsFail(t *testing.T) {
	t.Parallel()
	ctx := signedIn(t)
	id := kernel.NewULID().String()
	for name := range operations(ctx, registryhttp.Server{}, id) {
		f := newFixture(t)
		srv := versionServer(ctx, t, f, &oneVersion{})
		f.store.down = true
		if err := operations(ctx, srv, id)[name](); !errors.Is(err, errDown) {
			t.Errorf("%s with the module store down = %v, want its error", name, err)
		}
	}
	for name := range reads(ctx, registryhttp.Server{}, id) {
		srv := versionServer(ctx, t, newFixture(t), &oneVersion{err: errDown})
		if err := reads(ctx, srv, id)[name](); !errors.Is(err, errDown) {
			t.Errorf("%s with the version store down = %v, want its error", name, err)
		}
		srv = versionServer(ctx, t, newFixture(t), &oneVersion{runsErr: errDown})
		if err := reads(ctx, srv, id)[name](); !errors.Is(err, errDown) {
			t.Errorf("%s with the test runs unread = %v, want its error", name, err)
		}
		f := newFixture(t)
		srv = versionServer(ctx, t, f, &oneVersion{})
		f.accounts.down = true
		if err := reads(ctx, srv, id)[name](); !errors.Is(err, errDown) {
			t.Errorf("%s with the accounts down = %v, want its error", name, err)
		}
	}
	srv := versionServer(ctx, t, newFixture(t), &oneVersion{err: errDown})
	for _, name := range []string{"ModuleVersionsCount", "ModuleSearchModuleVersionsSuggestions", "VersionTrigger"} {
		if err := operations(ctx, srv, id)[name](); !errors.Is(err, errDown) {
			t.Errorf("%s with the version store down = %v, want its error", name, err)
		}
	}
}

// TestUnitVersionPageRefusesAPosition checks that a page of versions
// after a cursor that decodes to no version, or before a version ID that
// is none, is refused.
func TestUnitVersionPageRefusesAPosition(t *testing.T) {
	t.Parallel()
	ctx := signedIn(t)
	srv := versionServer(ctx, t, newFixture(t), &oneVersion{})
	if _, err := srv.ModuleVersions(ctx, api.ModuleVersionsRequestObject{
		ModuleId: "terraform-aws-vpc", Params: api.ModuleVersionsParams{Cursor: new("nonsense")},
	}); status(err) == 0 {
		t.Errorf("a page after nonsense = %v, want a problem", err)
	}
	_, err := srv.ModuleVersions(ctx, api.ModuleVersionsRequestObject{
		ModuleId: "terraform-aws-vpc", Params: api.ModuleVersionsParams{Before: new("nonsense")},
	})
	if invalid, ok := errors.AsType[*kernel.Invalid](err); !ok || invalid.Errors[0].Pointer != "#/query/before" {
		t.Errorf("a page before nonsense = %v, want it refused at before", err)
	}
}

// TestUnitVersionLocalWorkspaceIsOff checks that a proposal of a local
// workspace on a module whose local preview is off answers 403, and on a
// disabled module 409.
func TestUnitVersionLocalWorkspaceIsOff(t *testing.T) {
	t.Parallel()
	ctx := signedIn(t)
	f := newFixture(t)
	srv := versionServer(ctx, t, f, &oneVersion{})
	propose := func() error {
		_, err := srv.VersionProposeLocalWorkspace(ctx, api.VersionProposeLocalWorkspaceRequestObject{
			ModuleId: "terraform-aws-vpc", Body: &api.VersionProposeLocalWorkspaceRequest{Workspace: kernel.NewULID().String()},
		})
		return err
	}
	if err := propose(); status(err) != 403 {
		t.Errorf("a proposal with local preview off = %v, want 403", err)
	}
	m := f.store.rows["terraform-aws-vpc"]
	m.LocalPreview, m.Disabled = true, true
	f.store.rows["terraform-aws-vpc"] = m
	if err := propose(); status(err) != 409 {
		t.Errorf("a proposal on a disabled module = %v, want 409", err)
	}
	m.Disabled = false
	f.store.rows["terraform-aws-vpc"] = m
	if err := propose(); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("a proposal with no object store = %v, want unavailable", err)
	}
}
