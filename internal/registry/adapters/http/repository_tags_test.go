package registryhttp_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
)

// repositoryTags answers the tags b and a for every module, failing when
// down, and counts its reads.
type repositoryTags struct {
	down    bool
	calls   int
	sources map[kernel.ULID]registryapi.ModuleSource
}

func (r *repositoryTags) RepositoryTags(_ context.Context, _ kernel.AccountID, modules map[kernel.ULID]registryapi.ModuleSource) (map[kernel.ULID][]string, error) {
	r.calls, r.sources = r.calls+1, modules
	if r.down {
		return nil, errDown
	}
	out := map[kernel.ULID][]string{}
	for id := range modules {
		out[id] = []string{"b", "a"}
	}
	return out, nil
}

// TestUnitModuleViewsReadTheirTagsOnce checks that a module lists its
// repository's tags and that a page of modules reads them in one call.
func TestUnitModuleViewsReadTheirTagsOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := signedIn(t)
	if v := f.create(ctx, t); v.RepositoryTags == nil || len(v.RepositoryTags) != 0 {
		t.Errorf("repositoryTags with no reader = %v, want an empty list", v.RepositoryTags)
	}
	if err := f.calls(ctx)["ModuleCreate"](); err != nil {
		t.Fatal(err)
	}
	tags := &repositoryTags{}
	f.svc.BindRepositoryTags(tags)
	want := []string{"b", "a"}
	one, err := f.srv.Module(ctx, api.ModuleRequestObject{ModuleId: "terraform-aws-vpc"})
	if err != nil || !slices.Equal(one.(api.Module200JSONResponse).Body.RepositoryTags, want) {
		t.Errorf("a module = %+v, %v", one, err)
	}
	for _, src := range tags.sources {
		if src.Repository != "terraform-aws-vpc" {
			t.Errorf("asked for the tags of %+v", src)
		}
	}
	tags.calls = 0
	page, err := f.srv.Modules(ctx, api.ModulesRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	items := page.(api.Modules200JSONResponse).Body.Items
	if len(items) != 2 || !slices.Equal(items[1].RepositoryTags, want) || tags.calls != 1 {
		t.Errorf("a page of %d modules took %d reads", len(items), tags.calls)
	}
	tags.calls = 0
	found, err := f.srv.SearchModules(ctx, api.SearchModulesRequestObject{Body: &api.SearchModulesRequest{}})
	if err != nil {
		t.Fatal(err)
	}
	edges := found.(api.SearchModules200JSONResponse).Body.Edges
	if len(edges) != 2 || !slices.Equal(edges[0].Node.RepositoryTags, want) || tags.calls != 1 {
		t.Errorf("a search of %d modules took %d reads", len(edges), tags.calls)
	}
	tags.down = true
	for _, call := range []string{"Module", "Modules", "SearchModules"} {
		if err := f.calls(ctx)[call](); !errors.Is(err, errDown) {
			t.Errorf("%s with the tags unread = %v", call, err)
		}
	}
}
