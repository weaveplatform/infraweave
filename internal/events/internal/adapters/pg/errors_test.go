package pg_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// Constraint failures roll back the caller, while an unavailable store
// cannot report successful cleanup or a harmless duplicate.
func TestAccDeliveryStoreFailures(t *testing.T) {
	f := open(t)
	err := tx.Do(t.Context(), f.pool, tx.Options{}, func(ctx context.Context) error {
		_, err := f.store.Insert(ctx, port.Delivery{Key: port.Key{Account: f.event.Account, EventID: f.event.ID, Sink: "commit_checks"}, CreatedAt: time.Now()})
		return err
	})
	pgerr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok || pgerr.Code != "23514" || errors.Is(err, kernel.ErrUnavailable) {
		t.Fatalf("constraint failure = %v", err)
	}
	if n := f.count(t, "SELECT count(*) FROM event_deliveries"); n != 0 {
		t.Fatalf("refused insert left %d rows", n)
	}
	f.pool.Close()
	if _, err := f.store.Prune(t.Context(), time.Now(), 1); err == nil {
		t.Fatal("prune succeeded with no database")
	}
	if _, err := f.store.Purge(t.Context(), f.event.Account, 1); err == nil {
		t.Fatal("purge succeeded with no database")
	}
	if _, err := f.store.PruneInbox(t.Context(), time.Now(), 1); err == nil {
		t.Error("the inbox's prune succeeded with no database")
	}
	if _, err := f.store.PruneTrail(t.Context(), time.Now(), 1); err == nil {
		t.Error("the audit trail's prune succeeded with no database")
	}
	if _, err := f.store.SearchTrail(t.Context(), kernel.NewAccountID(), search.Input{}); err == nil {
		t.Error("an audit trail was searched with no database")
	}
	if _, err := f.store.SuggestTrail(t.Context(), kernel.NewAccountID(), search.SuggestionsInput{}); err == nil {
		t.Error("an audit trail made suggestions with no database")
	}
	if _, err := f.store.CountOpen(t.Context(), kernel.NewAccountID()); err == nil {
		t.Error("an inbox was counted with no database")
	}
	if _, err := f.store.CountOf(t.Context(), kernel.NewAccountID(), []kernel.ULID{kernel.NewULID()}); err == nil {
		t.Error("an entity's entries were counted with no database")
	}
	if _, err := f.store.SearchInbox(t.Context(), kernel.NewAccountID(), search.Input{}); err == nil {
		t.Error("an inbox was searched with no database")
	}
	if _, err := f.store.SuggestInbox(t.Context(), kernel.NewAccountID(), search.SuggestionsInput{}); err == nil {
		t.Error("an inbox made suggestions with no database")
	}
}
