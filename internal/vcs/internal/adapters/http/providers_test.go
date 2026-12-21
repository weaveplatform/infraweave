package http_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/page"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
)

// TestUnitVCSProviderLists lists the providers an account without a
// default GitHub App integration may name, GIT and SHOWCASE first, in pages joined by
// nextCursor, for the account and for a space, and refuses a cursor the
// list did not issue, one past its end and a space the account lacks.
func TestUnitVCSProviderLists(t *testing.T) {
	f := newFixture(t)
	items := func(p api.VCSProviderPage) []api.VCSProvider { return p.Items }

	res, err := f.srv.Providers(f.ctx, api.ProvidersRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	all := []api.VCSProvider{"GIT", "SHOWCASE", "AZURE_DEVOPS", "BITBUCKET_CLOUD", "BITBUCKET_DATACENTER", "GITLAB", "OTHER"}
	if got := res.(api.Providers200JSONResponse).Body; !slices.Equal(items(got), all) ||
		got.NextCursor != nil {
		t.Errorf("providers = %+v", got)
	}
	in, err := f.srv.ProvidersInSpace(f.ctx, api.ProvidersInSpaceRequestObject{
		Params: api.ProvidersInSpaceParams{Id: "acme", Limit: new(api.Limit(1))},
	})
	if err != nil {
		t.Fatal(err)
	}
	first := in.(api.ProvidersInSpace200JSONResponse).Body
	if !slices.Equal(items(first), []api.VCSProvider{"GIT"}) || first.NextCursor == nil {
		t.Fatalf("first page = %+v", first)
	}
	in, err = f.srv.ProvidersInSpace(f.ctx, api.ProvidersInSpaceRequestObject{
		Params: api.ProvidersInSpaceParams{Id: "acme", Cursor: first.NextCursor},
	})
	if err != nil {
		t.Fatal(err)
	}
	if second := in.(api.ProvidersInSpace200JSONResponse).Body; !slices.Equal(items(second), all[1:]) ||
		second.NextCursor != nil {
		t.Errorf("second page = %+v", second)
	}

	gone, err := page.Encode("vcs-providers", kernel.Cursor[string]{Key: "GITHUB", ID: "GITHUB"})
	if err != nil {
		t.Fatal(err)
	}
	for _, cursor := range []string{"nope", gone} {
		_, err := f.srv.Providers(f.ctx, api.ProvidersRequestObject{Params: api.ProvidersParams{Cursor: new(cursor)}})
		if !is(err, problem.InvalidCursor) {
			t.Errorf("providers after cursor %q = %v, want invalid-cursor", cursor, err)
		}
		_, err = f.srv.ProvidersInSpace(f.ctx, api.ProvidersInSpaceRequestObject{
			Params: api.ProvidersInSpaceParams{Id: "acme", Cursor: new(cursor)},
		})
		if !is(err, problem.InvalidCursor) {
			t.Errorf("providersInSpace after cursor %q = %v, want invalid-cursor", cursor, err)
		}
	}
	_, err = f.srv.ProvidersInSpace(f.ctx, api.ProvidersInSpaceRequestObject{Params: api.ProvidersInSpaceParams{Id: "absent"}})
	if !is(err, problem.NotFound) {
		t.Errorf("providersInSpace of a space the account lacks = %v, want not-found", err)
	}
}

// TestUnitVCSProviderListsGitHub lists GITHUB, GIT and SHOWCASE first for an account with
// its default GitHub App integration, as the reference answers one
// GitHub integration.
func TestUnitVCSProviderListsGitHub(t *testing.T) {
	f := newFixture(t)
	app := kernel.NewULID()
	f.store.rows[app] = integration.Integration{
		Account: f.acct, ID: app, Provider: integration.GitHubEnterprise, Space: f.acct.ULID, IsDefault: true,
	}
	res, err := f.srv.Providers(f.ctx, api.ProvidersRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.(api.Providers200JSONResponse).Body.Items; !slices.Equal(got[:3], []api.VCSProvider{"GITHUB", "GIT", "SHOWCASE"}) {
		t.Errorf("providers = %v", got)
	}
}

// TestUnitVCSProviderListsFail answers the store's error, and 401 to a
// request with no principal.
func TestUnitVCSProviderListsFail(t *testing.T) {
	f := newFixture(t)
	f.store.fail = errBoom
	if _, err := f.srv.Providers(f.ctx, api.ProvidersRequestObject{}); !errors.Is(err, errBoom) {
		t.Errorf("providers when the store fails = %v", err)
	}
	if _, err := f.srv.ProvidersInSpace(f.ctx, api.ProvidersInSpaceRequestObject{
		Params: api.ProvidersInSpaceParams{Id: "acme"},
	}); !errors.Is(err, errBoom) {
		t.Errorf("providersInSpace when the store fails = %v", err)
	}
	ctx := t.Context()
	if _, err := f.srv.Providers(ctx, api.ProvidersRequestObject{}); !is(err, problem.Unauthenticated) {
		t.Errorf("providers without a principal = %v, want unauthenticated", err)
	}
	if _, err := f.srv.ProvidersInSpace(ctx, api.ProvidersInSpaceRequestObject{}); !is(err, problem.Unauthenticated) {
		t.Errorf("providersInSpace without a principal = %v, want unauthenticated", err)
	}
}
