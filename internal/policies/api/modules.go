package api

import (
	"context"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ErrNoModule reports a module the account lacks.
var ErrNoModule = errors.New("policies: no such module")

// Module is a module as a policy attachment reads it: its ID, its
// slug, which names it in the API, its name, the space it lives in and its
// labels, sorted.
type Module struct {
	ID     kernel.ULID
	Slug   string
	Name   string
	Space  kernel.ULID
	Labels []string
}

// ModulePolicyAttachment is a policy's attachment to a module; Auto marks
// one an autoattach label made.
type ModulePolicyAttachment struct {
	Account   kernel.AccountID
	ID        kernel.ULID
	Module    kernel.ULID
	Policy    kernel.ULID
	Auto      bool
	CreatedAt time.Time
}

// ModuleAttachments keeps the policies attached to a module. The rows are
// the registry's, which implements it; the policies domain decides every
// write and calls it with the policy's row locked. Every method joins the
// transaction its context carries.
type ModuleAttachments interface {
	// Target reads acct's module slug; ErrNoModule when acct lacks it.
	Target(ctx context.Context, acct kernel.AccountID, slug string) (Module, error)
	// TargetByID reads acct's module id; ErrNoModule when acct lacks it.
	TargetByID(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (Module, error)
	// AttachPolicy writes a, or makes the attachment its policy already
	// has to its module one by hand, keeping that attachment's ID and
	// creation time. An automatic a leaves an existing attachment as it
	// is.
	AttachPolicy(ctx context.Context, a ModulePolicyAttachment) error
	// DetachPolicy deletes acct's attachment id and answers it as it was;
	// false when acct has no such module attachment.
	DetachPolicy(ctx context.Context, acct kernel.AccountID, attachment kernel.ULID) (ModulePolicyAttachment, bool, error)
	// PolicyAttachment reads acct's attachment id; false when acct has no
	// such module attachment.
	PolicyAttachment(ctx context.Context, acct kernel.AccountID, attachment kernel.ULID) (ModulePolicyAttachment, bool, error)
	// PolicyAttachments lists the module attachments of acct's policy, by
	// module.
	PolicyAttachments(ctx context.Context, acct kernel.AccountID, policy kernel.ULID) ([]ModulePolicyAttachment, error)
	// ModulePolicies lists the policy attachments of acct's module.
	ModulePolicies(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]ModulePolicyAttachment, error)
	// PolicyDeleted deletes every module attachment of acct's policy, in
	// the policy delete's transaction.
	PolicyDeleted(ctx context.Context, acct kernel.AccountID, policy kernel.ULID) error
}
