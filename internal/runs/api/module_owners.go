package api

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ModuleOwners reads the module a run is created for when its {stackId}
// names a module, a back edge internal/app binds after it constructs the
// registry domain, which owns modules: the runs domain is constructed
// before it.
type ModuleOwners interface {
	// BySlug reads acct's module slug; ErrNoModule when acct lacks it.
	BySlug(ctx context.Context, acct kernel.AccountID, slug string) (ModuleRef, error)
	// Request reads acct's module as its run carries it, with the
	// commit it tracks as Module.TrackedCommit, and its configuration
	// elements resolved from its own and its attached contexts';
	// ErrNoModule when acct lacks it and ErrModuleNoCommit while it
	// tracks no commit.
	Request(ctx context.Context, acct kernel.AccountID, module kernel.ULID) (Module, []ConfigElement, error)
}

// ModuleRef names a module: its ID and the space it lives in.
type ModuleRef struct {
	ID, Space kernel.ULID
}

// ErrNoModule reports a module the account lacks.
var ErrNoModule = errors.New("runs: no such module")

// ErrModuleNoCommit reports a module that tracks no commit, so no run of
// it has a commit to work on.
var ErrModuleNoCommit = errors.New("runs: the module tracks no commit")
