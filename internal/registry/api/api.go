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
}
