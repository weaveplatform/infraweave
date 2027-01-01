package gpg_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/gpg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// keys is a store of GPG keys in memory, keyed by long key ID, failing
// every call with fail when it is set.
type keys struct {
	rows map[string]port.GPGKey
	fail error
}

func (k *keys) CreateKey(_ context.Context, key port.GPGKey) error {
	if k.fail != nil {
		return k.fail
	}
	k.rows[key.KeyID] = key
	return nil
}

func (k *keys) PurgeKeys(_ context.Context, acct kernel.AccountID, batch int) (bool, error) {
	if k.fail != nil {
		return false, k.fail
	}
	n := 0
	for id, key := range k.rows {
		if key.Account == acct && n < batch {
			delete(k.rows, id)
			n++
		}
	}
	return n == 0, nil
}

func (k *keys) Key(_ context.Context, acct kernel.AccountID, keyID string, _ port.Lock) (port.GPGKey, error) {
	if k.fail != nil {
		return port.GPGKey{}, k.fail
	}
	key, ok := k.rows[keyID]
	if !ok || key.Account != acct {
		return port.GPGKey{}, port.ErrNotFound
	}
	return key, nil
}

func (k *keys) Resolve(_ context.Context, acct kernel.AccountID, keyID string) (port.GPGKey, error) {
	if k.fail != nil {
		return port.GPGKey{}, k.fail
	}
	for _, key := range k.rows {
		up := strings.ToUpper(keyID)
		if key.Account == acct && (key.KeyID == up || slices.Contains(key.SigningSubkeyIDs, up)) {
			return key, nil
		}
	}
	return port.GPGKey{}, port.ErrNotFound
}

func (k *keys) WriteKey(_ context.Context, key port.GPGKey, prior int64) error {
	if k.rows[key.KeyID].Version != prior {
		return kernel.ErrStale
	}
	k.rows[key.KeyID] = key
	return nil
}

func (k *keys) Keys(context.Context, kernel.AccountID, port.KeyPosition, int) ([]port.GPGKey, error) {
	return nil, k.fail
}

func service(t *testing.T) (*gpg.Service, *keys, kernel.Principal) {
	t.Helper()
	store := &keys{rows: map[string]port.GPGKey{}}
	clock := time.Unix(1797875740, 0)
	s := gpg.New(store, db{}, func() time.Time { return clock })
	return s, store, kernel.Principal{AccountID: kernel.NewAccountID(), Login: "admin", Source: "okta", Identity: "admin"}
}

// TestUnitGPGKeyService registers a fixture key, finds it by its
// signing subkey, and refuses an empty name, a second revoke and a key
// the account lacks.
func TestUnitGPGKeyService(t *testing.T) {
	ctx := t.Context()
	s, store, p := service(t)
	if _, err := s.Create(ctx, p, gpg.CreateInput{Name: "", Armor: fixture(t, "subkey-signs.asc")}); !errors.As(err, new(*kernel.Invalid)) {
		t.Errorf("Create without a name = %v, want a *kernel.Invalid", err)
	}
	if _, err := s.Create(ctx, p, gpg.CreateInput{Name: "release", Armor: "not a key"}); !errors.Is(err, gpg.ErrNotAKey) {
		t.Errorf("Create of no key = %v, want gpg.ErrNotAKey", err)
	}
	k, err := s.Create(ctx, p, gpg.CreateInput{Name: "release", Armor: fixture(t, "subkey-signs.asc")})
	if err != nil || k.KeyID != "B50361E549F7E95C" || k.CreatedBy != "admin" {
		t.Fatalf("Create = %+v, %v", k, err)
	}
	if got, err := s.Resolve(ctx, p.AccountID, "da6c33a10c7b8d0f"); err != nil || got.KeyID != k.KeyID {
		t.Errorf("Resolve(signing subkey) = %q, %v", got.KeyID, err)
	}
	if _, err := s.Resolve(ctx, p.AccountID, "4C25549368C89CE2"); !errors.As(err, new(*gpg.Missing)) {
		t.Errorf("Resolve(encryption subkey) = %v, want a *gpg.Missing", err)
	}
	if _, err := s.Key(ctx, p.AccountID, "0000000000000000"); !errors.As(err, new(*gpg.Missing)) {
		t.Errorf("Key(unknown) = %v, want a *gpg.Missing", err)
	}
	if got, err := s.Key(ctx, p.AccountID, "b50361e549f7e95c"); err != nil || got.KeyID != k.KeyID {
		t.Errorf("Key(lower case) = %q, %v", got.KeyID, err)
	}
	if err := s.Purge(ctx, kernel.NewAccountID(), 10); err != nil || len(store.rows) != 1 {
		t.Errorf("another account's purge = %v and left %d keys", err, len(store.rows))
	}
	if err := s.Purge(ctx, p.AccountID, 10); err != nil || len(store.rows) != 0 {
		t.Errorf("the account's purge = %v and left %d keys", err, len(store.rows))
	}
}

// TestUnitGPGKeyServiceStoreFails answers the store's error from every
// method.
func TestUnitGPGKeyServiceStoreFails(t *testing.T) {
	ctx := t.Context()
	s, store, p := service(t)
	store.fail = kernel.ErrUnavailable
	if _, err := s.Create(ctx, p, gpg.CreateInput{Name: "release", Armor: fixture(t, "primary-signs.asc")}); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("Create = %v", err)
	}
	if _, err := s.Resolve(ctx, p.AccountID, "541EC2D1D961DF30"); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("Resolve = %v", err)
	}
	if _, err := s.Key(ctx, p.AccountID, "541EC2D1D961DF30"); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("Key = %v", err)
	}
	if err := s.Purge(ctx, p.AccountID, 10); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("Purge = %v", err)
	}
	if _, err := s.List(ctx, p.AccountID, port.KeyPosition{}, 10); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("List = %v", err)
	}
	if _, err := s.Revoke(ctx, p, "541EC2D1D961DF30"); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("Revoke = %v", err)
	}
	if gpg.New(store, db{}, nil) == nil {
		t.Error("New with no clock answered nil")
	}
}

// noTx is a transaction that commits and rolls back nothing, for a store
// that keeps its rows in memory.
type noTx struct{ pgx.Tx }

func (noTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (noTx) Commit(context.Context) error   { return nil }
func (noTx) Rollback(context.Context) error { return nil }

type db struct{}

func (db) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return noTx{}, nil }

// TestUnitGPGKeyDescribeAndRevoke describes a key under its version,
// clears the description with nil, revokes the key once by the caller's
// login, describes it still, and refuses a stale version, a second
// revoke and a key the account lacks.
func TestUnitGPGKeyDescribeAndRevoke(t *testing.T) {
	ctx := t.Context()
	s, _, p := service(t)
	if _, err := s.Create(ctx, p, gpg.CreateInput{Name: "release", Armor: fixture(t, "primary-signs.asc")}); err != nil {
		t.Fatal(err)
	}
	k, err := s.Describe(ctx, p, "541ec2d1d961df30", kernel.ExpectVersions(1), new("signs releases"))
	if err != nil || *k.Description != "signs releases" || k.Version != 2 {
		t.Fatalf("Describe = %+v, %v", k, err)
	}
	if _, err := s.Describe(ctx, p, "541EC2D1D961DF30", kernel.ExpectVersions(1), nil); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("Describe at version 1 = %v, want kernel.ErrStale", err)
	}
	if k, err := s.Describe(ctx, p, "541EC2D1D961DF30", kernel.Expect{}, nil); err != nil || k.Description != nil {
		t.Errorf("Describe(nil) = %+v, %v, want no description", k, err)
	}
	k, err = s.Revoke(ctx, p, "541EC2D1D961DF30")
	if err != nil || k.RevokedBy == nil || *k.RevokedBy != "admin" || k.RevokedAt == nil {
		t.Fatalf("Revoke = %+v, %v", k, err)
	}
	_, err = s.Revoke(ctx, p, "541EC2D1D961DF30")
	if r, ok := errors.AsType[*gpg.Revoked](err); !ok || r.Error() != "key already revoked by admin" {
		t.Errorf("a second Revoke = %v, want key already revoked by admin", err)
	}
	if _, err := s.Describe(ctx, p, "541EC2D1D961DF30", kernel.Expect{}, new("kept")); err != nil {
		t.Errorf("Describe of a revoked key = %v", err)
	}
	_, err = s.Revoke(ctx, p, "0000000000000000")
	if m, ok := errors.AsType[*gpg.Missing](err); !ok || m.Error() != `registry: no GPG key "0000000000000000"` {
		t.Errorf("Revoke of an unknown key = %v, want a *gpg.Missing", err)
	}
}
