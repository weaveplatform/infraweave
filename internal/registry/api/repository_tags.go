package api

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// RepositoryTagReader supplies the tags of the repositories modules read, by
// module, the newest first and at most 100 of them; a module whose
// repository has none known is absent. The vcs domain, which keeps the tags,
// implements this back edge in one query and no provider call; the module
// read has already checked reach.
type RepositoryTagReader interface {
	RepositoryTags(ctx context.Context, acct kernel.AccountID, modules map[kernel.ULID]ModuleSource) (map[kernel.ULID][]string, error)
}
