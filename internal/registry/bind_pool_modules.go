package registry

import (
	"context"
	"slices"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/adapters/postgres"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// PoolModules answers the stacks domain the modules that run on each
// private worker pool, which a pool's users list beside its stacks.
func (d *Domain) PoolModules() stacksapi.PoolModules { return poolModules{store: d.store} }

type poolModules struct{ store *postgres.Store }

func (m poolModules) OfPools(ctx context.Context, acct kernel.AccountID, pools []kernel.ULID) (map[kernel.ULID][]stacksapi.ModuleUser, error) {
	ms, err := m.store.OfPools(ctx, acct, pools)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := map[kernel.ULID][]stacksapi.ModuleUser{}
	for _, mod := range ms {
		pool := *mod.WorkerPool
		out[pool] = append(out[pool], stacksapi.ModuleUser{
			Slug: mod.Slug, Name: mod.Name, Space: mod.Space, Description: mod.Description,
			Labels: slices.Clone(mod.Labels), Repository: mod.Repository, Branch: mod.Branch,
			ProjectRoot: mod.ProjectRoot, Provider: mod.Provider, Disabled: mod.Disabled, CreatedAt: mod.CreatedAt,
		})
	}
	return out, nil
}
