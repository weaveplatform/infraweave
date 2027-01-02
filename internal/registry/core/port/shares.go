package port

import (
	"context"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ModuleShare is one target a module is shared to: a space of the module's
// account, or another account of its organization. Exactly one of
// TargetSpace and TargetAccount is set; the other is zero.
type ModuleShare struct {
	Account       kernel.AccountID
	ID            kernel.ULID
	Module        kernel.ULID
	TargetSpace   kernel.ULID
	TargetAccount kernel.AccountID
	CreatedAt     time.Time
}

// SharedModule is a share and the module it shares, as a consumer's
// listing reads them.
type SharedModule struct {
	Share  ModuleShare
	Module Module
}

// Shares is what the sharing service needs of the registry's storage.
// Every method joins the transaction its context carries.
type Shares interface {
	// ReplaceShares makes shares the whole set of acct's module's shares,
	// locking the module's row first so concurrent replacements commit
	// one after the other; ErrNotFound when acct lacks the module.
	ReplaceShares(ctx context.Context, acct kernel.AccountID, module kernel.ULID, shares []ModuleShare) error
	// ReplaceAccountShares makes shares the account side of acct's
	// module's shares and keeps its space side, locking the module's row
	// as ReplaceShares does.
	ReplaceAccountShares(ctx context.Context, acct kernel.AccountID, module kernel.ULID, shares []ModuleShare) error
	// ModuleShares lists the shares of acct's module, spaces first.
	ModuleShares(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]ModuleShare, error)
	// SharedWith lists the shares a principal of consumer may read
	// through: those to consumer, and those to a space of consumer's own
	// modules, each with its module, oldest first.
	SharedWith(ctx context.Context, consumer kernel.AccountID) ([]SharedModule, error)
	// SharedToSpace reports whether a module of acct is shared to space.
	SharedToSpace(ctx context.Context, acct kernel.AccountID, space kernel.ULID) (bool, error)
	// PurgeSharesTo deletes up to batch of the shares to the deleted
	// account acct; done when none was left.
	PurgeSharesTo(ctx context.Context, acct kernel.AccountID, batch int) (done bool, err error)
}
