package postgres_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/registry/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/registry/core/port"
)

// publishing is acct's provider widgets and the key that signs its
// versions, written to s.
func publishing(t *testing.T, s *postgres.Store, acct kernel.AccountID) kernel.ULID {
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
	s := postgres.New(db, nil)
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
	later := draftOf(acct, key, "1.3.0")
	if err := s.CreateProviderVersion(ctx, later); err != nil {
		t.Fatal(err)
	}
	for _, pl := range [][2]string{{"linux", "arm64"}, {"linux", "amd64"}, {"darwin", "arm64"}} {
		if err := s.PutPlatform(ctx, port.ProviderPlatform{
			Account: acct, Version: later.ID, OS: pl[0], Arch: pl[1], Archive: port.Upload{Key: "x", SHA256: "00", Size: 1},
			BinarySHA256: "00", CreatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	byVersion, err := s.PlatformsOf(ctx, acct, "widgets")
	if err != nil {
		t.Fatal(err)
	}
	built := map[string][]string{}
	for id, list := range byVersion {
		for _, p := range list {
			built[id.String()] = append(built[id.String()], p.OS+"/"+p.Arch)
		}
	}
	if want := map[string][]string{
		v.ID.String(): {"linux/amd64"}, later.ID.String(): {"darwin/arm64", "linux/amd64", "linux/arm64"},
	}; !reflect.DeepEqual(built, want) {
		t.Errorf("PlatformsOf = %v, want %v", built, want)
	}
	if err := s.DeleteProviderVersion(ctx, acct, later.ID, 1); err != nil {
		t.Fatal(err)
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

// TestUnitProviderVersionsUnavailable calls every provider version read
// and write while PostgreSQL cannot be reached: each answers
// kernel.ErrUnavailable, not a missing version.
func TestUnitProviderVersionsUnavailable(t *testing.T) {
	t.Parallel()
	s := postgres.New(unreachable(t), keys{})
	acct, id := kernel.NewAccountID(), kernel.NewULID()
	v := draftOf(acct, id, "1.2.0")
	result := func(_ any, err error) error { return err }
	for name, call := range map[string]func(ctx context.Context) error{
		"CreateProviderVersion": func(ctx context.Context) error { return s.CreateProviderVersion(ctx, v) },
		"ProviderVersion":       func(ctx context.Context) error { return result(s.ProviderVersion(ctx, acct, id, port.Update)) },
		"ProviderVersionByNumber": func(ctx context.Context) error {
			return result(s.ProviderVersionByNumber(ctx, acct, "widgets", "1.2.0"))
		},
		"ProviderVersionsOf":    func(ctx context.Context) error { return result(s.ProviderVersionsOf(ctx, acct, "widgets")) },
		"WriteProviderVersion":  func(ctx context.Context) error { return s.WriteProviderVersion(ctx, v, 1) },
		"DeleteProviderVersion": func(ctx context.Context) error { return s.DeleteProviderVersion(ctx, acct, id, 1) },
		"ReplaceDocs":           func(ctx context.Context) error { return result(s.ReplaceDocs(ctx, acct, id, nil)) },
		"Docs":                  func(ctx context.Context) error { return result(s.Docs(ctx, acct, id)) },
		"Doc":                   func(ctx context.Context) error { return result(s.Doc(ctx, acct, id, "index.md")) },
		"Platforms":             func(ctx context.Context) error { return result(s.Platforms(ctx, acct, id)) },
		"PlatformsOf":           func(ctx context.Context) error { return result(s.PlatformsOf(ctx, acct, "widgets")) },
		"PutPlatform": func(ctx context.Context) error {
			return s.PutPlatform(ctx, port.ProviderPlatform{Account: acct, Version: id, OS: "linux", Arch: "amd64"})
		},
		"PurgeProviderVersions": func(ctx context.Context) error {
			_, _, err := s.PurgeProviderVersions(ctx, acct, 1)
			return err
		},
	} {
		if err := call(t.Context()); !errors.Is(err, kernel.ErrUnavailable) {
			t.Errorf("%s = %v, want kernel.ErrUnavailable", name, err)
		}
	}
}
