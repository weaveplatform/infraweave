package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/registry/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/registry/core/port"
)

// keyOf is a key of acct with the long key ID keyID and the name name.
func keyOf(acct kernel.AccountID, keyID, name string) port.GPGKey {
	now := time.Now()
	return port.GPGKey{
		Account: acct, ID: kernel.NewULID(), KeyID: keyID, Name: name, Armor: "armour of " + keyID,
		Version: 1, CreatedBy: "admin", CreatedAt: now, UpdatedAt: now,
	}
}

// concurrently runs n creates at once and answers their errors.
func concurrently(n int, create func(i int) error) []error {
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Go(func() {
			<-start
			errs[i] = create(i)
		})
	}
	close(start)
	wg.Wait()
	return errs
}

// tally counts the nil errors of errs and those that are want.
func tally(errs []error, want error) (ok, refused int, other []error) {
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, want):
			refused++
		default:
			other = append(other, err)
		}
	}
	return ok, refused, other
}

func keyStore(t *testing.T) (*postgres.Store, *pgxpool.Pool) {
	t.Helper()
	db, err := pgxpool.New(t.Context(), sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return postgres.New(db, keys{}), db
}

func listed(t *testing.T, s *postgres.Store, acct kernel.AccountID) []string {
	t.Helper()
	ks, err := s.Keys(t.Context(), acct, port.KeyPosition{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(ks))
	for _, k := range ks {
		ids = append(ids, k.KeyID)
	}
	return ids
}

// TestAccGPGKeyStore keeps one key ID and one name once per account under
// concurrent writers, lists an account's keys alone and purges them with
// the account.
func TestAccGPGKeyStore(t *testing.T) {
	s, _ := keyStore(t)
	ctx := t.Context()
	one, two := kernel.NewAccountID(), kernel.NewAccountID()

	t.Run("one key ID", func(t *testing.T) {
		errs := concurrently(10, func(i int) error {
			return s.CreateKey(context.WithoutCancel(ctx), keyOf(one, "B50361E549F7E95C", fmt.Sprintf("name-%d", i)))
		})
		if ok, refused, other := tally(errs, port.ErrKeyInUse); ok != 1 || refused != 9 || other != nil {
			t.Errorf("%d stored, %d ErrKeyInUse, others %v; want 1 and 9", ok, refused, other)
		}
	})
	t.Run("one name", func(t *testing.T) {
		errs := concurrently(10, func(i int) error {
			return s.CreateKey(context.WithoutCancel(ctx), keyOf(one, fmt.Sprintf("%016X", i), "release"))
		})
		if ok, refused, other := tally(errs, port.ErrNameInUse); ok != 1 || refused != 9 || other != nil {
			t.Errorf("%d stored, %d ErrNameInUse, others %v; want 1 and 9", ok, refused, other)
		}
	})
	if err := s.CreateKey(ctx, keyOf(two, "541EC2D1D961DF30", "release")); err != nil {
		t.Fatalf("another account's key: %v", err)
	}
	// A key is unique per account: another account registers a key the
	// first holds (the fallback the maintainer applied, 2026-12-21).
	if err := s.CreateKey(ctx, keyOf(two, "B50361E549F7E95C", "shared")); err != nil {
		t.Errorf("another account registering account one's key = %v, want it stored", err)
	}
	if got := listed(t, s, one); len(got) != 2 || got[0] == "541EC2D1D961DF30" || got[1] == "541EC2D1D961DF30" {
		t.Errorf("account one lists %q, want its own two keys", got)
	}

	for {
		done, err := s.PurgeKeys(ctx, one, 1)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
	}
	if got := listed(t, s, one); len(got) != 0 {
		t.Errorf("the purged account lists %q", got)
	}
	if got := listed(t, s, two); len(got) != 2 || !slices.Contains(got, "541EC2D1D961DF30") || !slices.Contains(got, "B50361E549F7E95C") {
		t.Errorf("another account lists %q after the purge, want its two keys", got)
	}
	t.Run("resolve", resolves)
	t.Run("write and page", writesKeys)
}

// writesKeys writes a key over its version and refuses a stale version
// and a key the account lacks, and pages an account's keys newest first
// from a position.
func writesKeys(t *testing.T) {
	s, _ := keyStore(t)
	ctx := t.Context()
	acct := kernel.NewAccountID()
	base := time.Now().Truncate(time.Second)
	for i, id := range []string{"00000000000000A1", "00000000000000A2", "00000000000000A3"} {
		k := keyOf(acct, id, id)
		k.CreatedAt = base.Add(time.Duration(i) * time.Second)
		if err := s.CreateKey(ctx, k); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Key(ctx, acct, "00000000000000FF", port.NoLock); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("Key(unknown) = %v, want port.ErrNotFound", err)
	}
	k, err := s.Key(ctx, acct, "00000000000000A2", port.Update)
	if err != nil {
		t.Fatal(err)
	}
	by := "admin"
	k.Description, k.RevokedBy, k.RevokedAt, k.Version = new("described"), &by, &base, 2
	if err := s.WriteKey(ctx, k, 1); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Key(ctx, acct, "00000000000000A2", port.NoLock); err != nil || *got.Description != "described" ||
		*got.RevokedBy != "admin" || got.Version != 2 {
		t.Errorf("after the write = %+v, %v", got, err)
	}
	if err := s.WriteKey(ctx, k, 1); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("WriteKey over version 1 = %v, want kernel.ErrStale", err)
	}

	first, err := s.Keys(ctx, acct, port.KeyPosition{}, 2)
	if err != nil || len(first) != 2 || first[0].KeyID != "00000000000000A3" || first[1].KeyID != "00000000000000A2" {
		t.Fatalf("first page = %v, %v", first, err)
	}
	rest, err := s.Keys(ctx, acct, port.KeyPosition{CreatedAt: first[1].CreatedAt, ID: first[1].ID}, 2)
	if err != nil || len(rest) != 1 || rest[0].KeyID != "00000000000000A1" {
		t.Errorf("after the first page = %v, %v", rest, err)
	}
}

// resolves finds a signing key by its ID in either case
// or by a signing subkey's ID, revoked or not, in its own account alone.
// The IDs are GnuPG's listing of the fixtures in core/gpg/testdata:
// subkey-signs.asc's pub line, its signing and its encryption sub lines.
func resolves(t *testing.T) {
	s, _ := keyStore(t)
	ctx := t.Context()
	one, two := kernel.NewAccountID(), kernel.NewAccountID()
	signing := keyOf(one, "B50361E549F7E95C", "release")
	signing.SigningSubkeyIDs = []string{"DA6C33A10C7B8D0F"}
	if err := s.CreateKey(ctx, signing); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateKey(ctx, keyOf(two, "541EC2D1D961DF30", "release")); err != nil {
		t.Fatal(err)
	}
	finds := func(t *testing.T, revoked bool) {
		t.Helper()
		for _, id := range []string{"b50361e549f7e95c", "B50361E549F7E95C", "da6c33a10c7b8d0f", "DA6C33A10C7B8D0F"} {
			k, err := s.Resolve(ctx, one, id)
			if err != nil || k.KeyID != "B50361E549F7E95C" {
				t.Errorf("Resolve(%s) = %q, %v; want B50361E549F7E95C", id, k.KeyID, err)
			}
			if (k.RevokedAt != nil) != revoked || (k.RevokedBy != nil) != revoked {
				t.Errorf("Resolve(%s) revoked at %v by %v, want revoked %v", id, k.RevokedAt, k.RevokedBy, revoked)
			}
		}
		for _, id := range []string{"4C25549368C89CE2", "541EC2D1D961DF30"} {
			if _, err := s.Resolve(ctx, one, id); !errors.Is(err, port.ErrNotFound) {
				t.Errorf("Resolve(%s) = %v, want port.ErrNotFound", id, err)
			}
		}
	}
	finds(t, false)
	k, err := s.Key(ctx, one, "B50361E549F7E95C", port.NoLock)
	if err != nil {
		t.Fatal(err)
	}
	at, by := time.Now(), "admin"
	k.RevokedAt, k.RevokedBy, k.Version = &at, &by, k.Version+1
	if err := s.WriteKey(ctx, k, k.Version-1); err != nil {
		t.Fatal(err)
	}
	finds(t, true)
}
