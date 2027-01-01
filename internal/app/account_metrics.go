package app

import (
	"context"
	"time"

	"golang.org/x/sync/errgroup"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
)

// accountReads is how many accounts one scrape reads at a time, so that it
// leaves the API most of the database pool.
const accountReads = 4

// accountSources read every account's figures from the domains, as their own
// operations answer them. An installation without public workers reports
// zeros for the public pool, as Spacelift's exporter does self-hosted.
func accountSources(d Domains, publicPool bool) observe.AccountSources {
	return observe.AccountSources{
		PublicWorkerPools: func(ctx context.Context) ([]observe.PublicWorkerPool, error) {
			if !publicPool {
				return eachAccount(ctx, d, func(context.Context, accessapi.InstallationAccount) (observe.PublicWorkerPool, error) {
					return observe.PublicWorkerPool{Parallelism: new(int64)}, nil
				}, func(p *observe.PublicWorkerPool, t observe.Tenant) { p.Tenant = t })
			}
			counts, err := d.Runs.PublicByAccount(ctx)
			if err != nil {
				return nil, err //nolint:wrapcheck // the domain names the read
			}
			return eachAccount(ctx, d, func(ctx context.Context, a accessapi.InstallationAccount) (observe.PublicWorkerPool, error) {
				q, err := d.Features.Entitlements().Quota(ctx, a.Organization, a.ID, featuresapi.PublicWorkerSlots)
				return observe.PublicWorkerPool{
					Pending: counts[a.ID].Pending, Busy: counts[a.ID].Busy, Parallelism: q.Value,
				}, err //nolint:wrapcheck // the domain names the read
			}, func(p *observe.PublicWorkerPool, t observe.Tenant) { p.Tenant = t })
		},
		WorkerPools: func(ctx context.Context) ([]observe.WorkerPool, error) { return workerPools(ctx, d) },
		Usage: func(ctx context.Context) ([]observe.Usage, error) {
			figures, seats := d.Runs.UsageFigures(), d.Access.AccountSeats()
			return eachAccount(ctx, d, func(ctx context.Context, a accessapi.InstallationAccount) (observe.Usage, error) {
				f, err := figures.Figures(ctx, a.ID)
				if err != nil {
					return observe.Usage{}, err //nolint:wrapcheck // the domain names the read
				}
				n, err := seats.SeatsInUse(ctx, a.Organization, a.ID)
				return observe.Usage{
					From: f.From, To: f.To, Private: minutes(f.PrivateMinutes), Public: minutes(f.PublicMinutes), Seats: n,
				}, err //nolint:wrapcheck // the domain names the read
			}, func(u *observe.Usage, t observe.Tenant) { u.Tenant = t })
		},
	}
}

func minutes(n float64) time.Duration { return time.Duration(n * float64(time.Minute)) }

func tenant(a accessapi.InstallationAccount) observe.Tenant {
	return observe.Tenant{Account: a.Slug, Organization: a.OrganizationSlug}
}

// eachAccount reads one figure of every account, accountReads at a time, and
// labels it with its tenant.
func eachAccount[T any](
	ctx context.Context, d Domains,
	read func(context.Context, accessapi.InstallationAccount) (T, error), label func(*T, observe.Tenant),
) ([]T, error) {
	accounts, err := d.Access.InstallationAccounts(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the domain names the read
	}
	out := make([]T, len(accounts))
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(accountReads)
	for i, a := range accounts {
		g.Go(func() error {
			v, err := read(ctx, a)
			label(&v, tenant(a))
			out[i] = v
			return err
		})
	}
	return out, g.Wait() //nolint:wrapcheck // read's own error
}

func workerPools(ctx context.Context, d Domains) ([]observe.WorkerPool, error) {
	accounts, err := d.Access.InstallationAccounts(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the domain names the read
	}
	tenants := make(map[kernel.AccountID]observe.Tenant, len(accounts))
	for _, a := range accounts {
		tenants[a.ID] = tenant(a)
	}
	pools, err := d.Workers.PoolWorkers(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the domain names the read
	}
	waiting, err := d.Runs.WaitingByPool(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the domain names the read
	}
	out := make([]observe.WorkerPool, 0, len(pools))
	for _, p := range pools {
		// An account created since the first read has its pools in the next
		// scrape, rather than without labels in this one.
		if t, ok := tenants[p.Account]; ok {
			out = append(out, observe.WorkerPool{
				Tenant: t, ID: p.Pool.String(), Name: p.Name,
				Pending: waiting[p.Pool], Busy: p.Busy, Workers: p.Workers, Drained: p.Drained,
			})
		}
	}
	return out, nil
}
