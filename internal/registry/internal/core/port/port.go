package port

import (
	"context"
	"errors"
	"fmt"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

// ErrNotFound reports a module the account lacks.
var ErrNotFound = errors.New("registry: not found")

// SlugTaken is an ID another module of the account holds.
type SlugTaken struct{ Slug string }

func (e *SlugTaken) Error() string { return fmt.Sprintf("registry: module ID %q is taken", e.Slug) }

// Lock is how a read locks a module's row until the module's transaction
// ends.
type Lock int

const (
	// NoLock reads the row without locking it.
	NoLock Lock = iota
	// Update locks the row FOR UPDATE, for a write of the module.
	Update
	// Share locks the row FOR SHARE, so no move or delete of the module
	// passes an attachment being made to it.
	Share
)

// Module is a module as the store keeps it. Slug is its immutable ID,
// terraform-<provider>-<name>; the pointers are the settings a module may
// leave unset, which the API answers as absent.
type Module struct {
	Account           kernel.AccountID
	ID                kernel.ULID
	Slug              string
	Name              string
	TerraformProvider string
	Space             kernel.ULID
	Provider          string
	Namespace         string
	Repository        string
	RepositoryURL     *string
	Branch            string
	ProjectRoot       *string
	SparsePaths       []string
	Labels            []string
	Description       *string
	WorkflowTool      string
	Administrative    bool
	Disabled          bool
	LocalPreview      bool
	Protected         bool
	SkipVendor        bool
	GithubDeploy      bool
	RunnerImage       *string
	Public            bool
	WorkerPool        *kernel.ULID
	VCSIntegration    *kernel.ULID
	VCSDetached       bool
	// TrackedCommit is the head of Branch when the module's source was
	// last written, which the search's commit field reads.
	TrackedCommit *string
	Version       int64
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// Scope is the modules a caller may search: those in Reachable, the
// spaces it may read, of the account's space tree Spaces. Admin and Write
// are the spaces it holds SPACE_ADMIN and SPACE_WRITE on, which the role
// field reads. Pools names the worker pools the account's modules name,
// which the workerPool field matches by name.
type Scope struct {
	Reachable, Admin, Write []kernel.ULID
	Spaces                  []accessapi.SpaceNode
	Pools                   []PoolName
	// Actor is the caller, whose own stars the starred field reads.
	Actor Actor
}

// Actor is a member or an API key, the holder of a star.
type Actor struct {
	Kind kernel.PrincipalKind
	ID   kernel.ULID
}

// ActorOf is p's actor.
func ActorOf(p kernel.Principal) Actor { return Actor{Kind: p.Kind, ID: p.ActorID} }

// PoolName is a worker pool's ID and the name the workers domain gives
// it.
type PoolName struct {
	ID   kernel.ULID
	Name string
}

// Pair is a module and the context or policy, Entity, attached to it.
type Pair struct {
	Module kernel.ULID
	Entity kernel.ULID
}

// Store is what the module service needs of the registry's storage.
// Every method joins the transaction its context carries.
type Store interface {
	// Create writes a new module; a *SlugTaken when another module of its
	// account holds its ID or its name and provider.
	Create(ctx context.Context, m Module) error
	// BySlug reads acct's module slug, locked as lock says; ErrNotFound
	// when acct lacks it.
	BySlug(ctx context.Context, acct kernel.AccountID, slug string, lock Lock) (Module, error)
	// Write writes m over the row of its ID.
	Write(ctx context.Context, m Module) error
	// SetTrackedCommit records commit as the head of acct's module id's
	// tracked branch, leaving its version, which a writer's expectation
	// reads, as it is.
	SetTrackedCommit(ctx context.Context, acct kernel.AccountID, id kernel.ULID, commit string) error
	// Delete deletes acct's module id.
	Delete(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error
	// ByPool lists acct's modules that name the worker pool id.
	ByPool(ctx context.Context, acct kernel.AccountID, id kernel.ULID) ([]Module, error)
	// InSpace reports whether a module of acct lives in space.
	InSpace(ctx context.Context, acct kernel.AccountID, space kernel.ULID) (bool, error)
	// Pooled lists acct's modules in spaces that name a worker pool.
	Pooled(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID) ([]Module, error)
	// PoolIDs lists the worker pools acct's modules name, each once.
	PoolIDs(ctx context.Context, acct kernel.AccountID) ([]kernel.ULID, error)
	// Purge deletes up to batch of acct's modules; done when none was
	// left.
	Purge(ctx context.Context, acct kernel.AccountID, batch int) (done bool, err error)
	// Search reads a page of acct's modules in the scope that in keeps;
	// an input the fields cannot answer is a *search.Invalid.
	Search(ctx context.Context, acct kernel.AccountID, in search.Input, scope Scope) (search.Result[Module], error)
	// Suggest lists the values acct's modules in the scope that in keeps
	// hold.
	Suggest(ctx context.Context, acct kernel.AccountID, in search.SuggestionsInput, scope Scope) (search.Suggestions, error)
	// ByID reads acct's module id; ErrNotFound when acct lacks it.
	ByID(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (Module, error)
	// Hold locks acct's module id against a delete until the context's
	// transaction ends; ErrNotFound when acct lacks it.
	Hold(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error
	// ContextDeleted deletes every module attachment of acct's context.
	ContextDeleted(ctx context.Context, acct kernel.AccountID, context kernel.ULID) error
	// HandAttached lists acct's module context attachments made by hand,
	// or its module policy attachments when policies is set, by module.
	HandAttached(ctx context.Context, acct kernel.AccountID, policies bool) ([]Pair, error)
	// InSpaces lists acct's modules in spaces, by ID.
	InSpaces(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID) ([]Module, error)
	// DetachVCS clears acct's modules' binding to integration and marks
	// them detached.
	DetachVCS(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) error
	// UsersOf lists acct's modules bound to integration and, on each of
	// defaults, those naming no integration, by ID.
	UsersOf(ctx context.Context, acct kernel.AccountID, integration kernel.ULID, defaults []string) ([]Module, error)
	// ByRepository lists the modules UsersOf lists whose repository is
	// namespace/name and that are not detached.
	ByRepository(ctx context.Context, acct kernel.AccountID, integration kernel.ULID, defaults []string, namespace, name string) ([]Module, error)
	// SetStar stars acct's module id for actor when on is set, and
	// removes actor's star otherwise.
	SetStar(ctx context.Context, acct kernel.AccountID, id kernel.ULID, actor Actor, on bool) error
	// Starred reports whether actor has starred acct's module id.
	Starred(ctx context.Context, acct kernel.AccountID, id kernel.ULID, actor Actor) (bool, error)

	// AttachContext writes a, or the priority and kind of the attachment
	// its context already has to its module.
	AttachContext(ctx context.Context, a configapi.ModuleContextAttachment) error
	// DetachContext deletes acct's module context attachment id and
	// answers it as it was; false when acct has none.
	DetachContext(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (configapi.ModuleContextAttachment, bool, error)
	// ContextAttachment reads acct's module context attachment id; false
	// when acct has none.
	ContextAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (configapi.ModuleContextAttachment, bool, error)
	// ContextAttachments lists the module attachments of acct's contexts.
	ContextAttachments(ctx context.Context, acct kernel.AccountID, contexts ...kernel.ULID) ([]configapi.ModuleContextAttachment, error)
	// ModuleContexts lists the context attachments of acct's module.
	ModuleContexts(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]configapi.ModuleContextAttachment, error)

	// AttachPolicy writes a, or makes the attachment its policy already
	// has to its module one by hand; an automatic a leaves it as it is.
	AttachPolicy(ctx context.Context, a policyapi.ModulePolicyAttachment) error
	// DetachPolicy deletes acct's module policy attachment id and answers
	// it as it was; false when acct has none.
	DetachPolicy(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (policyapi.ModulePolicyAttachment, bool, error)
	// PolicyAttachment reads acct's module policy attachment id; false
	// when acct has none.
	PolicyAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (policyapi.ModulePolicyAttachment, bool, error)
	// PolicyAttachments lists the module attachments of acct's policies.
	PolicyAttachments(ctx context.Context, acct kernel.AccountID, policies ...kernel.ULID) ([]policyapi.ModulePolicyAttachment, error)
	// ModulePolicies lists the policy attachments of acct's module.
	ModulePolicies(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]policyapi.ModulePolicyAttachment, error)
	// PolicyDeleted deletes every module attachment of acct's policy.
	PolicyDeleted(ctx context.Context, acct kernel.AccountID, policy kernel.ULID) error

	// AttachAws writes a; cloudapi.ErrModuleAttached when its integration
	// is attached to its module already.
	AttachAws(ctx context.Context, a cloudapi.ModuleAwsAttachment) error
	// UpdateAws sets the sides of acct's module AWS attachment id; false
	// when acct has none.
	UpdateAws(ctx context.Context, acct kernel.AccountID, id kernel.ULID, read, write bool) (bool, error)
	// DetachAws deletes acct's module AWS attachment id and answers it as
	// it was; false when acct has none.
	DetachAws(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAwsAttachment, bool, error)
	// AwsAttachment reads acct's module AWS attachment id; false when acct
	// has none.
	AwsAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAwsAttachment, bool, error)
	// AwsAttachments lists the module attachments of acct's AWS
	// integration, oldest first.
	AwsAttachments(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) ([]cloudapi.ModuleAwsAttachment, error)
	// ModuleAws lists the AWS attachments of acct's module, oldest first.
	ModuleAws(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]cloudapi.ModuleAwsAttachment, error)
	// AttachAzure writes a; cloudapi.ErrModuleAttached when its
	// integration is attached to its module already.
	AttachAzure(ctx context.Context, a cloudapi.ModuleAzureAttachment) error
	// UpdateAzure sets the sides and the subscription of acct's module
	// Azure attachment id; false when acct has none.
	UpdateAzure(ctx context.Context, acct kernel.AccountID, id kernel.ULID, read, write bool, sub *string) (bool, error)
	// DetachAzure deletes acct's module Azure attachment id and answers it
	// as it was; false when acct has none.
	DetachAzure(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAzureAttachment, bool, error)
	// AzureAttachment reads acct's module Azure attachment id; false when
	// acct has none.
	AzureAttachment(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (cloudapi.ModuleAzureAttachment, bool, error)
	// AzureAttachments lists the module attachments of acct's Azure
	// integration, oldest first.
	AzureAttachments(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) ([]cloudapi.ModuleAzureAttachment, error)
	// ModuleAzure lists the Azure attachments of acct's module, oldest
	// first.
	ModuleAzure(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]cloudapi.ModuleAzureAttachment, error)
	// IntegrationDeleted deletes the module attachments of acct's AWS
	// integration, or its Azure one when azure is set.
	IntegrationDeleted(ctx context.Context, acct kernel.AccountID, integration kernel.ULID, azure bool) error
	// CloudAttached lists acct's module AWS attachments, or its Azure ones
	// when azure is set, as module and integration, by module.
	CloudAttached(ctx context.Context, acct kernel.AccountID, azure bool) ([]Pair, error)

	// SetElement writes e as acct's module's element, sealing its value;
	// a nil Value keeps the value the element has.
	SetElement(ctx context.Context, acct kernel.AccountID, module kernel.ULID, e configapi.Element) error
	// DeleteElement deletes acct's module's element name; false when it
	// has none.
	DeleteElement(ctx context.Context, acct kernel.AccountID, module kernel.ULID, name string) (bool, error)
	// Element reads acct's module's element name, its value opened; false
	// when it has none.
	Element(ctx context.Context, acct kernel.AccountID, module kernel.ULID, name string) (configapi.Element, bool, error)
	// Elements reads acct's module's elements, their values opened, by
	// name.
	Elements(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]configapi.Element, error)
}
