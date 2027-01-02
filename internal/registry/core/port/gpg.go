package port

import (
	"context"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

var (
	// ErrKeyInUse reports a key whose long key ID the account has
	// registered, revoked or not.
	ErrKeyInUse = errors.New("registry: the GPG key is registered")
	// ErrNameInUse reports a name another key of the account holds.
	ErrNameInUse = errors.New("registry: another GPG key has the name")
)

// GPGKey is a public GPG key as the store keeps it. KeyID is its primary
// key's long key ID, 16 upper-case hexadecimal characters, which names
// it in the API; Armor is the armour as registered; the pointers are
// unset until the key is described or revoked.
type GPGKey struct {
	Account          kernel.AccountID
	ID               kernel.ULID
	KeyID            string
	Name             string
	Description      *string
	Armor            string
	SigningSubkeyIDs []string
	Version          int64
	CreatedBy        string
	CreatedAt        time.Time
	UpdatedAt        time.Time
	RevokedBy        *string
	RevokedAt        *time.Time
}

// KeyPosition is where a page of GPG keys starts: after the key created
// at CreatedAt with the ID ID, newest first. The zero position starts at
// the newest key.
type KeyPosition struct {
	CreatedAt time.Time
	ID        kernel.ULID
}

// GPGKeys is what the GPG key service needs of the registry's storage.
// Every method joins the transaction its context carries.
type GPGKeys interface {
	// CreateKey writes a new key; ErrKeyInUse or ErrNameInUse when the
	// account holds its key ID or its name.
	CreateKey(ctx context.Context, k GPGKey) error
	// PurgeKeys deletes up to batch of the deleted account acct's keys;
	// done when none was left.
	PurgeKeys(ctx context.Context, acct kernel.AccountID, batch int) (done bool, err error)
	// Key reads acct's key keyID, its long key ID in upper case, locked
	// FOR UPDATE when lock is Update; ErrNotFound when acct lacks it.
	Key(ctx context.Context, acct kernel.AccountID, keyID string, lock Lock) (GPGKey, error)
	// Resolve reads acct's key whose long key ID, or one of whose signing
	// subkeys' IDs, is keyID in either case, revoked or not; ErrNotFound
	// when acct has none.
	Resolve(ctx context.Context, acct kernel.AccountID, keyID string) (GPGKey, error)
	// WriteKey writes k's description, revocation, version and
	// updated_at over its row when the row's version is still prior;
	// kernel.ErrStale when another write raised it first.
	WriteKey(ctx context.Context, k GPGKey, prior int64) error
	// Keys lists up to limit of acct's keys after from, newest first.
	Keys(ctx context.Context, acct kernel.AccountID, from KeyPosition, limit int) ([]GPGKey, error)
}
