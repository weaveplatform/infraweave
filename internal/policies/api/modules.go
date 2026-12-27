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
	// PolicyAttachments lists the module attachments of acct's policies, by
	// policy and then module.
	PolicyAttachments(ctx context.Context, acct kernel.AccountID, policies ...kernel.ULID) ([]ModulePolicyAttachment, error)
	// ModulePolicies lists the policy attachments of acct's module.
	ModulePolicies(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]ModulePolicyAttachment, error)
	// PolicyDeleted deletes every module attachment of acct's policy, in
	// the policy delete's transaction.
	PolicyDeleted(ctx context.Context, acct kernel.AccountID, policy kernel.ULID) error
	// Labelled lists acct's modules in spaces, with their labels, by ID.
	Labelled(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID) ([]Module, error)
	// HandAttached lists every policy attachment of acct's modules made by
	// hand, which a move of a space must not cut off.
	HandAttached(ctx context.Context, acct kernel.AccountID) ([]ModuleHandAttachment, error)
}

// ModuleHandAttachment is a module and the policy, Entity, attached to it
// by hand.
type ModuleHandAttachment struct {
	Module Module
	Entity kernel.ULID
}

// ModuleGuard is the policies domain's say in a module's move, which the
// policies domain implements and the registry asks before it changes a
// module's space.
type ModuleGuard interface {
	// LostOnMove names each policy attached to acct's module by hand that
	// the space to would not reach, as "policy <name>", by name.
	LostOnMove(ctx context.Context, acct kernel.AccountID, module, to kernel.ULID) ([]string, error)
}

// ModuleChanges hears of a module's change of labels or space, and of its
// delete, which the policies domain implements and the registry calls in
// the module write's transaction, so the module's automatic attachments
// match it when the write commits.
type ModuleChanges interface {
	// ModuleChanged brings the automatic attachments of acct's module in
	// line with its labels and space; a deleted module has none left.
	ModuleChanged(ctx context.Context, acct kernel.AccountID, module kernel.ULID) error
}

// AttachedPolicy is a policy attached to a module as the module's view
// shows it: the attachment, the policy's name, type, body and labels, the
// slug of the library template it was created from, nil without one, and its
// latest evaluations of the module, newest first.
type AttachedPolicy struct {
	Attachment   ModulePolicyAttachment
	Name         string
	Type         string
	Body         string
	Labels       []string
	TemplateSlug *string
	Evaluations  []EvaluationRecord
}

// EvaluationRecord is one evaluation's metadata: no input, source or output.
type EvaluationRecord struct {
	ID      kernel.ULID
	Outcome string
	At      time.Time
}

// ModulePolicyView reads the policies a module's view shows, which the
// policies domain implements for the registry.
type ModulePolicyView interface {
	// AttachedPolicies reads the policies as attaches to module that p may
	// read and that are in effect, by name: an attachment whose policy is
	// gone, out of the module's reach, or automatic and no longer matched
	// is left out.
	AttachedPolicies(ctx context.Context, p kernel.Principal, module Module, as []ModulePolicyAttachment) ([]AttachedPolicy, error)
}
