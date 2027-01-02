package postgres_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/registry/core/port"
)

// targets are the targets of shares, each a space's or an account's ID,
// sorted.
func targets(shares []port.ModuleShare) []string {
	out := make([]string, 0, len(shares))
	for _, s := range shares {
		if !s.TargetSpace.IsZero() {
			out = append(out, "space:"+s.TargetSpace.String())
		} else {
			out = append(out, "account:"+s.TargetAccount.String())
		}
	}
	slices.Sort(out)
	return out
}

// TestAccModuleSharesStore checks the share set as PostgreSQL keeps it:
// two replacements of one module's set committed concurrently leave
// exactly one of the two sets, the later one, since the first holds the
// module's row until it commits; an account-side replacement keeps the
// space side; a consumer's listing reads the shares to its account and to
// its own spaces; the space guard sees a share's space; the purge of a
// deleted account deletes the shares to it alone; and a module that is
// not there is not found.
func TestAccModuleSharesStore(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	s := postgres.New(f.db, keys{})
	t1, t2 := kernel.NewULID(), kernel.NewULID()
	other, third := kernel.NewAccountID(), kernel.NewAccountID()
	space := func(id kernel.ULID) port.ModuleShare {
		return port.ModuleShare{Account: f.acct, ID: kernel.NewULID(), Module: f.module, TargetSpace: id, CreatedAt: time.Now()}
	}
	account := func(id kernel.AccountID) port.ModuleShare {
		return port.ModuleShare{Account: f.acct, ID: kernel.NewULID(), Module: f.module, TargetAccount: id, CreatedAt: time.Now()}
	}

	holding, release := make(chan struct{}), make(chan struct{})
	var first, second error
	var wg sync.WaitGroup
	wg.Go(func() {
		first = tx.Do(ctx, f.db, tx.Options{NoRetry: true}, func(ctx context.Context) error {
			err := s.ReplaceShares(ctx, f.acct, f.module, []port.ModuleShare{space(t1)})
			close(holding)
			<-release
			return err
		})
	})
	<-holding
	wg.Go(func() {
		second = tx.Do(ctx, f.db, tx.Options{NoRetry: true}, func(ctx context.Context) error {
			return s.ReplaceShares(ctx, f.acct, f.module, []port.ModuleShare{space(t2), account(other)})
		})
	})
	waitForLock(ctx, t, f.db)
	close(release)
	wg.Wait()
	if first != nil || second != nil {
		t.Fatalf("the replacements = %v, %v", first, second)
	}
	got, err := s.ModuleShares(ctx, f.acct, f.module)
	if want := targets([]port.ModuleShare{space(t2), account(other)}); err != nil || !slices.Equal(targets(got), want) {
		t.Errorf("after two concurrent replacements: %v, %v; want %v", targets(got), err, want)
	}

	if err := s.ReplaceAccountShares(ctx, f.acct, f.module, []port.ModuleShare{account(third)}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ModuleShares(ctx, f.acct, f.module)
	if want := targets([]port.ModuleShare{space(t2), account(third)}); !slices.Equal(targets(got), want) {
		t.Errorf("after an account-side replacement: %v; want %v", targets(got), want)
	}

	if in, err := s.SharedToSpace(ctx, f.acct, t2); err != nil || !in {
		t.Errorf("SharedToSpace(the share's space) = %t, %v", in, err)
	}
	if in, err := s.SharedToSpace(ctx, f.acct, t1); err != nil || in {
		t.Errorf("SharedToSpace(a replaced space) = %t, %v", in, err)
	}

	listed, err := s.SharedWith(ctx, third)
	if err != nil || len(listed) != 1 || listed[0].Share.TargetAccount != third ||
		listed[0].Module.ID != f.module || listed[0].Module.Slug != "terraform-aws-vpc" {
		t.Errorf("SharedWith(the target account) = %+v, %v", listed, err)
	}
	listed, err = s.SharedWith(ctx, f.acct)
	if err != nil || len(listed) != 1 || listed[0].Share.TargetSpace != t2 {
		t.Errorf("SharedWith(the owner) = %+v, %v; want its space share alone", listed, err)
	}
	if listed, err := s.SharedWith(ctx, other); err != nil || len(listed) != 0 {
		t.Errorf("SharedWith(a replaced account) = %+v, %v", listed, err)
	}

	for {
		done, err := s.PurgeSharesTo(ctx, third, 1)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
	}
	got, _ = s.ModuleShares(ctx, f.acct, f.module)
	if want := targets([]port.ModuleShare{space(t2)}); !slices.Equal(targets(got), want) {
		t.Errorf("after the target account's purge: %v; want %v", targets(got), want)
	}

	if err := s.ReplaceShares(ctx, f.acct, kernel.NewULID(), nil); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("ReplaceShares(no module) = %v, want port.ErrNotFound", err)
	}
	if err := s.ReplaceShares(ctx, f.acct, f.module, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ModuleShares(ctx, f.acct, f.module); err != nil || len(got) != 0 {
		t.Errorf("after an empty replacement: %v, %v", got, err)
	}
}

// waitForLock returns once a session of db waits on a lock.
func waitForLock(ctx context.Context, t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	for ctx.Err() == nil {
		var n int
		if err := db.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
	}
	t.Fatal("no session waited on a lock")
}

// TestUnitSharesUnavailable calls every share read and write while
// PostgreSQL cannot be reached: each answers kernel.ErrUnavailable.
func TestUnitSharesUnavailable(t *testing.T) {
	t.Parallel()
	s := postgres.New(unreachable(t), keys{})
	acct, id := kernel.NewAccountID(), kernel.NewULID()
	share := []port.ModuleShare{{Account: acct, ID: id, Module: id, TargetSpace: id}}
	for name, call := range map[string]func(ctx context.Context) error{
		"ReplaceShares":        func(ctx context.Context) error { return s.ReplaceShares(ctx, acct, id, share) },
		"ReplaceAccountShares": func(ctx context.Context) error { return s.ReplaceAccountShares(ctx, acct, id, share) },
		"ModuleShares": func(ctx context.Context) error {
			_, err := s.ModuleShares(ctx, acct, id)
			return err
		},
		"SharedWith": func(ctx context.Context) error {
			_, err := s.SharedWith(ctx, acct)
			return err
		},
		"SharedToSpace": func(ctx context.Context) error {
			_, err := s.SharedToSpace(ctx, acct, id)
			return err
		},
		"PurgeSharesTo": func(ctx context.Context) error {
			_, err := s.PurgeSharesTo(ctx, acct, 1)
			return err
		},
	} {
		if err := call(t.Context()); !errors.Is(err, kernel.ErrUnavailable) {
			t.Errorf("%s = %v, want kernel.ErrUnavailable", name, err)
		}
	}
}
