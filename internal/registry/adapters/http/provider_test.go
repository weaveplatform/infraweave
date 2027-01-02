package registryhttp_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
	registryhttp "github.com/weaveplatform/infraweave/internal/registry/adapters/http"
	"github.com/weaveplatform/infraweave/internal/registry/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/core/provider"
)

// providers keeps Terraform providers in memory by type, failing every
// call when down.
type providers struct {
	rows map[string]port.Provider
	down bool
}

func (s *providers) err() error {
	if s.down {
		return errDown
	}
	return nil
}

func (s *providers) CreateProvider(_ context.Context, p port.Provider) error {
	if _, ok := s.rows[p.Type]; ok {
		return port.ErrExists
	}
	s.rows[p.Type] = p
	return s.err()
}

func (s *providers) PurgeProviders(context.Context, kernel.AccountID, int) (bool, error) {
	return true, s.err()
}

func (s *providers) Provider(_ context.Context, _ kernel.AccountID, typ string, _ port.Lock) (port.Provider, error) {
	if err := s.err(); err != nil {
		return port.Provider{}, err
	}
	p, ok := s.rows[typ]
	if !ok {
		return port.Provider{}, port.ErrNotFound
	}
	return p, nil
}

func (s *providers) WriteProvider(_ context.Context, p port.Provider, prior int64) error {
	if s.rows[p.Type].Version != prior {
		return kernel.ErrStale
	}
	s.rows[p.Type] = p
	return s.err()
}

func (s *providers) DeleteProvider(_ context.Context, _ kernel.AccountID, typ string, prior int64) error {
	if s.rows[typ].Version != prior {
		return kernel.ErrStale
	}
	delete(s.rows, typ)
	return s.err()
}

func (s *providers) ListProviders(context.Context, kernel.AccountID) ([]port.Provider, error) {
	out := make([]port.Provider, 0, len(s.rows))
	for _, p := range s.rows {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b port.Provider) int { return strings.Compare(a.Type, b.Type) })
	return out, s.err()
}

// providerAccess is the top space and team, every action granted but
// creating a provider in team, the caller reading the top space alone
// and holding held there; it fails every call when down.
type providerAccess struct {
	accessapi.Spaces
	accessapi.Authorizer

	top, team kernel.ULID
	held      []accessapi.Action
	down      bool
}

func (a *providerAccess) err() error {
	if a.down {
		return errDown
	}
	return nil
}

func (a *providerAccess) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	switch slug {
	case "root":
		return a.top, nil
	case "team":
		return a.team, nil
	}
	return kernel.ULID{}, accessapi.ErrNoSpace
}

func (a *providerAccess) Hold(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

func (a *providerAccess) Slugs(context.Context, kernel.AccountID) (map[kernel.ULID]string, error) {
	return map[kernel.ULID]string{a.top: "root", a.team: "team"}, a.err()
}

func (a *providerAccess) Authorize(_ context.Context, _ kernel.Principal, action accessapi.Action, space kernel.ULID) (bool, error) {
	return action != accessapi.ActionTerraformProviderCreate || space != a.team, nil
}

func (a *providerAccess) Reachable(context.Context, kernel.Principal, accessapi.Action) ([]kernel.ULID, error) {
	return []kernel.ULID{a.top}, a.err()
}

func (a *providerAccess) Actions(context.Context, kernel.Principal, kernel.ULID) ([]accessapi.Action, error) {
	return a.held, a.err()
}

type providerFixture struct {
	srv    registryhttp.Server
	store  *providers
	access *providerAccess
}

func newProviderFixture() *providerFixture {
	f := &providerFixture{
		store:  &providers{rows: map[string]port.Provider{}},
		access: &providerAccess{top: kernel.NewULID(), team: kernel.NewULID()},
	}
	svc := provider.New(provider.Deps{Store: f.store, DB: db{}, Spaces: f.access, Authz: f.access})
	f.srv = registryhttp.New(nil, f.access, f.access, &accounts{}, registryhttp.Attached{}, "registry.example.com").WithProviders(svc)
	return f
}

// create posts the provider typ in space through f's server.
func (f *providerFixture) create(t *testing.T, ctx context.Context, typ, space string) api.TerraformProvider {
	t.Helper()
	res, err := f.srv.TerraformProviderCreate(ctx, api.TerraformProviderCreateRequestObject{
		Body: &api.TerraformProviderCreateRequest{Type: typ, Space: space, Labels: &[]string{"b", "a", "b"}},
	})
	if err != nil {
		t.Fatalf("create %s: %v", typ, err)
	}
	return res.(api.TerraformProviderCreate201JSONResponse).Body
}

// status is the problem status err answers, 0 for no problem.
func status(err error) int {
	if pe, ok := errors.AsType[*problem.Error](err); ok {
		return pe.Problem.Status
	}
	return 0
}

// TestUnitProviderRoutes creates, reads, replaces, patches and deletes a
// provider through the partial, answering its allowedActions as the
// caller's among the four a provider lists and its ETag from its version.
func TestUnitProviderRoutes(t *testing.T) {
	ctx := signedIn(t)
	f := newProviderFixture()
	f.access.held = []accessapi.Action{
		accessapi.ActionSpaceRead, accessapi.ActionTerraformProviderCreate,
		accessapi.ActionTerraformProviderUpdate, accessapi.ActionTerraformProviderVersionPublish,
	}
	v := f.create(t, ctx, "widgets", "root")
	if v.Id != "widgets" || v.Space != "root" || v.SpaceDetails.Id != "root" || v.Public || v.Deleted ||
		!slices.Equal(v.Labels, []string{"a", "b"}) || len(v.Versions) != 0 ||
		!slices.Equal(v.AllowedActions, []api.Action{api.Action(accessapi.ActionTerraformProviderUpdate)}) {
		t.Errorf("create = %+v", v)
	}

	got, err := f.srv.TerraformProvider(ctx, api.TerraformProviderRequestObject{TerraformProviderId: "widgets"})
	if err != nil || *got.(api.TerraformProvider200JSONResponse).Headers.ETag != strict.ETag(1) {
		t.Fatalf("get = %+v, %v", got, err)
	}
	put, err := f.srv.TerraformProviderUpdate(ctx, api.TerraformProviderUpdateRequestObject{
		TerraformProviderId: "widgets", Params: api.TerraformProviderUpdateParams{IfMatch: new(strict.ETag(1))},
		Body: &api.TerraformProviderUpdateRequest{Space: "root", Description: new("New")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if b := put.(api.TerraformProviderUpdate200JSONResponse); *b.Body.Description != "New" || len(b.Body.Labels) != 0 ||
		*b.Headers.ETag != strict.ETag(2) {
		t.Errorf("update = %+v", b)
	}
	_, err = f.srv.TerraformProviderUpdate(ctx, api.TerraformProviderUpdateRequestObject{
		TerraformProviderId: "widgets", Params: api.TerraformProviderUpdateParams{IfMatch: new(strict.ETag(1))},
		Body: &api.TerraformProviderUpdateRequest{Space: "root"},
	})
	if !errors.Is(err, kernel.ErrStale) {
		t.Errorf("update at a stale ETag = %v, want kernel.ErrStale", err)
	}
	patched, err := f.srv.TerraformProviderPatch(ctx, api.TerraformProviderPatchRequestObject{
		TerraformProviderId: "widgets", Body: &api.MergePatch{"labels": []any{"z"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if b := patched.(api.TerraformProviderPatch200JSONResponse); *b.Body.Description != "New" ||
		!slices.Equal(b.Body.Labels, []string{"z"}) || *b.Headers.ETag != strict.ETag(3) {
		t.Errorf("patch = %+v", b)
	}
	if _, err := f.srv.TerraformProviderPatch(ctx, api.TerraformProviderPatchRequestObject{TerraformProviderId: "widgets"}); err != nil {
		t.Errorf("an empty patch = %v", err)
	}

	_, err = f.srv.TerraformProviderUpdate(ctx, api.TerraformProviderUpdateRequestObject{
		TerraformProviderId: "widgets", Body: &api.TerraformProviderUpdateRequest{Space: "team"},
	})
	if pe, ok := errors.AsType[*problem.Error](err); !ok || pe.Problem.Status != 403 ||
		pe.Problem.Action != string(accessapi.ActionTerraformProviderCreate) {
		t.Errorf("a move without TERRAFORM_PROVIDER_CREATE in the target = %v, want 403 naming it", err)
	}

	del, err := f.srv.TerraformProviderDelete(ctx, api.TerraformProviderDeleteRequestObject{TerraformProviderId: "widgets"})
	if err != nil || !del.(api.TerraformProviderDelete200JSONResponse).Body.Deleted {
		t.Errorf("delete = %+v, %v, want deleted true", del, err)
	}
	for name, call := range map[string]func() error{
		"get": func() error {
			_, err := f.srv.TerraformProvider(ctx, api.TerraformProviderRequestObject{TerraformProviderId: "widgets"})
			return err
		},
		"delete": func() error {
			_, err := f.srv.TerraformProviderDelete(ctx, api.TerraformProviderDeleteRequestObject{TerraformProviderId: "widgets"})
			return err
		},
		"update": func() error {
			_, err := f.srv.TerraformProviderUpdate(ctx, api.TerraformProviderUpdateRequestObject{
				TerraformProviderId: "widgets", Body: &api.TerraformProviderUpdateRequest{Space: "root"},
			})
			return err
		},
		"patch": func() error {
			_, err := f.srv.TerraformProviderPatch(ctx, api.TerraformProviderPatchRequestObject{TerraformProviderId: "widgets"})
			return err
		},
	} {
		if got := status(call()); got != 404 {
			t.Errorf("%s of a deleted provider answers %d, want 404", name, got)
		}
	}
}

// TestUnitProviderVisibilityRoute makes a provider public and answers
// making a private one private 409 in the reference's words, and a
// public one public 409 in the same way.
func TestUnitProviderVisibilityRoute(t *testing.T) {
	ctx := signedIn(t)
	f := newProviderFixture()
	f.create(t, ctx, "widgets", "root")
	set := func(public bool) (api.TerraformProviderSetVisibilityResponseObject, error) {
		return f.srv.TerraformProviderSetVisibility(ctx, api.TerraformProviderSetVisibilityRequestObject{
			TerraformProviderId: "widgets", Body: &api.TerraformProviderSetVisibilityRequest{Public: public},
		})
	}
	_, err := set(false)
	if pe, ok := errors.AsType[*problem.Error](err); !ok || pe.Problem.Status != 409 ||
		pe.Problem.Detail != "provider is already private" {
		t.Errorf("private again = %v, want 409 provider is already private", err)
	}
	res, err := set(true)
	if err != nil || !res.(api.TerraformProviderSetVisibility200JSONResponse).Body.Public {
		t.Errorf("public = %+v, %v", res, err)
	}
	_, err = set(true)
	if pe, ok := errors.AsType[*problem.Error](err); !ok || pe.Problem.Status != 409 ||
		pe.Problem.Detail != "provider is already public" {
		t.Errorf("public again = %v, want 409 provider is already public", err)
	}
	f.access.down = true
	if _, err := set(false); !errors.Is(err, errDown) {
		t.Errorf("when the view's read fails = %v, want its error", err)
	}
	if got := status(func() error {
		_, err := f.srv.TerraformProviderSetVisibility(t.Context(), api.TerraformProviderSetVisibilityRequestObject{})
		return err
	}()); got != 401 {
		t.Errorf("without a principal answers %d, want 401", got)
	}
}

// TestUnitProviderCreateRefusals answers a taken type 409 in the
// reference's words, a bad type as the service's *kernel.Invalid, and a
// missing space 404.
func TestUnitProviderCreateRefusals(t *testing.T) {
	ctx := signedIn(t)
	f := newProviderFixture()
	f.create(t, ctx, "widgets", "root")
	create := func(typ, space string) error {
		_, err := f.srv.TerraformProviderCreate(ctx, api.TerraformProviderCreateRequestObject{
			Body: &api.TerraformProviderCreateRequest{Type: typ, Space: space},
		})
		return err
	}
	err := create("widgets", "team")
	if pe, ok := errors.AsType[*problem.Error](err); !ok || pe.Problem.Status != 409 ||
		pe.Problem.Detail != "this provider already exists in this account" {
		t.Errorf("a taken type = %v, want 409", err)
	}
	if !errors.As(create("Widgets", "root"), new(*kernel.Invalid)) {
		t.Error("a type in upper case is not a *kernel.Invalid")
	}
	if got := status(create("gadgets", "absent")); got != 404 {
		t.Errorf("a missing space answers %d, want 404", got)
	}
	f.access.down = true
	if err := create("gadgets", "root"); !errors.Is(err, errDown) {
		t.Errorf("create when the view's read fails = %v, want its error", err)
	}
}

// TestUnitProviderList lists the providers of the spaces the caller
// reads, by type, in pages joined by nextCursor, and refuses a cursor
// the list did not issue.
func TestUnitProviderList(t *testing.T) {
	ctx := signedIn(t)
	f := newProviderFixture()
	for _, typ := range []string{"zeta", "alpha", "mid"} {
		f.create(t, ctx, typ, "root")
	}
	f.create(t, ctx, "hidden", "team")
	list := func(cursor *string) (api.TerraformProviderPage, error) {
		res, err := f.srv.TerraformProviders(ctx, api.TerraformProvidersRequestObject{
			Params: api.TerraformProvidersParams{Cursor: cursor, Limit: new(api.Limit(2))},
		})
		if err != nil {
			return api.TerraformProviderPage{}, err
		}
		return res.(api.TerraformProviders200JSONResponse).Body, nil
	}
	ids := func(p api.TerraformProviderPage) []string {
		out := make([]string, 0, len(p.Items))
		for _, it := range p.Items {
			out = append(out, it.Id)
		}
		return out
	}
	first, err := list(nil)
	if err != nil || !slices.Equal(ids(first), []string{"alpha", "mid"}) || first.NextCursor == nil {
		t.Fatalf("first page = %v, %v", ids(first), err)
	}
	second, err := list(first.NextCursor)
	if err != nil || !slices.Equal(ids(second), []string{"zeta"}) || second.NextCursor != nil {
		t.Errorf("second page = %v, %v", ids(second), err)
	}
	if got := status(func() error { _, err := list(new("nope")); return err }()); got != 400 {
		t.Errorf("a bad cursor answers %d, want 400", got)
	}
	f.store.down = true
	if _, err := list(nil); !errors.Is(err, errDown) {
		t.Errorf("list when the store fails = %v, want its error", err)
	}
	f.store.down = false
	f.access.down = true
	if _, err := list(nil); !errors.Is(err, errDown) {
		t.Errorf("list when the authorizer fails = %v, want its error", err)
	}
}

// TestUnitProviderRoutesUnauthenticated answers 401 from every route to
// a request with no principal.
func TestUnitProviderRoutesUnauthenticated(t *testing.T) {
	ctx := t.Context()
	f := newProviderFixture()
	for name, call := range map[string]func() error{
		"list": func() error {
			_, err := f.srv.TerraformProviders(ctx, api.TerraformProvidersRequestObject{})
			return err
		},
		"create": func() error {
			_, err := f.srv.TerraformProviderCreate(ctx, api.TerraformProviderCreateRequestObject{})
			return err
		},
		"get": func() error {
			_, err := f.srv.TerraformProvider(ctx, api.TerraformProviderRequestObject{})
			return err
		},
		"update": func() error {
			_, err := f.srv.TerraformProviderUpdate(ctx, api.TerraformProviderUpdateRequestObject{})
			return err
		},
		"patch": func() error {
			_, err := f.srv.TerraformProviderPatch(ctx, api.TerraformProviderPatchRequestObject{})
			return err
		},
		"delete": func() error {
			_, err := f.srv.TerraformProviderDelete(ctx, api.TerraformProviderDeleteRequestObject{})
			return err
		},
	} {
		if got := status(call()); got != 401 {
			t.Errorf("%s answers %d, want 401", name, got)
		}
	}
}
