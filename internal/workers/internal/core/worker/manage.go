package worker

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
	"github.com/weaveplatform/infraweave/internal/workers/internal/core/pool"
)

// pool reads acct's pool id; pool.ErrNotFound when acct lacks it.
func (s *Service) pool(ctx context.Context, acct kernel.AccountID, id string) (pool.Pool, error) {
	ulid, err := kernel.ParseULID(id)
	if err != nil {
		return pool.Pool{}, fmt.Errorf("%w: %s", pool.ErrNotFound, id)
	}
	return s.store.Get(ctx, acct, ulid, false) //nolint:wrapcheck // the store names the read
}

// DrainSet drains or undrains p's account's worker id of the pool named, and
// answers it. A drained worker takes no new run and finishes its current
// one; its held poll answers at once. The route has decided
// WORKER_DRAIN_SET on the pool's space; a worker the pool lacks is a
// *pool.Missing.
//
// ref: decision 0008 § "Worker status, drain, cycle and reset"
func (s *Service) DrainSet(ctx context.Context, p kernel.Principal, poolID, id string, drain bool) (Worker, error) {
	in, err := s.pool(ctx, p.AccountID, poolID)
	if err != nil {
		return Worker{}, err
	}
	ulid, err := kernel.ParseULID(id)
	if err != nil {
		return Worker{}, &pool.Missing{Kind: "worker", ID: id}
	}
	change := workersapi.WorkerUndrained
	if drain {
		change = workersapi.WorkerDrained
	}
	var w Worker
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		var changed bool
		if w, changed, err = s.store.Drain(ctx, p.AccountID, in.ID, ulid, drain); err != nil || !changed {
			return err //nolint:wrapcheck // the store names the write
		}
		if err := s.tell(ctx, change, w); err != nil {
			return err
		}
		//nolint:wrapcheck // the trail names the write
		return audit.Change(ctx, p, audit.WorkerSetDrain, audit.Resource("", w.ID, "", ""), audit.Resource("WORKER_POOL", in.ID, "", in.Name))
	})
	if errors.Is(err, ErrNotFound) {
		return Worker{}, &pool.Missing{Kind: "worker", ID: id}
	}
	return w, err //nolint:wrapcheck // the store's or the outbox's
}

// Cycle asks every worker of p's account's pool named to exit: an idle launcher
// at once, a busy one after its run. The route has decided
// WORKER_POOL_CYCLE on the pool's space.
func (s *Service) Cycle(ctx context.Context, p kernel.Principal, poolID string) error {
	in, err := s.pool(ctx, p.AccountID, poolID)
	if err != nil {
		return err
	}
	//nolint:wrapcheck // the store and the trail name the writes
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		if err := s.store.Cycle(ctx, p.AccountID, in.ID); err != nil {
			return err
		}
		return audit.Change(ctx, p, audit.WorkerPoolCycle, audit.Resource("", in.ID, "", in.Name))
	})
}

// Search reads a page of the workers of acct's pool named. The route has
// decided SPACE_READ on the pool's space.
func (s *Service) Search(ctx context.Context, acct kernel.AccountID, poolID string, in search.Input) (search.Result[Worker], error) {
	p, err := s.pool(ctx, acct, poolID)
	if err != nil {
		return search.Result[Worker]{}, err
	}
	//nolint:wrapcheck // the store names the read; a refusal is answered as it is
	return s.store.SearchWorkers(ctx, acct, p.ID, p.Space, in)
}

// Suggest lists the values the workers of acct's pool named hold. The
// route has decided SPACE_READ on the pool's space.
func (s *Service) Suggest(ctx context.Context, acct kernel.AccountID, poolID string, in search.SuggestionsInput) (search.Suggestions, error) {
	p, err := s.pool(ctx, acct, poolID)
	if err != nil {
		return search.Suggestions{}, err
	}
	//nolint:wrapcheck // as above
	return s.store.SuggestWorkers(ctx, acct, p.ID, p.Space, in)
}

// OfPools reads the workers of acct's pools, by pool, oldest first.
func (s *Service) OfPools(ctx context.Context, acct kernel.AccountID, pools []kernel.ULID) (map[kernel.ULID][]Worker, error) {
	return s.store.OfPools(ctx, acct, pools) //nolint:wrapcheck // the store names the read
}
