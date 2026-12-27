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
	// ContextAttachments lists the module attachments of acct's contexts,
	// by context and then module.
	ContextAttachments(ctx context.Context, acct kernel.AccountID, contexts ...kernel.ULID) ([]ModuleContextAttachment, error)
	// ModuleContexts lists the context attachments of acct's module.
	ModuleContexts(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]ModuleContextAttachment, error)
	// ContextDeleted deletes every module attachment of acct's context, in
	// the context delete's transaction.
	ContextDeleted(ctx context.Context, acct kernel.AccountID, context kernel.ULID) error
	// Labelled lists acct's modules in spaces, with their labels, by ID.
	Labelled(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID) ([]ModuleTarget, error)
	// HandAttached lists every context attachment of acct's modules made
	// by hand, which a move of a space must not cut off.
	HandAttached(ctx context.Context, acct kernel.AccountID) ([]ModuleHandAttachment, error)

	// SetElement writes e as acct's module's element e.Name, sealing its
	// value; a nil Value keeps the value of the element it replaces.
	SetElement(ctx context.Context, acct kernel.AccountID, module kernel.ULID, e Element) error
	// DeleteElement deletes acct's module's element name; false when it
	// has none.
	DeleteElement(ctx context.Context, acct kernel.AccountID, module kernel.ULID, name string) (bool, error)
	// Element reads acct's module's element name with its value opened,
	// write-only or not; false when it has none.
	Element(ctx context.Context, acct kernel.AccountID, module kernel.ULID, name string) (Element, bool, error)
	// Elements reads acct's module's elements with their values opened,
	// by name.
	Elements(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]Element, error)
}

// ModuleHandAttachment is a module and the context, Entity, attached to it
// by hand.
type ModuleHandAttachment struct {
	Module ModuleTarget
	Entity kernel.ULID
}

// ModuleGuard is the configuration domain's say in a module's move, which
// the configuration domain implements and the registry asks before it
// changes a module's space.
type ModuleGuard interface {
	// LostOnMove names each context attached to acct's module by hand that
	// the space to would not reach, as "context <slug>", by slug.
	LostOnMove(ctx context.Context, acct kernel.AccountID, module, to kernel.ULID) ([]string, error)
}

// ModuleChanges hears of a module's change of labels or space, and of its
// delete, which the configuration domain implements and the registry calls
// in the module write's transaction, so the module's automatic
// attachments match it when the write commits.
type ModuleChanges interface {
	// ModuleChanged brings the automatic attachments of acct's module in
	// line with its labels and space; a deleted module has none left.
	ModuleChanged(ctx context.Context, acct kernel.AccountID, module kernel.ULID) error
}

// AttachedContext is a context attached to a module as the module's view
// shows it: the attachment, and the context's slug, name, description,
// labels, hooks by phase and elements, a write-only element's value left
// nil.
type AttachedContext struct {
	Attachment  ModuleContextAttachment
	Slug        string
	Name        string
	Description *string
	Labels      []string
	Hooks       map[string][]string
	Config      []Element
}

// ModuleConfiguration reads the contexts a module's view shows, which the
// configuration domain implements for the registry.
type ModuleConfiguration interface {
	// AttachedContexts reads the contexts as name, those attached by hand
	// by priority, lowest first, then by slug, and then those attached
	// automatically, by name, as a stack's view orders them; an
	// attachment whose context is gone is left out.
	AttachedContexts(ctx context.Context, acct kernel.AccountID, as []ModuleContextAttachment) ([]AttachedContext, error)
}
