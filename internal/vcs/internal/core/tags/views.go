package tags

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
)

// RepositoryTags implements stacksapi.RepositoryTagReader. A stack detached
// from its integration, or that reads through none, is absent.
func (s *Service) RepositoryTags(ctx context.Context, acct kernel.AccountID, stacks []stacksapi.Settings) (map[kernel.ULID][]string, error) {
	bindings := make([]Binding, 0, len(stacks))
	for _, st := range stacks {
		if !st.VCSDetached {
			bindings = append(bindings, binding(st.ID, st.Provider, st.VCSIntegration, st.Namespace, st.Repository))
		}
	}
	return s.of(ctx, acct, bindings)
}

// Modules is a Service as the registry reads it.
type Modules struct{ *Service }

// RepositoryTags implements registryapi.RepositoryTagReader, as the
// Service's does for stacks.
func (m Modules) RepositoryTags(ctx context.Context, acct kernel.AccountID, modules map[kernel.ULID]registryapi.ModuleSource) (map[kernel.ULID][]string, error) {
	bindings := make([]Binding, 0, len(modules))
	for id, src := range modules {
		if !src.Detached {
			bindings = append(bindings, binding(id, src.Provider, src.Integration, src.Namespace, src.Repository))
		}
	}
	return m.of(ctx, acct, bindings)
}

func binding(id kernel.ULID, provider string, in *kernel.ULID, namespace, name string) Binding {
	return Binding{ID: id, Provider: integration.CanonicalProvider(provider), Integration: in, Namespace: namespace, Name: name}
}

func (s *Service) of(ctx context.Context, acct kernel.AccountID, bindings []Binding) (map[kernel.ULID][]string, error) {
	if len(bindings) == 0 {
		return map[kernel.ULID][]string{}, nil
	}
	return s.d.Store.TagsOf(ctx, acct, bindings) //nolint:wrapcheck // the store names the read
}

var (
	_ stacksapi.RepositoryTagReader   = (*Service)(nil)
	_ registryapi.RepositoryTagReader = Modules{}
)
