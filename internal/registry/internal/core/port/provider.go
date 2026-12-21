package port

import (
	"context"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ErrExists reports a provider type the account already has.
var ErrExists = errors.New("registry: the provider type is taken")

// Provider is a Terraform provider as the store keeps it. Type is its
// ID, unique in its account; Labels are de-duplicated and sorted.
type Provider struct {
	Account     kernel.AccountID
	Type        string
	Space       kernel.ULID
	Description *string
	Labels      []string
	Public      bool
	Version     int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Providers is what the provider service needs of the registry's
// storage. Every method joins the transaction its context carries.
type Providers interface {
	// CreateProvider writes a new provider; ErrExists when its account
	// has the type.
	CreateProvider(ctx context.Context, p Provider) error
	// PurgeProviders deletes up to batch of acct's providers and reports
	// whether none was left to delete.
	PurgeProviders(ctx context.Context, acct kernel.AccountID, batch int) (bool, error)
	// Provider reads acct's provider typ, locked for the transaction on
	// ctx when lock is Update; ErrNotFound when the account lacks it.
	Provider(ctx context.Context, acct kernel.AccountID, typ string, lock Lock) (Provider, error)
	// WriteProvider writes p over the row whose version is prior;
	// kernel.ErrStale when the row has another version.
	WriteProvider(ctx context.Context, p Provider, prior int64) error
	// DeleteProvider deletes acct's provider typ whose version is prior;
	// kernel.ErrStale when the row has another version.
	DeleteProvider(ctx context.Context, acct kernel.AccountID, typ string, prior int64) error
	// ListProviders lists acct's providers by type.
	ListProviders(ctx context.Context, acct kernel.AccountID) ([]Provider, error)
}
