package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
	"github.com/weaveplatform/infraweave/internal/workers/internal/core/pool"
)

// Events appends a worker's changes in the transaction on the context; the
// platform outbox is one.
type Events interface {
	Append(ctx context.Context, ev outbox.Event) (outbox.Event, error)
}

// tell appends that change made w what it is, in the change's transaction. A
// public worker belongs to no account, and so has no event.
func (s *Service) tell(ctx context.Context, change workersapi.WorkerChange, w Worker) error {
	if s.events == nil || w.Public {
		return nil
	}
	p, err := s.store.Get(ctx, w.Account, w.Pool, false)
	switch {
	case errors.Is(err, pool.ErrNotFound):
		return nil
	case err != nil:
		return err //nolint:wrapcheck // the store names the read
	}
	document, err := json.Marshal(workersapi.WorkerUpdated{
		Change:     change,
		Worker:     workersapi.UpdatedWorker{ID: w.ID, Status: string(w.Status()), Busy: w.Busy, Drained: w.Drained},
		WorkerPool: workersapi.UpdatedWorkerPool{ID: w.Pool},
	})
	if err != nil {
		return fmt.Errorf("workers: encode worker %s's change: %w", w.ID, err)
	}
	now := s.now()
	_, err = s.events.Append(ctx, outbox.Event{
		Account: w.Account.ULID, Kind: workersapi.WorkerUpdatedKind, SchemaVersion: workersapi.WorkerUpdatedVersion,
		Space: p.Space.String(), Subject: outbox.Subject{Kind: "worker", ID: w.ID.String()},
		// A worker has no version, and its row's lock keeps its changes
		// apart.
		Sequence: now.UnixNano(), OccurredAt: now, Document: document,
	})
	return err //nolint:wrapcheck // the outbox names the append
}

// offline marks the workers last seen before before offline, a batch in each
// transaction, and answers how many it marked.
func (s *Service) offline(ctx context.Context, before time.Time) (int, error) {
	marked := 0
	for range ReapBatch {
		var n int
		err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
			workers, err := s.store.MarkOffline(ctx, before, ReapBatch)
			if err != nil {
				return err //nolint:wrapcheck // the store names the write
			}
			for _, w := range workers {
				if err := s.tell(ctx, workersapi.WorkerOffline, w); err != nil {
					return err
				}
			}
			n = len(workers)
			return nil
		})
		marked += n
		if err != nil || n < ReapBatch {
			return marked, err //nolint:wrapcheck // the store's or the outbox's
		}
	}
	return marked, nil
}
