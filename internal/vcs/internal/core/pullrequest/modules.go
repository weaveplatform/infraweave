package pullrequest

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
)

// Modules reads the open requests of modules' repositories over the
// service's request history.
type Modules struct{ s *Service }

var _ registryapi.PullRequestReader = Modules{}

// Modules is the read of modules' requests.
func (s *Service) Modules() Modules { return Modules{s} }

// PullRequests reads each module's requests as a stack's are read, with a
// test run of the module on a head where a stack has any run. A module that
// is gone, or detached from its repository, has none.
//
// ref: Spacelift's OpenAPI § `Module.pullRequests`: "up to 50 most recent open Pull Requests targeting Module's tracked branch"
func (m Modules) PullRequests(ctx context.Context, acct kernel.AccountID, modules []registryapi.Module) (map[kernel.ULID][]registryapi.PullRequest, error) {
	out := make(map[kernel.ULID][]registryapi.PullRequest, len(modules))
	if m.s.d.Modules == nil {
		return nil, fmt.Errorf("%w: the module registry is unavailable", kernel.ErrUnavailable)
	}
	for _, module := range modules {
		out[module.ID] = []registryapi.PullRequest{}
		src, err := m.s.d.Modules.Source(ctx, acct, module.ID)
		if errors.Is(err, registryapi.ErrNotFound) || err == nil && src.Detached {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("vcs: read module request source: %w", err)
		}
		target := target{
			ID: module.ID, Provider: src.Provider, Integration: src.Integration,
			Namespace: src.Namespace, Repository: src.Repository, Branch: src.Branch,
		}
		if m.s.d.Runs != nil {
			target.Runs = m.s.d.Runs.ModuleTestsOnCommits
		}
		views, err := m.s.requests(ctx, acct, target)
		if err != nil {
			return nil, err
		}
		for _, v := range views {
			out[module.ID] = append(out[module.ID], registryapi.PullRequest(v))
		}
	}
	return out, nil
}
