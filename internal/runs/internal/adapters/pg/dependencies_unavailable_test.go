package pg_test

import (
	"context"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// TestAccDependencyStoreUnavailable fails each chain read and write
// while PostgreSQL is unreachable.
func TestAccDependencyStoreUnavailable(t *testing.T) {
	db := pool(t)
	store := pg.New(db, nil)
	db.Close()
	ctx := context.Background()
	acct, id := kernel.NewAccountID(), kernel.NewULID()
	run := lifecycle.Run{Account: acct, ID: id, TriggeredBy: "dependencies/network"}
	for name, call := range map[string]func() error{
		"Link": func() error { return store.Link(ctx, acct, id, id, []kernel.ULID{kernel.NewULID()}) },
		"Upstreams": func() error {
			_, err := store.Upstreams(ctx, acct, []kernel.ULID{id})
			return err
		},
		"LastFinished": func() error {
			_, _, err := store.LastFinished(ctx, acct, id, time.Now())
			return err
		},
		"TriggerChain": func() error {
			_, err := store.TriggerChain(ctx, run)
			return err
		},
	} {
		if err := call(); err == nil {
			t.Errorf("%s succeeded on a closed pool", name)
		}
	}
}
