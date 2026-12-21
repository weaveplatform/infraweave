package api

import (
	"context"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ErrNoModule reports a module the account lacks.
var ErrNoModule = errors.New("configuration: no such module")

// ModuleTarget is a module as an attachment reads it: its ID, its slug,
// which names it in the API, its name, the space it lives in and its
// labels, sorted.
type ModuleTarget struct {
	ID     kernel.ULID
	Slug   string
	Name   string
	Space  kernel.ULID
	Labels []string
}

// ModuleContextAttachment is a context's attachment to a module. Contexts
// attached to a module sort by Priority, lowest first, as a stack's do;
// Auto marks one an autoattach label made.
type ModuleContextAttachment struct {
	Account   kernel.AccountID
	ID        kernel.ULID
	Module    kernel.ULID
	Context   kernel.ULID
	Priority  int32
	Auto      bool
	CreatedAt time.Time
}

// ModuleAttachments keeps what the configuration domain attaches to a
// module: its context attachments and its own config elements. The rows
// are the registry's, which implements it; the configuration domain
// decides every write and calls it with the context's row locked. Every
// method joins the transaction its context carries.
type ModuleAttachments interface {
	// Target reads acct's module slug; ErrNoModule when acct lacks it.
	Target(ctx context.Context, acct kernel.AccountID, slug string) (ModuleTarget, error)
	// TargetByID reads acct's module id, the one an attachment names;
	// ErrNoModule when acct lacks it.
	TargetByID(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (ModuleTarget, error)
	// AttachContext writes a, or the priority and kind of the attachment
	// its context already has to its module, keeping that attachment's
	// ID and creation time.
	AttachContext(ctx context.Context, a ModuleContextAttachment) error
	// DetachContext deletes acct's attachment id and answers it as it
	// was; false when acct has no such module attachment.
	DetachContext(ctx context.Context, acct kernel.AccountID, attachment kernel.ULID) (ModuleContextAttachment, bool, error)
	// ContextAttachment reads acct's attachment id; false when acct has
	// no such module attachment.
	ContextAttachment(ctx context.Context, acct kernel.AccountID, attachment kernel.ULID) (ModuleContextAttachment, bool, error)
	// ContextAttachments lists the module attachments of acct's context,
	// by module.
	ContextAttachments(ctx context.Context, acct kernel.AccountID, context kernel.ULID) ([]ModuleContextAttachment, error)
}
