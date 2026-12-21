package api

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ErrNotFound reports a module the account lacks.
var ErrNotFound = errors.New("registry: no such module")

// Module is a module as other domains read it: its ID, its immutable
// slug, terraform-<provider>-<name>, its name and Terraform provider, the
// space it lives in, its labels, sorted, the worker pool it names, if
// any, and whether it is disabled, so it creates no run.
type Module struct {
	ID         kernel.ULID
	Slug       string
	Name       string
	Provider   string
	Space      kernel.ULID
	Labels     []string
	WorkerPool *kernel.ULID
	Disabled   bool
}

// Modules reads an account's modules. Each method joins the transaction
// its context carries and answers ErrNotFound for a module the account
// lacks.
type Modules interface {
	// Get reads acct's module id.
	Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (Module, error)
	// BySlug reads acct's module slug.
	BySlug(ctx context.Context, acct kernel.AccountID, slug string) (Module, error)
	// Source reads where acct's module id's source lives.
	Source(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (ModuleSource, error)
	// DetachVCS detaches acct's modules bound to integration, in the
	// context's transaction: each one forgets the integration and is
	// marked detached until a write gives it a source again. It changes
	// neither the modules' versions nor what hears of their writes.
	DetachVCS(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) error
}

// ErrNoIntegration reports a VCS integration a module may not bind: one
// the account lacks, of another provider, or in a space the module's
// space does not reach.
var ErrNoIntegration = errors.New("registry: no such VCS integration")

// ModuleIntegrations is what a module's write checks its VCS integration
// with, a back edge the vcs domain implements: Bindable is nil when
// acct's integration id is of provider and in space or a space space
// inherits from, and ErrNoIntegration otherwise.
//
// ref: decisions 0004 and 0012
type ModuleIntegrations interface {
	Bindable(ctx context.Context, acct kernel.AccountID, space kernel.ULID, provider string, id kernel.ULID) error
	// DefaultAvailable reports whether the account has a default
	// integration for provider, without reading its credential.
	DefaultAvailable(ctx context.Context, acct kernel.AccountID, provider string) (bool, error)
}

// ModuleSource is where a module's source lives, as the vcs domain reads
// it: the VCS provider, the repository's namespace and name, its URL,
// which a raw Git module names and every other provider's integration
// builds, the branch the module tracks, the project root, empty at the
// repository's root, the module's space, the integration it binds, nil
// for its provider's default, and whether that integration was deleted.
type ModuleSource struct {
	Provider    string
	Namespace   string
	Repository  string
	URL         string
	Branch      string
	ProjectRoot string
	Space       kernel.ULID
	Integration *kernel.ULID
	Detached    bool
}
