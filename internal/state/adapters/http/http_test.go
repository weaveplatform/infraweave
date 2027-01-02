package statehttp

import (
	"context"
	"errors"
	"math"
	"net/http"
	"reflect"
	"strconv"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	stateapi "github.com/weaveplatform/infraweave/internal/state/api"
	"github.com/weaveplatform/infraweave/internal/state/core/imports"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
	"github.com/weaveplatform/infraweave/internal/state/core/workspace"
)

// over is a server whose every service is f.
func over(f *fake) Server {
	return New(Deps{Workspaces: f, Locks: f, Imports: f, Versions: f})
}

// fake answers each call with its fields and records the principal,
// address and argument it was given.
type fake struct {
	result   search.Result[model.Workspace]
	suggest  search.Suggestions
	one      model.Workspace
	many     []model.Workspace
	version  model.Version
	versions search.Result[model.Version]
	err      error
	who      kernel.Principal
	addr     string
	arg      any
}

func (f *fake) SearchWorkspaces(_ context.Context, p kernel.Principal, in search.Input) (search.Result[model.Workspace], error) {
	f.who, f.arg = p, in
	return f.result, f.err
}

func (f *fake) SuggestWorkspaces(_ context.Context, p kernel.Principal, in search.SuggestionsInput) (search.Suggestions, error) {
	f.who, f.arg = p, in
	return f.suggest, f.err
}

func (f *fake) UnlockWorkspace(_ context.Context, p kernel.Principal, addr, raw string) (model.Workspace, error) {
	f.who, f.addr, f.arg = p, addr, raw
	return f.one, f.err
}

func (f *fake) UnlockStack(_ context.Context, p kernel.Principal, addr, slug string) ([]model.Workspace, error) {
	f.who, f.addr, f.arg = p, addr, slug
	return f.many, f.err
}

func (f *fake) Import(_ context.Context, p kernel.Principal, addr, slug, object string) error {
	f.who, f.addr, f.arg = p, addr, slug+" "+object
	return f.err
}

func (f *fake) Rollback(_ context.Context, p kernel.Principal, addr, slug, version string) (model.Version, error) {
	f.who, f.addr, f.arg = p, addr, slug+" "+version
	return f.version, f.err
}

func (f *fake) SearchVersions(_ context.Context, p kernel.Principal, slug string, in search.Input) (search.Result[model.Version], error) {
	f.who, f.arg = p, slug
	if in.First != nil {
		f.arg = slug + " " + strconv.Itoa(int(*in.First))
	}
	return f.versions, f.err
}

var (
	created = time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
	held    = model.Workspace{
		ID: kernel.NewULID(), Name: "", CreatedAt: created, Locked: true, TriggeredBy: "alice",
	}
	free = model.Workspace{ID: kernel.NewULID(), Name: "blue", CreatedAt: created}
)

// TestUnitVersionView checks a version as the API answers it: written
// at lastModified, naming its run, and a rollback to an imported version
// naming who imported it and when, as an import does.
func TestUnitVersionView(t *testing.T) {
	run, from := kernel.NewULID(), kernel.NewULID()
	imported := created.Add(-time.Hour)
	alice, bob := "alice", "bob"
	written := model.Version{Version: stateapi.Version{
		ID: kernel.NewULID(), Size: 42, Run: &run, CreatedAt: created,
	}}
	back := model.Version{Version: stateapi.Version{
		ID: kernel.NewULID(), Size: math.MaxInt32 + 1, CreatedAt: created, Imported: true,
		ImportedUsername: &alice, ImportedAt: &imported, Rollback: true, RollbackUsername: &bob,
		RolledBackFrom: &from,
	}}
	for _, tc := range []struct {
		v    model.Version
		want api.ManagedStateVersion
	}{
		{written, api.ManagedStateVersion{
			Id: written.ID.String(), Size: 42, LastModified: int32(created.Unix()),
			Run: &api.RunRef{Id: run.String()},
		}},
		{back, api.ManagedStateVersion{
			Id: back.ID.String(), Size: math.MaxInt32, LastModified: int32(created.Unix()),
			Imported: true, ImportedUsername: &alice, ImportedTimestamp: new(int32(imported.Unix())),
			Rollback: true, RollbackUsername: &bob,
		}},
	} {
		if got := versionView(tc.v); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("versionView(%+v) = %+v, want %+v", tc.v, got, tc.want)
		}
	}
}

// TestUnitView checks a workspace as the API answers it: the default
// workspace named default, its creation in Unix seconds, and lockedBy
// only while it is held.
func TestUnitView(t *testing.T) {
	alice := "alice"
	for _, tc := range []struct {
		w    model.Workspace
		want api.TofuWorkspace
	}{
		{held, api.TofuWorkspace{
			Id: held.ID.String(), Name: "default", CreatedAt: int32(created.Unix()), IsLocked: true,
			LockedBy: &alice,
		}},
		{free, api.TofuWorkspace{Id: free.ID.String(), Name: "blue", CreatedAt: int32(created.Unix())}},
	} {
		if got := view(tc.w); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("view(%+v) = %+v, want %+v", tc.w, got, tc.want)
		}
	}
	for in, want := range map[int64]int32{-1: 0, 7: 7, math.MaxInt32 + 1: math.MaxInt32} {
		if got := unix(in); got != want {
			t.Errorf("unix(%d) = %d, want %d", in, got, want)
		}
	}
}

// TestUnitHandlers checks that each operation hands the core the caller,
// an unlock or import the caller's address too, and its argument, and
// answers what the core answers.
func TestUnitHandlers(t *testing.T) {
	p := kernel.Principal{Kind: kernel.PrincipalUser, AccountID: kernel.NewAccountID(), Login: "dave"}
	ctx := kernel.WithPrincipal(accessapi.WithClientAddr(t.Context(), "192.0.2.1"), p)
	f := &fake{
		result: search.Result[model.Workspace]{
			Edges: []search.Edge[model.Workspace]{{Cursor: "c1", Node: held}, {Cursor: "c2", Node: free}},
			Start: "c1", End: "c2", HasNext: true,
		},
		suggest: search.Suggestions{Count: 2},
		one:     free,
		many:    []model.Workspace{free},
	}
	s := over(f)

	first := int32(2)
	res, err := s.SearchTofuWorkspaces(ctx, api.SearchTofuWorkspacesRequestObject{
		Body: &api.SearchInput{First: &first},
	})
	out, _ := res.(api.SearchTofuWorkspaces200JSONResponse)
	if err != nil || len(out.Body.Edges) != 2 || out.Body.Edges[1].Cursor != "c2" ||
		out.Body.Edges[0].Node.Name != "default" || !out.Body.PageInfo.HasNextPage ||
		f.who.Login != "dave" || *f.arg.(search.Input).First != 2 {
		t.Errorf("SearchTofuWorkspaces = %+v, %v", res, err)
	}

	sres, err := s.SearchTofuWorkspacesSuggestions(ctx, api.SearchTofuWorkspacesSuggestionsRequestObject{
		Body: &api.SearchSuggestionsInput{Fields: &[]string{"name"}},
	})
	sout, _ := sres.(api.SearchTofuWorkspacesSuggestions200JSONResponse)
	if err != nil || sout.Body.FilteredCount != 2 ||
		!reflect.DeepEqual(f.arg.(search.SuggestionsInput).Fields, []string{"name"}) {
		t.Errorf("SearchTofuWorkspacesSuggestions = %+v, %v", sres, err)
	}

	ures, err := s.TofuWorkspaceUnlock(ctx, api.TofuWorkspaceUnlockRequestObject{TofuWorkspaceId: "w1"})
	uout, _ := ures.(api.TofuWorkspaceUnlock200JSONResponse)
	if err != nil || uout.Body.Id != free.ID.String() || f.arg != "w1" || f.addr != "192.0.2.1" {
		t.Errorf("TofuWorkspaceUnlock = %+v, %v", ures, err)
	}

	ares, err := s.TofuWorkspaceUnlockAll(ctx, api.TofuWorkspaceUnlockAllRequestObject{StackId: "app"})
	aout, _ := ares.(api.TofuWorkspaceUnlockAll200JSONResponse)
	if err != nil || len(aout.Body.UnlockedWorkspaces) != 1 ||
		aout.Body.UnlockedWorkspaces[0].Name != "blue" || f.arg != "app" || f.addr != "192.0.2.1" {
		t.Errorf("TofuWorkspaceUnlockAll = %+v, %v", ares, err)
	}
	f.many = []model.Workspace{}
	ares, err = s.TofuWorkspaceUnlockAll(ctx, api.TofuWorkspaceUnlockAllRequestObject{StackId: "app"})
	if aout, _ := ares.(api.TofuWorkspaceUnlockAll200JSONResponse); err != nil ||
		aout.Body.UnlockedWorkspaces == nil {
		t.Errorf("a stack with no lock = %+v, %v", ares, err)
	}

	ires, err := s.StackManagedStateImport(ctx, api.StackManagedStateImportRequestObject{
		StackId: "app", Body: &api.StackManagedStateImportJSONRequestBody{State: "obj"},
	})
	if iout, _ := ires.(api.StackManagedStateImport200JSONResponse); err != nil || !iout.Body ||
		f.arg != "app obj" || f.addr != "192.0.2.1" || f.who.Login != "dave" {
		t.Errorf("StackManagedStateImport = %+v, %v", ires, err)
	}

	f.version = model.Version{Version: stateapi.Version{ID: kernel.NewULID(), Rollback: true}}
	rres, err := s.StackManagedStateRollback(ctx, api.StackManagedStateRollbackRequestObject{
		StackId: "app", Body: &api.StackManagedStateRollbackJSONRequestBody{ManagedStateVersionId: "v1"},
	})
	if rout, _ := rres.(api.StackManagedStateRollback200JSONResponse); err != nil ||
		rout.Body.Id != f.version.ID.String() || !rout.Body.Rollback || f.arg != "app v1" ||
		f.addr != "192.0.2.1" || f.who.Login != "dave" {
		t.Errorf("StackManagedStateRollback = %+v, %v", rres, err)
	}

	f.versions = search.Result[model.Version]{
		Edges: []search.Edge[model.Version]{{Cursor: "v2", Node: f.version}}, Start: "v2", End: "v2",
		HasPrevious: true,
	}
	vres, err := s.StackSearchManagedStateVersions(ctx, api.StackSearchManagedStateVersionsRequestObject{
		StackId: "app", Params: api.StackSearchManagedStateVersionsParams{
			Input: api.SearchInput{First: &first},
		},
	})
	vout, _ := vres.(api.StackSearchManagedStateVersions200JSONResponse)
	if err != nil || len(vout.Body.Edges) != 1 || vout.Body.Edges[0].Cursor != "v2" ||
		vout.Body.Edges[0].Node.Id != f.version.ID.String() || !vout.Body.PageInfo.HasPreviousPage ||
		f.arg != "app 2" || f.who.Login != "dave" {
		t.Errorf("StackSearchManagedStateVersions = %+v, %v", vres, err)
	}
	f.versions = search.Result[model.Version]{}
	vres, err = s.StackSearchManagedStateVersions(ctx,
		api.StackSearchManagedStateVersionsRequestObject{StackId: "app"})
	if vout, _ := vres.(api.StackSearchManagedStateVersions200JSONResponse); err != nil ||
		vout.Body.Edges == nil {
		t.Errorf("a stack with no version = %+v, %v", vres, err)
	}
}

// TestUnitRefusals checks that a call without a principal is refused, a
// workspace or stack the account lacks answers 404, and any other error
// passes as it is.
func TestUnitRefusals(t *testing.T) {
	down := errors.New("down")
	s := over(&fake{err: down})
	bare := t.Context()
	ctx := kernel.WithPrincipal(bare, kernel.Principal{AccountID: kernel.NewAccountID()})
	calls := map[string]func(context.Context) error{
		"search": func(ctx context.Context) error {
			_, err := s.SearchTofuWorkspaces(ctx, api.SearchTofuWorkspacesRequestObject{
				Body: &api.SearchInput{},
			})
			return err
		},
		"suggest": func(ctx context.Context) error {
			_, err := s.SearchTofuWorkspacesSuggestions(ctx,
				api.SearchTofuWorkspacesSuggestionsRequestObject{Body: &api.SearchSuggestionsInput{}})
			return err
		},
		"unlock": func(ctx context.Context) error {
			_, err := s.TofuWorkspaceUnlock(ctx, api.TofuWorkspaceUnlockRequestObject{})
			return err
		},
		"unlock all": func(ctx context.Context) error {
			_, err := s.TofuWorkspaceUnlockAll(ctx, api.TofuWorkspaceUnlockAllRequestObject{})
			return err
		},
		"import": func(ctx context.Context) error {
			_, err := s.StackManagedStateImport(ctx, api.StackManagedStateImportRequestObject{
				Body: &api.StackManagedStateImportJSONRequestBody{},
			})
			return err
		},
		"rollback": func(ctx context.Context) error {
			_, err := s.StackManagedStateRollback(ctx, api.StackManagedStateRollbackRequestObject{
				Body: &api.StackManagedStateRollbackJSONRequestBody{},
			})
			return err
		},
		"versions": func(ctx context.Context) error {
			_, err := s.StackSearchManagedStateVersions(ctx,
				api.StackSearchManagedStateVersionsRequestObject{})
			return err
		},
	}
	for name, call := range calls {
		if p, ok := errors.AsType[*problem.Error](call(bare)); !ok ||
			p.Problem.Status != http.StatusUnauthorized {
			t.Errorf("%s without a principal = %v", name, call(bare))
		}
		if err := call(ctx); !errors.Is(err, down) {
			t.Errorf("%s with the core down = %v", name, err)
		}
	}
	importing := func(s Server) error {
		_, err := s.StackManagedStateImport(ctx, api.StackManagedStateImportRequestObject{
			StackId: "s", Body: &api.StackManagedStateImportJSONRequestBody{State: "obj"},
		})
		return err
	}
	err := importing(over(&fake{err: &imports.Blocked{Detail: "The stack is not locked."}}))
	if p, ok := errors.AsType[*problem.Error](err); !ok || p.Problem.Status != http.StatusConflict ||
		p.Problem.Type != problem.TypePrefix+problem.InvalidState.Slug || p.Problem.Detail != "The stack is not locked." {
		t.Errorf("a blocked import = %v", err)
	}
	inv := &kernel.Invalid{Errors: []kernel.FieldError{{Pointer: "/state"}}}
	if err := importing(over(&fake{err: inv})); !errors.Is(err, inv) {
		t.Errorf("a refused upload = %v", err)
	}
	rolling := func(s Server) error {
		_, err := s.StackManagedStateRollback(ctx, api.StackManagedStateRollbackRequestObject{
			StackId: "s", Body: &api.StackManagedStateRollbackJSONRequestBody{ManagedStateVersionId: "v"},
		})
		return err
	}
	err = rolling(over(&fake{err: &imports.Blocked{Detail: "The state version v is current."}}))
	if p, ok := errors.AsType[*problem.Error](err); !ok || p.Problem.Status != http.StatusConflict ||
		p.Problem.Type != problem.TypePrefix+problem.InvalidState.Slug ||
		p.Problem.Detail != "The state version v is current." {
		t.Errorf("a blocked rollback = %v", err)
	}
	searching := func(s Server) error {
		_, err := s.StackSearchManagedStateVersions(ctx,
			api.StackSearchManagedStateVersionsRequestObject{StackId: "s"})
		return err
	}
	for _, err := range []error{workspace.ErrNotFound, stacksapi.ErrNotFound, imports.ErrNoVersion} {
		s := over(&fake{err: err})
		_, uerr := s.TofuWorkspaceUnlock(ctx, api.TofuWorkspaceUnlockRequestObject{TofuWorkspaceId: "w"})
		_, aerr := s.TofuWorkspaceUnlockAll(ctx, api.TofuWorkspaceUnlockAllRequestObject{StackId: "s"})
		got := []error{uerr, aerr}
		switch {
		case errors.Is(err, stacksapi.ErrNotFound):
			got = append(got, importing(s), rolling(s), searching(s))
		case errors.Is(err, imports.ErrNoVersion):
			got = []error{rolling(s)}
		}
		for _, got := range got {
			if p, ok := errors.AsType[*problem.Error](got); !ok ||
				p.Problem.Status != http.StatusNotFound {
				t.Errorf("%v = %v, want 404", err, got)
			}
		}
	}
}
