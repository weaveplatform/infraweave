package feedback

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
)

// PullRequestFilter selects open pull requests of one repository. An empty
// member selects them all.
type PullRequestFilter struct {
	Integration           kernel.ULID
	Namespace, Repository string
	Number, Head, Base    string
}

// Find answers the open pull requests of the repository of m's stack or
// module that m names, none when that repository takes no comments.
func (s *Service) Find(ctx context.Context, acct kernel.AccountID, m vcsapi.PullRequestMatch) ([]kernel.ULID, error) {
	if s.comments == nil || m.ID == nil && m.Commit == "" && m.Branch == "" {
		return nil, nil
	}
	src, current, err := s.commentSource(ctx, acct, m.Owner, m.Module)
	if err != nil {
		return nil, err
	}
	if src.Detached || s.comments.Providers[src.Provider] == nil {
		return nil, nil
	}
	in, found, err := s.comments.Integrations.Binding(ctx, acct, src.Provider, src.Integration)
	if err != nil {
		return nil, fmt.Errorf("VCS comment integration: %w", err)
	}
	if !found {
		return nil, nil
	}
	filter := PullRequestFilter{Integration: in.ID, Namespace: src.Namespace, Repository: src.Repository, Head: m.Commit, Base: m.Branch}
	if m.ID != nil {
		filter.Number = strconv.FormatInt(*m.ID, 10)
	}
	ids, err := s.comments.Store.OpenPullRequests(ctx, acct, filter)
	if err != nil {
		return nil, err //nolint:wrapcheck // store names its read
	}
	if current != nil {
		if err := s.commentSelectionCurrent(ctx, acct, *current, in); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// commentSource is where the source of a stack or module lives, detached when
// the owner is gone, and a stack's settings to check it against again.
func (s *Service) commentSource(ctx context.Context, acct kernel.AccountID, owner kernel.ULID, module bool) (registryapi.ModuleSource, *stacksapi.Settings, error) {
	if module {
		src, err := s.comments.Modules.Source(ctx, acct, owner)
		if errors.Is(err, registryapi.ErrNotFound) {
			return registryapi.ModuleSource{Detached: true}, nil, nil
		}
		if err != nil {
			return src, nil, fmt.Errorf("VCS comment module: %w", err)
		}
		return src, nil, nil
	}
	st, err := s.comments.Stacks.Settings(ctx, acct, owner)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return registryapi.ModuleSource{Detached: true}, nil, nil
	}
	if err != nil {
		return registryapi.ModuleSource{}, nil, fmt.Errorf("VCS comment stack: %w", err)
	}
	return registryapi.ModuleSource{
		Provider: st.Provider, Namespace: st.Namespace, Repository: st.Repository, Integration: st.VCSIntegration, Detached: st.VCSDetached,
	}, &st, nil
}
