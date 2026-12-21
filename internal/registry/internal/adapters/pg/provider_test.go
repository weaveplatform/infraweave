package pg_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// providerOf is acct's provider typ in space.
func providerOf(acct kernel.AccountID, typ string, space kernel.ULID) port.Provider {
	now := time.Now()
	return port.Provider{
		Account: acct, Type: typ, Space: space, Labels: []string{}, Version: 1,
		CreatedAt: now, UpdatedAt: now,
	}
}

// TestAccProviderStore stores one type once per account under
// concurrent writers, holds a provider's space against its deletion and
// purges an account's providers alone.
func TestAccProviderStore(t *testing.T) {
	ctx := t.Context()
	db, err := pgxpool.New(ctx, sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	s := pg.New(db, nil)
	acct, other := kernel.NewAccountID(), kernel.NewAccountID()
	space := kernel.NewULID()

	errs := concurrently(10, func(int) error {
		return s.CreateProvider(ctx, providerOf(acct, "widgets", space))
	})
	stored, taken := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			stored++
		case errors.Is(err, port.ErrExists):
			taken++
		default:
			t.Errorf("CreateProvider = %v, want nil or port.ErrExists", err)
		}
	}
	if stored != 1 || taken != 9 {
		t.Errorf("ten creates of one type stored %d and refused %d, want 1 and 9", stored, taken)
	}
	if err := s.CreateProvider(ctx, providerOf(other, "widgets", kernel.NewULID())); err != nil {
		t.Errorf("another account's CreateProvider(widgets) = %v", err)
	}

	if in, err := s.InSpace(ctx, acct, space); err != nil || !in {
		t.Errorf("InSpace(the provider's space) = %v, %v, want true: the space guard refuses its deletion", in, err)
	}
	if in, err := s.InSpace(ctx, acct, kernel.NewULID()); err != nil || in {
		t.Errorf("InSpace(an empty space) = %v, %v, want false", in, err)
	}

	for done := false; !done; {
		if done, err = s.PurgeProviders(ctx, acct, 1); err != nil {
			t.Fatal(err)
		}
	}
	if ps, err := s.ListProviders(ctx, acct); err != nil || len(ps) != 0 {
		t.Errorf("after the purge the account lists %d providers, %v", len(ps), err)
	}
	if ps, err := s.ListProviders(ctx, other); err != nil || len(ps) != 1 {
		t.Errorf("after the purge the other account lists %d providers, %v, want 1", len(ps), err)
	}
}
