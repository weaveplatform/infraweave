package registryhttp_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
)

// requests answers one open request for every module, failing when down.
type requests struct {
	one  registryapi.PullRequest
	down bool
	// host is the web host of every module's integration, which hostDown
	// fails to read.
	host     string
	hostDown bool
}

func (r *requests) WebHost(context.Context, kernel.AccountID, registryapi.Module) (string, error) {
	if r.hostDown {
		return "", errDown
	}
	return r.host, nil
}

func (r *requests) PullRequests(_ context.Context, _ kernel.AccountID, modules []registryapi.Module) (map[kernel.ULID][]registryapi.PullRequest, error) {
	if r.down {
		return nil, errDown
	}
	out := map[kernel.ULID][]registryapi.PullRequest{}
	for _, m := range modules {
		out[m.ID] = []registryapi.PullRequest{r.one}
	}
	return out, nil
}

// TestUnitModuleViewListsItsPullRequests checks each member of a request in
// a module's view, and an empty list with none.
func TestUnitModuleViewListsItsPullRequests(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := signedIn(t)
	if v := f.create(ctx, t); v.PullRequests == nil || len(v.PullRequests) != 0 {
		t.Errorf("pullRequests with none = %v, want an empty list", v.PullRequests)
	}
	run, at := kernel.NewULID(), time.Unix(1800000000, 0)
	f.requests.one = registryapi.PullRequest{
		ID: "17", AuthorLogin: "dev", Title: "Bump", URL: "https://git.example/17", HeadBranch: "feature",
		HeadBranchURL: "https://git.example/feature", HeadSHA: "abc", Draft: true, CreatedAt: at, UpdatedAt: at.Add(time.Second), Runs: []kernel.ULID{run},
	}
	f.svc.BindPullRequests(f.requests)
	res, err := f.srv.Module(ctx, api.ModuleRequestObject{ModuleId: "terraform-aws-vpc"})
	if err != nil {
		t.Fatal(err)
	}
	want := []api.PullRequest{{
		Id: "17", AuthorLogin: "dev", Title: "Bump", Url: "https://git.example/17", HeadBranch: "feature",
		HeadBranchURL: "https://git.example/feature", HeadSHA: "abc", Draft: true, CreatedAt: 1800000000, UpdatedAt: 1800000001,
		Runs: []api.RunRef{{Id: run.String()}},
	}}
	v := res.(api.Module200JSONResponse).Body
	if !reflect.DeepEqual(v.PullRequests, want) || v.ApiHost != nil {
		t.Errorf("pullRequests = %+v, want %+v, apiHost %v", v.PullRequests, want, v.ApiHost)
	}
	f.requests.host = "https://gitlab.example.com"
	res, err = f.srv.Module(ctx, api.ModuleRequestObject{ModuleId: "terraform-aws-vpc"})
	if err != nil || *res.(api.Module200JSONResponse).Body.ApiHost != f.requests.host {
		t.Errorf("a module on GitLab = %+v, %v", res, err)
	}
	f.requests.hostDown = true
	if _, err := f.srv.Module(ctx, api.ModuleRequestObject{ModuleId: "terraform-aws-vpc"}); !errors.Is(err, errDown) {
		t.Errorf("a module whose host cannot be read = %v", err)
	}
}
