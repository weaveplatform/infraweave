package api

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ErrNotFound reports a module the account lacks.
var ErrNotFound = errors.New("registry: no such module")

// ErrModuleDisabled reports a disabled module asked for a version, which
// it would test with runs a disabled module does not create.
var ErrModuleDisabled = errors.New("registry: module is disabled")

// ErrLocalPreview reports a proposed local workspace of a module whose
// local preview is off.
var ErrLocalPreview = errors.New("registry: the module does not enable local preview")

// Module is a module as other domains read it: its ID, its immutable
// slug, terraform-<provider>-<name>, its name and Terraform provider, the
// space it lives in, its labels, sorted, the worker pool it names, if
// any, and whether it is disabled, so it creates no run.
type Module struct {
	ID   kernel.ULID
	Slug string
	Name string
	// Description is empty without one.
	Description string
	Provider    string
	Space       kernel.ULID
	Labels      []string
	WorkerPool  *kernel.ULID
	Disabled    bool
}

// Modules reads an account's modules. Each method joins the transaction
// its context carries and answers ErrNotFound for a module the account
// lacks.
type Modules interface {
	// Get reads acct's module id.
	Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (Module, error)
	// BySlug reads acct's module slug.
	BySlug(ctx context.Context, acct kernel.AccountID, slug string) (Module, error)
	// Hold locks acct's module id in the context's transaction until it ends,
	// as stacksapi.Stacks.Hold does a stack, for a domain about to store the
	// module's ID.
	Hold(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error
	// Source reads where acct's module id's source lives.
	Source(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (ModuleSource, error)
	// DetachVCS detaches acct's modules bound to integration, in the
	// context's transaction: each one forgets the integration and is
	// marked detached until a write gives it a source again. It changes
	// neither the modules' versions nor what hears of their writes.
	DetachVCS(ctx context.Context, acct kernel.AccountID, integration kernel.ULID) error
	// UsersOfIntegration lists acct's modules that use integration: those
	// bound to it, and, on each provider spelling of defaults, the
	// integration's while it is their default, those that name none.
	UsersOfIntegration(ctx context.Context, acct kernel.AccountID, integration kernel.ULID, defaults []string) ([]IntegrationUser, error)
	// ByRepository lists acct's modules that use integration, as
	// UsersOfIntegration reads them, whose repository is namespace/name,
	// by ID; a detached module uses none.
	ByRepository(ctx context.Context, acct kernel.AccountID, integration kernel.ULID, defaults []string, namespace, name string) ([]Module, error)
	// PushFacts reads what a push policy reads of acct's module id.
	PushFacts(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (PushFacts, error)
	// CommitTests lists the test runs of the newest version or proposed
	// change of each of acct's modules whose commit is sha, the newest of
	// each case, by module and case order.
	CommitTests(ctx context.Context, acct kernel.AccountID, modules []kernel.ULID, sha string) ([]CommitTest, error)
	// ProposeWorkspace starts the test cases of p's account's module's uploaded
	// local workspace upload, narrowed to testIDs when any, as TESTING
	// runs by the login by, and answers the runs it started; it creates
	// no version. ErrLocalPreview for a module whose local preview is off,
	// ErrModuleDisabled for a disabled one, and a *kernel.Invalid at
	// /workspace for an upload the module lacks.
	ProposeWorkspace(ctx context.Context, p kernel.Principal, module kernel.ULID, upload string, testIDs []string, by string) ([]kernel.ULID, error)
	// CreateVersion releases a version of nv's module from a commit of
	// its repository, PENDING until its archive is built; a
	// *kernel.Invalid for a number or a commit the rules refuse.
	CreateVersion(ctx context.Context, nv NewVersion) (Version, error)
	// PushVersion releases pv's number from the tarball at pv's URL,
	// ACTIVE at once with no test run; a *kernel.Invalid for a number, a
	// SHA or a URL the rules refuse, or a tarball that cannot be fetched
	// or read in bounds.
	PushVersion(ctx context.Context, pv PushedVersion) (Version, error)
	// DeleteVersion deletes p's account's module's version id, with its
	// archive, and answers it as it was; its number is free again. ErrNoVersion
	// when the module lacks it.
	DeleteVersion(ctx context.Context, p kernel.Principal, module, id kernel.ULID) (Version, error)
	// TriggerVersion tests p's account's module's FAILED version id again, by
	// p's login: a new PENDING version of its number and commit,
	// the failed one left as it is. ErrNoVersion when the module lacks a
	// FAILED version id.
	TriggerVersion(ctx context.Context, p kernel.Principal, module, id kernel.ULID) (Version, error)
	// Pushed applies a push to p's module, in the context's transaction:
	// a push to the module's tracked branch moves its tracked commit,
	// whatever its outcome, and a tracking push releases the number p
	// names, or its commit's configuration file names, or 0.1.0, when no
	// PENDING or ACTIVE version holds it. A proposing push starts the test
	// cases of its commit, once per branch, and releases nothing. A held number, a disabled
	// module, a file that does not parse and a number that is no version
	// release nothing and answer nil, so the push is not retried.
	Pushed(ctx context.Context, p Push) error
}

// PushOutcome is what a push to a module's repository is for: a tracked
// release, a proposed change or nothing.
type PushOutcome string

const (
	PushTrack   PushOutcome = "track"
	PushPropose PushOutcome = "propose"
	PushIgnore  PushOutcome = "ignore"
)

// Push is a push to a module's repository as its push policy, or the
// default rule, decided it: the branch or the tag pushed, its head
// commit's full hash, the outcome, and the number a push policy names,
// empty for none. Untested makes a proposal start nothing at a commit the
// module's runs already test, as a pull request opened on it does.
type Push struct {
	Account       kernel.AccountID
	Module        kernel.ULID
	Branch        string
	Tag           string
	Commit        string
	Outcome       PushOutcome
	ModuleVersion string
	Untested      bool
}

// ErrNoVersion reports a version a module lacks.
var ErrNoVersion = errors.New("registry: no such version")

// NewVersion is a version's release: the module, the number, empty to
// read it from the module's configuration file, the commit, empty for
// the tracked branch's head, and the login of who releases it.
type NewVersion struct {
	Account     kernel.AccountID
	Module      kernel.ULID
	Number      string
	CommitSHA   string
	TriggeredBy string
	// By is who asks for the version, whom the audit trail names.
	By kernel.Principal
}

// PushedVersion is a version's release from a tarball a caller packaged:
// the module, the number, the commit SHA and message it names, the
// tarball's https URL, and the login of who pushes it.
type PushedVersion struct {
	Account       kernel.AccountID
	Module        kernel.ULID
	Number        string
	CommitSHA     string
	CommitMessage string
	TarballURL    string
	TriggeredBy   string
	// By is as NewVersion's.
	By kernel.Principal
}

// Version is a module version as other domains read it: its ID and
// module, its normalized number, its state, PENDING, ACTIVE or FAILED,
// the commit it was released from, who released it and when.
type Version struct {
	ID          kernel.ULID
	Module      kernel.ULID
	Number      string
	State       string
	Commit      Commit
	TriggeredBy string
	CreatedAt   time.Time
}

// IntegrationUser is a module as an integration's users search reads it:
// its ID, slug, name and space, and the settings a stack's search filters
// by that a module also has. Description and ProjectRoot are nil when
// unset.
type IntegrationUser struct {
	ID          kernel.ULID
	Slug        string
	Name        string
	Space       kernel.ULID
	Description *string
	Labels      []string
	Namespace   string
	Repository  string
	Branch      string
	ProjectRoot *string
	Provider    string
	Disabled    bool
	CreatedAt   time.Time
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

// ErrRefNotFound reports a branch, tag or commit a module's repository
// lacks.
var ErrRefNotFound = errors.New("registry: ref not found")

// Commit is a commit of a module's repository. Message is the first line
// of its message; Tag is the tag a ref named, empty for a branch or a
// commit; AuthorLogin is nil when the provider knows no login for its
// author, as raw Git never does.
type Commit struct {
	Hash        string
	Tag         string
	URL         string
	Message     string
	AuthorName  string
	AuthorLogin *string
	Timestamp   time.Time
}

// ModuleSources reads a module's repository, a back edge the vcs domain
// implements: the registry is constructed before it. A module reaches its
// repository through the integration it binds, or through its provider's
// default as it is when the call is made; the credential never leaves
// the vcs domain. A module whose integration was deleted, or that
// reaches its repository through no integration, is a *kernel.Invalid,
// and a provider that does not answer is kernel.ErrUnavailable.
//
// ref: decision 0012 § "Source access for runs"
type ModuleSources interface {
	// Resolve resolves ref, a branch, a tag or a full commit hash, of
	// acct's module's repository to its commit; ErrRefNotFound when the
	// repository lacks it.
	Resolve(ctx context.Context, acct kernel.AccountID, module kernel.ULID, ref string) (Commit, error)
	// Check resolves branch of src, a module's source that no module row
	// may hold yet, to its head commit's hash; ErrRefNotFound when the
	// repository lacks it, and kernel.ErrUnavailable when its provider
	// does not answer.
	Check(ctx context.Context, acct kernel.AccountID, src ModuleSource, branch string) (string, error)
	// File reads path at commit of acct's module's repository; false,
	// with no error, when the commit has no such file, and ErrTooLarge
	// when it exceeds MaxFileSize.
	File(ctx context.Context, acct kernel.AccountID, module kernel.ULID, commit, path string) ([]byte, bool, error)
	// Tree fetches the tree of commit, a full commit hash, of acct's
	// module's repository with Git, under root, the whole tree when
	// empty, writing at most limit bytes, the fetched objects and the
	// tree's files together; ErrTooLarge past it, leaving nothing on
	// disk, and ErrRefNotFound when the repository lacks commit or root.
	// The fetch ends by ctx's deadline. The caller closes the tree, which
	// removes it.
	Tree(ctx context.Context, acct kernel.AccountID, module kernel.ULID, commit, root string, limit int64) (Tree, error)
}

// Tree is a commit's tree as a fetch wrote it: its files and directories,
// with a symbolic link kept as one and never followed, which ReadLink and
// Lstat read. Close removes it.
type Tree interface {
	fs.ReadLinkFS
	io.Closer
}

// MaxFileSize is the largest file ModuleSources.File reads, 1 MiB.
const MaxFileSize = 1 << 20

// ErrTooLarge reports a file or a tree larger than a read of a module's
// repository returns.
var ErrTooLarge = errors.New("registry: too large")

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

// PushFacts is what a push policy reads of a module. CurrentVersion is the
// number of its ACTIVE version of the highest number, yanked or not, and
// 0.0.0 while it has none.
type PushFacts struct {
	ID                kernel.ULID
	Slug              string
	Name              string
	Namespace         string
	Repository        string
	Branch            string
	ProjectRoot       string
	TerraformProvider string
	Administrative    bool
	Labels            []string
	Space             kernel.ULID
	WorkerPool        *kernel.ULID
	CurrentVersion    string
}

// CommitTest is a test run of a module's version or proposed change: the case's name, whether
// the case is negative, and whether it passed, nil until its run ends.
type CommitTest struct {
	Module   kernel.ULID
	Name     string
	Run      kernel.ULID
	Negative bool
	Passed   *bool
}

// PushRefused is Pushed's answer to a tracking push whose version number
// is no version: it releases nothing, and the push's commit reports Reason.
type PushRefused struct {
	Reason string
}

func (e *PushRefused) Error() string { return e.Reason }

// ModuleDeletes hears of a module's delete in the delete's transaction, for a
// domain whose rows of it mean nothing without it.
type ModuleDeletes interface {
	DeletingModule(ctx context.Context, acct kernel.AccountID, module kernel.ULID) error
}
