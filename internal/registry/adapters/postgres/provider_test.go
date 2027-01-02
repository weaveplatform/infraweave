package postgres_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/registry/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/registry/core/port"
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
	s := postgres.New(db, nil)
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

	t.Run("write", func(t *testing.T) { writes(t, s, acct, space) })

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

// TestUnitProviderHeld declares a provider's account and space as held
// columns, which internal/app counts for orphans.
func TestUnitProviderHeld(t *testing.T) {
	var got []string
	for _, h := range postgres.Held() {
		if h.Table == "terraform_providers" {
			got = append(got, h.Entity+" "+strings.Join(h.Columns, ","))
		}
	}
	if want := []string{"account account_id", "space account_id,space_id"}; !slices.Equal(got, want) {
		t.Errorf("Held for terraform_providers = %q, want %q", got, want)
	}
}

// writes reads acct's provider gadgets locked, writes it over its
// version, refuses a write and a delete over a stale version, and
// deletes it, after which neither a read nor a delete finds it.
func writes(t *testing.T, s *postgres.Store, acct kernel.AccountID, space kernel.ULID) {
	ctx := t.Context()
	if _, err := s.Provider(ctx, acct, "nosuch", port.NoLock); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("Provider(nosuch) = %v, want port.ErrNotFound", err)
	}
	if err := s.CreateProvider(ctx, providerOf(acct, "gadgets", space)); err != nil {
		t.Fatal(err)
	}
	p, err := s.Provider(ctx, acct, "gadgets", port.Update)
	if err != nil || p.Type != "gadgets" || p.Space != space || p.Version != 1 {
		t.Fatalf("Provider(gadgets) = %+v, %v", p, err)
	}
	moved := kernel.NewULID()
	p.Space, p.Description, p.Labels, p.Public, p.Version = moved, new("New"), []string{"a", "z"}, true, 2
	if err := s.WriteProvider(ctx, p, 1); err != nil {
		t.Fatal(err)
	}
	got, err := s.Provider(ctx, acct, "gadgets", port.NoLock)
	if err != nil || got.Space != moved || *got.Description != "New" || len(got.Labels) != 2 || !got.Public || got.Version != 2 {
		t.Errorf("after the write = %+v, %v", got, err)
	}
	if err := s.WriteProvider(ctx, p, 1); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("WriteProvider over version 1 = %v, want kernel.ErrStale", err)
	}
	if err := s.DeleteProvider(ctx, acct, "gadgets", 1); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("DeleteProvider over version 1 = %v, want kernel.ErrStale", err)
	}
	if err := s.DeleteProvider(ctx, acct, "gadgets", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Provider(ctx, acct, "gadgets", port.NoLock); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("Provider after the delete = %v, want port.ErrNotFound", err)
	}
	if err := s.DeleteProvider(ctx, acct, "gadgets", 2); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a second DeleteProvider = %v, want kernel.ErrStale", err)
	}
}
