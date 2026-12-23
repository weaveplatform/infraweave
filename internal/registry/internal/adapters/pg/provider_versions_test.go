package pg_test

import (
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// publishing is acct's provider widgets and the key that signs its
// versions, written to s.
func publishing(t *testing.T, s *pg.Store, acct kernel.AccountID) kernel.ULID {
	t.Helper()
	if err := s.CreateProvider(t.Context(), providerOf(acct, "widgets", kernel.NewULID())); err != nil {
		t.Fatal(err)
	}
	key := kernel.NewULID()
	now := time.Now()
	if err := s.CreateKey(t.Context(), port.GPGKey{
		Account: acct, ID: key, KeyID: "B50361E549F7E95C", Name: "release", Armor: "armour",
		Version: 1, CreatedBy: "admin", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return key
}

// draftOf is a draft number of acct's provider widgets signed by key.
func draftOf(acct kernel.AccountID, key kernel.ULID, number string) port.ProviderVersion {
	id, now := kernel.NewULID(), time.Now()
	file := func(name string) port.Upload {
		return port.Upload{Key: acct.String() + "/" + id.String() + "/" + name, SHA256: "00", Size: 1}
	}
	return port.ProviderVersion{
		Account: acct, ID: id, Provider: "widgets", Number: number, Status: "DRAFT", Key: key,
		Sums: file("sums"), Signature: file("sig"), Version: 1, CreatedAt: now, UpdatedAt: now,
	}
}

// TestAccProviderVersionStore stores a number once per provider and a
// platform once per version under concurrent writers, and purges an
// account's versions and platforms alone, answering their uploads' keys.
//
// ref: decision 0014 § "Provider versions", § "Storage"
func TestAccProviderVersionStore(t *testing.T) {
	ctx := t.Context()
	db, err := pgxpool.New(ctx, sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	s := pg.New(db, nil)
	acct, other := kernel.NewAccountID(), kernel.NewAccountID()
	key, otherKey := publishing(t, s, acct), publishing(t, s, other)

	stored, taken, others := tally(concurrently(10, func(int) error {
		return s.CreateProviderVersion(ctx, draftOf(acct, key, "1.2.0"))
	}), port.ErrExists)
	if stored != 1 || taken != 9 || len(others) != 0 {
		t.Errorf("ten creates of one number stored %d and refused %d, others %v; want 1 and 9", stored, taken, others)
	}
	versions, err := s.ProviderVersionsOf(ctx, acct, "widgets")
	if err != nil || len(versions) != 1 {
		t.Fatalf("ProviderVersionsOf = %v, %v; want one version", versions, err)
	}
	v := versions[0]
	put, _, others := tally(concurrently(2, func(i int) error {
		return s.PutPlatform(ctx, port.ProviderPlatform{
			Account: acct, Version: v.ID, OS: "linux", Arch: "amd64",
			Archive:      port.Upload{Key: v.Sums.Key + "-archive", SHA256: "00", Size: int64(i + 1)},
			BinarySHA256: "00", CreatedAt: time.Now(),
		})
	}), nil)
	if put != 2 || len(others) != 0 {
		t.Errorf("two registrations of one platform answered %d nil and %v", put, others)
	}
	if platforms, err := s.Platforms(ctx, acct, v.ID); err != nil || len(platforms) != 1 {
		t.Errorf("Platforms = %v, %v; want one platform", platforms, err)
	}
	kept := draftOf(other, otherKey, "1.2.0")
	if err := s.CreateProviderVersion(ctx, kept); err != nil {
		t.Errorf("another account's version 1.2.0 = %v", err)
	}

	keys, done, err := s.PurgeProviderVersions(ctx, acct, 500)
	slices.Sort(keys)
	want := []string{v.Sums.Key, v.Sums.Key + "-archive", v.Signature.Key}
	slices.Sort(want)
	if err != nil || done || !slices.Equal(keys, want) {
		t.Errorf("PurgeProviderVersions = %v, %t, %v; want %v", keys, done, err, want)
	}
	if keys, done, err := s.PurgeProviderVersions(ctx, acct, 500); err != nil || !done || len(keys) != 0 {
		t.Errorf("a second PurgeProviderVersions = %v, %t, %v; want done", keys, done, err)
	}
	if left, err := s.ProviderVersionsOf(ctx, acct, "widgets"); err != nil || len(left) != 0 {
		t.Errorf("the purged account keeps %v, %v", left, err)
	}
	if left, err := s.ProviderVersionsOf(ctx, other, "widgets"); err != nil || len(left) != 1 {
		t.Errorf("another account keeps %v, %v; want its version", left, err)
	}
}
