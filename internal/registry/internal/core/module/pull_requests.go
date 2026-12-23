package module

import (
	"context"

	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// BindPullRequests binds the vcs domain's read of the open pull requests of
// modules' repositories, which internal/app hands the registry once the vcs
// domain is constructed.
func (s *Service) BindPullRequests(r registryapi.PullRequestReader) { s.requests = r }

// PullRequests reads m's open pull requests; none before BindPullRequests.
func (s *Service) PullRequests(ctx context.Context, m port.Module) ([]registryapi.PullRequest, error) {
	if s.requests == nil {
		return nil, nil
	}
	all, err := s.requests.PullRequests(ctx, m.Account, []registryapi.Module{{ID: m.ID, Slug: m.Slug, Provider: m.Provider, Space: m.Space}})
	if err != nil {
		return nil, err //nolint:wrapcheck // the vcs domain names the read
	}
	return all[m.ID], nil
}
