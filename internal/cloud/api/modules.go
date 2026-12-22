package api

import (
	"context"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ErrNoModule reports a module the account lacks.
var ErrNoModule = errors.New("cloud: no such module")

// ErrModuleAttached reports a second attachment of one integration to one
// module, which a module's rows refuse.
var ErrModuleAttached = errors.New("cloud: the integration is attached to the module already")

// ModuleTarget is a module as an attachment reads it: its ID, its slug,
// which names it in the API, its name, the space it lives in, its labels,
// sorted, and the private worker pool its runs take, nil for the public
// one, whose identity a worker identity Azure integration trusts.
type ModuleTarget struct {
	ID         kernel.ULID
	Slug       string
	Name       string
	Space      kernel.ULID
	Labels     []string
	WorkerPool *kernel.ULID
}

// ModuleAwsAttachment is an AWS integration serving a module's read
// phases, its write phases or both.
type ModuleAwsAttachment struct {
	Account     kernel.AccountID
	ID          kernel.ULID
	Module      kernel.ULID
	Integration kernel.ULID
	Read, Write bool
	CreatedAt   time.Time
}

// ModuleAzureAttachment is an Azure integration serving a module's read
// phases, its write phases or both, in SubscriptionID when it is not nil,
// else the integration's default subscription.
type ModuleAzureAttachment struct {
	Account        kernel.AccountID
	ID             kernel.ULID
	Module         kernel.ULID
	Integration    kernel.ULID
	Read, Write    bool
	SubscriptionID *string
	CreatedAt      time.Time
}

// ModuleAttachments keeps what the cloud domain attaches to a module: its
// AWS and Azure integration attachments. The rows are the registry's,
// which implements it; the cloud domain decides every write and calls it
// with the integration's row locked. Every method joins the transaction
// its context carries.
type ModuleAttachments interface {
	// Target reads acct's module slug, holding it FOR SHARE in the
	// caller's transaction so no move or delete passes an attachment being
	// made; ErrNoModule when acct lacks it.
	Target(ctx context.Context, acct kernel.AccountID, slug string) (ModuleTarget, error)
	// Module reads acct's module id, the one an attachment names;
	// ErrNoModule when acct lacks it.
	Module(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (ModuleTarget, error)
	// AttachAws writes a; ErrModuleAttached when its integration is
	// attached to its module already.
	AttachAws(ctx context.Context, a ModuleAwsAttachment) error
	// UpdateAws sets the sides of acct's attachment id; false when acct
	// has no such module attachment.
	UpdateAws(ctx context.Context, acct kernel.AccountID, id kernel.ULID, read, write bool) (bool, error)
	// DetachAws deletes acct's attachment id and answers it as it was;
	// false when acct has no such module attachment.
	DetachAws(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (ModuleAwsAttachment, bool, error)
	// AwsAttachment reads acct's attachment id; false when acct has no
	// such module attachment.
	AwsAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (ModuleAwsAttachment, bool, error)
	// AwsAttachments lists the module attachments of acct's integration,
	// oldest first.
	AwsAttachments(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) ([]ModuleAwsAttachment, error)
	// ModuleAws lists the AWS attachments of acct's module, oldest first.
	ModuleAws(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]ModuleAwsAttachment, error)

	// AttachAzure writes a; ErrModuleAttached when its integration is
	// attached to its module already.
	AttachAzure(ctx context.Context, a ModuleAzureAttachment) error
	// UpdateAzure sets the sides and the subscription of acct's attachment
	// id; false when acct has no such module attachment.
	UpdateAzure(ctx context.Context, acct kernel.AccountID, id kernel.ULID, read, write bool, subscription *string) (bool, error)
	// DetachAzure deletes acct's attachment id and answers it as it was;
	// false when acct has no such module attachment.
	DetachAzure(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (ModuleAzureAttachment, bool, error)
	// AzureAttachment reads acct's attachment id; false when acct has no
	// such module attachment.
	AzureAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (ModuleAzureAttachment, bool, error)
	// AzureAttachments lists the module attachments of acct's integration,
	// oldest first.
	AzureAttachments(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) ([]ModuleAzureAttachment, error)
	// ModuleAzure lists the Azure attachments of acct's module, oldest
	// first.
	ModuleAzure(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]ModuleAzureAttachment, error)

	// Stored lists every AWS and Azure attachment of acct's modules, each
	// with the module it attaches to, which a space's move checks.
	Stored(ctx context.Context, acct kernel.AccountID) ([]ModuleStoredAttachment, error)
	// InSpaces lists acct's modules in spaces, with their labels, by ID,
	// which an integration's autoattach labels may name.
	InSpaces(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID) ([]ModuleTarget, error)

	// AwsIntegrationDeleted deletes the module attachments of acct's AWS
	// integration, in the transaction ctx carries, which deletes the
	// integration and holds its row.
	AwsIntegrationDeleted(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) error
	// AzureIntegrationDeleted is AwsIntegrationDeleted for an Azure
	// integration.
	AzureIntegrationDeleted(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) error
}

// ModuleStoredAttachment is an integration stored as attached to a
// module: the module, the integration's ID, and whether it is an Azure
// integration rather than an AWS one.
type ModuleStoredAttachment struct {
	Module      ModuleTarget
	Integration kernel.ULID
	Azure       bool
}

// ModuleGuard is the cloud domain's say in a module's move, which the
// cloud domain implements and the registry asks before it changes a
// module's space.
type ModuleGuard interface {
	// LostOnMove names each integration stored as attached to acct's
	// module that the space to would not reach, as "aws integration
	// <name>" or "azure integration <name>", in order.
	LostOnMove(ctx context.Context, acct kernel.AccountID, module, to kernel.ULID) ([]string, error)
}

// ModuleIntegrations is what the module view reads of the cloud domain,
// which the registry is constructed after: the integrations that serve a
// module, stored and computed from its labels, as a stack's are.
type ModuleIntegrations interface {
	// Effective reads the integrations that serve p's account's module,
	// the stored attachments oldest first, then the automatic ones,
	// leaving out each integration that lives in a space p may not read,
	// as a stack's view does; ErrNoModule when the account lacks it.
	Effective(ctx context.Context, p kernel.Principal, module kernel.ULID) (ModuleEffective, error)
}

// ModuleEffective are the AWS and the Azure integrations that serve a
// module.
type ModuleEffective struct {
	Aws   []ModuleAws
	Azure []ModuleAzure
}

// ModuleAws is an AWS integration serving a module: the attachment's ID,
// an automatic one's computed from the labels; the integration with what
// a view shows of it, the external ID being the one its runs assume the
// role with; the sides it serves; and whether a label attaches it.
type ModuleAws struct {
	ID          string
	Integration kernel.ULID
	Name        string
	RoleARN     string
	ExternalID  string
	Duration    int32
	Labels      []string
	Worker      bool
	Legacy      bool
	Read, Write bool
	Auto        bool
}

// ModuleAzure is an Azure integration serving a module, as ModuleAws is
// an AWS one, in SubscriptionID when it is not nil, else the
// integration's DefaultSubscriptionID.
type ModuleAzure struct {
	ID                    string
	Integration           kernel.ULID
	Name                  string
	DisplayName           string
	Labels                []string
	DefaultSubscriptionID *string
	SubscriptionID        *string
	Read, Write           bool
	Auto                  bool
}
