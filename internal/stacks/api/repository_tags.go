package api

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// RepositoryTagReader supplies the tags of the repositories stacks read, by
// stack, the newest first and at most 100 of them; a stack whose repository
// has none known is absent. The vcs domain, which keeps the tags, implements
// this back edge in one query and no provider call; the stack read has
// already checked reach.
type RepositoryTagReader interface {
	RepositoryTags(ctx context.Context, acct kernel.AccountID, stacks []Settings) (map[kernel.ULID][]string, error)
}
