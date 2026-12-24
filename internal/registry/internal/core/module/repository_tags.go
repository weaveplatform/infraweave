package module

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// BindRepositoryTags binds the vcs domain's read of the tags of modules'
// repositories, which internal/app hands the registry once the vcs domain
// is constructed.
func (s *Service) BindRepositoryTags(r registryapi.RepositoryTagReader) { s.tags = r }

// RepositoryTags reads the tags of the repositories of acct's modules, by
// module, in one read; none before BindRepositoryTags.
func (s *Service) RepositoryTags(ctx context.Context, acct kernel.AccountID, modules []port.Module) (map[kernel.ULID][]string, error) {
	if s.tags == nil {
		return map[kernel.ULID][]string{}, nil
	}
	sources := make(map[kernel.ULID]registryapi.ModuleSource, len(modules))
	for _, m := range modules {
		sources[m.ID] = SourceOf(m)
	}
	return s.tags.RepositoryTags(ctx, acct, sources) //nolint:wrapcheck // the vcs domain names the read
}
