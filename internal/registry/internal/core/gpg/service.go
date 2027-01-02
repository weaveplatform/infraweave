package gpg

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// Service is the registry's GPG key logic over its store. The route
// table has decided ACCOUNT_ADMIN before any method runs.
type Service struct {
	store port.GPGKeys
	db    tx.Beginner
	now   func() time.Time
}

// New returns the service over store, beginning a write's transaction on
// db and reading the time from now, time.Now when nil.
func New(store port.GPGKeys, db tx.Beginner, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: store, db: db, now: now}
}

// Missing is a key ID the account has not registered.
type Missing struct{ ID string }

func (m *Missing) Error() string { return fmt.Sprintf("registry: no GPG key %q", m.ID) }

// Key reads acct's key id, spelt in either case.
func (s *Service) Key(ctx context.Context, acct kernel.AccountID, id string) (port.GPGKey, error) {
	k, err := s.store.Key(ctx, acct, strings.ToUpper(id), port.NoLock)
	if errors.Is(err, port.ErrNotFound) {
		return port.GPGKey{}, &Missing{ID: id}
	}
	return k, err //nolint:wrapcheck // the store names the read
}

// Resolve reads acct's key that signs as id: its long key ID or one of
// its signing subkeys' IDs, in either case, revoked or not. A provider
// version's signing key and the protocol's signing_keys are read so.
func (s *Service) Resolve(ctx context.Context, acct kernel.AccountID, id string) (port.GPGKey, error) {
	k, err := s.store.Resolve(ctx, acct, id)
	if errors.Is(err, port.ErrNotFound) {
		return port.GPGKey{}, &Missing{ID: id}
	}
	return k, err //nolint:wrapcheck // the store names the read
}

// Describe sets the description of p's account's key id, spelt in either case,
// to description, nil clearing it, when expect accepts its version. A
// revoked key is described too.
func (s *Service) Describe(ctx context.Context, p kernel.Principal, id string, expect kernel.Expect, description *string) (port.GPGKey, error) {
	return s.write(ctx, p, audit.GPGKeyUpdate, id, expect, func(k *port.GPGKey) error {
		k.Description = description
		return nil
	})
}

// Revoked is a key already revoked, by the login By.
type Revoked struct{ By string }

func (r *Revoked) Error() string { return "key already revoked by " + r.By }

// Revoke revokes p's account's key id, spelt in either case, by p's
// login. A key is revoked once; its row stays, so its key ID is never
// registered again.
func (s *Service) Revoke(ctx context.Context, p kernel.Principal, id string) (port.GPGKey, error) {
	return s.write(ctx, p, audit.GPGKeyRevoke, id, kernel.Expect{}, func(k *port.GPGKey) error {
		if k.RevokedBy != nil {
			return &Revoked{By: *k.RevokedBy}
		}
		at := s.now()
		k.RevokedBy, k.RevokedAt = &p.Login, &at
		return nil
	})
}

// resource is k as an audit entry names it: by the key ID the API gives it.
func resource(k port.GPGKey) kernel.AuditResource {
	return audit.Resource("GPG_KEY", k.ID, k.KeyID, k.Name)
}

// write runs change on p's account's key id in one transaction that holds
// its row, writes the result with a raised version and records action.
func (s *Service) write(ctx context.Context, p kernel.Principal, action, id string, expect kernel.Expect, change func(*port.GPGKey) error) (port.GPGKey, error) {
	keyID := strings.ToUpper(id)
	var k port.GPGKey
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		var err error
		k, err = s.store.Key(ctx, p.AccountID, keyID, port.Update)
		if errors.Is(err, port.ErrNotFound) {
			return &Missing{ID: id}
		}
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if err := expect.Check(k.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		if err := change(&k); err != nil {
			return err
		}
		prior := k.Version
		k.Version++
		k.UpdatedAt = s.now()
		if err := s.store.WriteKey(ctx, k, prior); err != nil {
			return err //nolint:wrapcheck
		}
		return audit.Change(ctx, p, action, resource(k)) //nolint:wrapcheck // the trail names the write
	})
	return k, err //nolint:wrapcheck // each step in the transaction names itself
}

// CreateInput is a key's registration: its name, its description, if
// any, and its ASCII armour.
type CreateInput struct {
	Name        string
	Description *string
	Armor       string
}

// Create registers the public key in.Armor holds in p's account, created
// by p's login.
func (s *Service) Create(ctx context.Context, p kernel.Principal, in CreateInput) (port.GPGKey, error) {
	if in.Name == "" {
		return port.GPGKey{}, &kernel.Invalid{Detail: "The key has no name.", Errors: []kernel.FieldError{{
			Pointer: "/name", Reason: kernel.ReasonRule, Message: "name must not be empty",
		}}}
	}
	key, err := Parse(in.Armor)
	if err != nil {
		return port.GPGKey{}, err
	}
	now := s.now()
	k := port.GPGKey{
		Account: p.AccountID, ID: kernel.NewULID(), KeyID: key.ID, Name: in.Name,
		Description: in.Description, Armor: key.Armor, SigningSubkeyIDs: key.SigningSubkeyIDs,
		Version: 1, CreatedBy: p.Login, CreatedAt: now, UpdatedAt: now,
	}
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		if err := s.store.CreateKey(ctx, k); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return audit.Change(ctx, p, audit.GPGKeyCreate, resource(k)) //nolint:wrapcheck // the trail names the write
	})
	if err != nil {
		return port.GPGKey{}, err //nolint:wrapcheck // each step in the transaction names itself
	}
	return k, nil
}

// Purge deletes the deleted account acct's keys, batch at a time.
func (s *Service) Purge(ctx context.Context, acct kernel.AccountID, batch int) error {
	for {
		done, err := s.store.PurgeKeys(ctx, acct, batch)
		if err != nil || done {
			return err //nolint:wrapcheck // the store names the purge
		}
	}
}

// List reads up to limit of acct's keys after from, newest first.
func (s *Service) List(ctx context.Context, acct kernel.AccountID, from port.KeyPosition, limit int) ([]port.GPGKey, error) {
	return s.store.Keys(ctx, acct, from, limit) //nolint:wrapcheck // the store names the read
}
