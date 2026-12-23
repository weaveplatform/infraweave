package http

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// pullRequests fills v's pullRequests with m's open pull requests.
func (s Server) pullRequests(ctx context.Context, m port.Module, v *api.Module) error {
	requests, err := s.svc.PullRequests(ctx, m)
	if err != nil {
		return err //nolint:wrapcheck // the vcs domain names the read
	}
	for _, r := range requests {
		runs := make([]api.RunRef, len(r.Runs))
		for i, id := range r.Runs {
			runs[i] = api.RunRef{Id: id.String()}
		}
		v.PullRequests = append(v.PullRequests, api.PullRequest{
			Id: r.ID, AuthorLogin: r.AuthorLogin, Title: r.Title, Url: r.URL,
			HeadBranch: r.HeadBranch, HeadBranchURL: r.HeadBranchURL, HeadSHA: r.HeadSHA, Draft: r.Draft,
			CreatedAt: unix(r.CreatedAt.Unix()), UpdatedAt: unix(r.UpdatedAt.Unix()), Runs: runs,
		})
	}
	return nil
}
