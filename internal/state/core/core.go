package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// MaxWorkspaceName is the longest workspace name in bytes; it matches the
// CHECK on state_workspaces.name in the postgres adapter's migration.
const MaxWorkspaceName = 512

var (
	// ErrNoTransaction reports a workspace opened outside a transaction,
	// whose stack's hold would end before the caller's writes.
	ErrNoTransaction = errors.New("state: workspace opened outside a transaction")
	// ErrWorkspaceName reports a workspace name longer than
	// MaxWorkspaceName, not UTF-8, or holding a NUL, which PostgreSQL's
	// text refuses.
	ErrWorkspaceName = errors.New("state: invalid workspace name")
)

// Store is the state domain's storage port. Each method joins the
// transaction its context carries.
type Store interface {
	// OpenWorkspace makes acct's stack's workspace name exist under a new
	// ID, leaving one that exists as it is.
	OpenWorkspace(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, name string) error
	// LockWorkspace locks t's workspace's row until the transaction ends,
	// so takers and releasers of its locks go one at a time; false when
	// the workspace does not exist.
	LockWorkspace(ctx context.Context, t Target) (bool, error)
	// Locks are the locks held on t's workspace, oldest first.
	Locks(ctx context.Context, t Target) ([]Lock, error)
	// AddLock records l on t's workspace.
	AddLock(ctx context.Context, t Target, l Lock) error
	// RemoveLocks deletes the locks on t's workspace whose IDs ids holds.
	RemoveLocks(ctx context.Context, t Target, ids []string) error
	// BreakLocks records each of locks, released on t's workspace from
	// under its run, by its ID and run.
	BreakLocks(ctx context.Context, t Target, locks []Lock) error
	// Broken reports whether run's lock id on t's workspace was released
	// from under it.
	Broken(ctx context.Context, t Target, id string, run kernel.ULID) (bool, error)
	// ReleaseRun deletes every lock run holds in acct, and the record of
	// each lock released from under it.
	ReleaseRun(ctx context.Context, acct kernel.AccountID, run kernel.ULID) error
	// Audit records e on its account's trail.
	Audit(ctx context.Context, e kernel.AuditEntry) error
	// Current reads the current version of t's workspace; false when the
	// workspace has none or does not exist.
	Current(ctx context.Context, t Target) (Version, bool, error)
	// Version reads acct's version id; false when acct has none.
	Version(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (Version, bool, error)
	// AddVersion records v in acct and makes it its workspace's current
	// version.
	AddVersion(ctx context.Context, acct kernel.AccountID, v Version) error
	// SearchVersions reads a page of the versions of scope's workspace
	// that in keeps, by VersionFields; an input they cannot answer is a
	// *search.Invalid.
	SearchVersions(ctx context.Context, in search.Input, scope VersionScope) (search.Result[Version], error)
	// RolledBack lists those of acct's stacks whose default workspace's
	// current version is a rollback.
	RolledBack(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) ([]kernel.ULID, error)
	// Purge deletes up to batch of acct's state rows, of stack alone when
	// it is set: versions first, then locks, then workspaces, so no
	// workspace goes before a row that names it. It answers the object
	// keys of the versions it deleted, and true once none was left.
	Purge(ctx context.Context, acct kernel.AccountID, stack *kernel.ULID, batch int) ([]string, bool, error)
	// Expired reads up to batch of the versions retention may delete,
	// with the run that wrote each, in the order of their accounts and
	// IDs and after the version after names when its ID is set: each a
	// version that is not its workspace's current version and that a
	// newer version of its workspace replaced more than retention before
	// the database's clock.
	Expired(ctx context.Context, after Expired, retention time.Duration, batch int) ([]Expired, error)
	// DeleteVersions deletes those of acct's versions ids that are not
	// their workspace's current version, and answers the object keys of
	// the versions it deleted.
	DeleteVersions(ctx context.Context, acct kernel.AccountID, ids []kernel.ULID) ([]string, error)
	// WorkspaceByID reads acct's workspace id with whether a lock is
	// held on it and by whose run; false when acct lacks it.
	WorkspaceByID(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (Workspace, bool, error)
	// LockStackWorkspaces reads acct's stack's workspaces by name,
	// locking each row FOR UPDATE in that order until the transaction
	// ends.
	LockStackWorkspaces(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]Workspace, error)
	// SearchWorkspaces reads a page of acct's workspaces in scope that in
	// keeps, by Fields; an input they cannot answer is a *search.Invalid.
	SearchWorkspaces(ctx context.Context, acct kernel.AccountID, in search.Input, scope WorkspaceScope) (search.Result[Workspace], error)
	// SuggestWorkspaces lists the values acct's workspaces in scope that
	// in keeps hold, of the fields in names.
	SuggestWorkspaces(ctx context.Context, acct kernel.AccountID, in search.SuggestionsInput, scope WorkspaceScope) (search.Suggestions, error)
}

// Stacks is what the state domain asks of the stacks domain;
// stacksapi.Stacks is one.
type Stacks interface {
	// Hold locks acct's stack id in the context's transaction until it
	// ends, so the stack's delete waits for the caller to commit;
	// stacksapi.ErrNotFound when acct lacks it.
	Hold(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error
	// Get reads acct's stack id; stacksapi.ErrNotFound when acct lacks
	// it.
	Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Stack, error)
	// BySlug reads acct's stack slug; stacksapi.ErrNotFound when acct
	// lacks it.
	BySlug(ctx context.Context, acct kernel.AccountID, slug string) (stacksapi.Stack, error)
	// InSpaces lists every stack of acct in spaces.
	InSpaces(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID) ([]stacksapi.Stack, error)
	// LockForRun reads acct's stack id's settings and locks its row FOR
	// UPDATE in the context's transaction, which waits for every Hold and
	// keeps a run from being created on the stack until it ends;
	// stacksapi.ErrNotFound when acct lacks it.
	LockForRun(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Settings, error)
}

// Objects are the objects of the states store, and the state files
// uploaded for import to the uploads store, as blob_objects records them;
// blobs.Objects is one.
type Objects interface {
	// Put records key's object pending, outside any transaction, and
	// writes size bytes of r under it, sealed, answering the plaintext's
	// size and SHA-256.
	Put(ctx context.Context, store objectstore.Name, key string, r io.Reader, size int64) (objectstore.Object, error)
	// PutSealed is Put, sealed whatever the store, for a state file kept
	// in uploads until it is imported.
	PutSealed(ctx context.Context, store objectstore.Name, key string, r io.Reader, size int64) (objectstore.Object, error)
	// Commit makes key's object live in the transaction on ctx.
	Commit(ctx context.Context, store objectstore.Name, key string) error
	// Open streams key's live object, unsealed.
	Open(ctx context.Context, store objectstore.Name, key string) (io.ReadCloser, error)
	// LockLive locks key's live object's row in the transaction on ctx
	// and answers its plaintext's size and SHA-256, so one import alone
	// consumes an upload; objectstore.ErrNotFound when key has no live
	// object.
	LockLive(ctx context.Context, store objectstore.Name, key string) (objectstore.Object, error)
	// Delete marks key's object deleting, in the transaction on ctx, so
	// it goes once that commits.
	Delete(ctx context.Context, store objectstore.Name, key string) error
}

// Jobs enqueues a job in the transaction its context carries; a
// queue.Queue is one.
type Jobs interface {
	EnqueueTx(ctx context.Context, k queue.Kind, payload any, opts ...queue.Option) (int64, error)
}

// Deps are what the service takes: DB, which it opens its transactions
// on; Store; Stacks, which holds a stack while its workspace is written,
// locks one an import or a rollback writes and names the stacks a
// workspace search reads; Authz, which names the spaces a caller may
// read; Objects, which hold each version's object; Jobs, which enqueues a
// deleted stack's purge; Runs, which lists the runs under way on a stack
// an import or a rollback writes; Ends, which tells retention the runs
// that have not ended; Retention, state.noncurrent_retention, how long a
// version is kept once a newer one replaces it, 0 for ever; and Now, the
// clock an import's time is read from, time.Now when nil.
type Deps struct {
	DB        tx.Beginner
	Store     Store
	Stacks    Stacks
	Authz     Authorizer
	Objects   Objects
	Jobs      Jobs
	Runs      runsapi.StackRuns
	Ends      runsapi.RunEnds
	Retention time.Duration
	Now       func() time.Time
}

// Service is the state domain's core.
type Service struct {
	db        tx.Beginner
	store     Store
	stacks    Stacks
	authz     Authorizer
	objects   Objects
	jobs      Jobs
	runs      runsapi.StackRuns
	ends      runsapi.RunEnds
	retention time.Duration
	now       func() time.Time
}

// New returns the service over d.
func New(d Deps) *Service {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	return &Service{
		db: d.DB, store: d.Store, stacks: d.Stacks, authz: d.Authz, objects: d.Objects,
		jobs: d.Jobs, runs: d.Runs, ends: d.Ends, retention: d.Retention, now: now,
	}
}

// Workspace holds acct's stack and makes its workspace name exist, both
// in the context's transaction, so a lock or version the caller writes
// there names a stack whose delete waits for it to commit and then
// deletes them with it. It answers ErrNoTransaction outside a transaction,
// ErrWorkspaceName for a name the table refuses, and stacksapi.ErrNotFound
// when acct lacks the stack, writing nothing.
func (s *Service) Workspace(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, name string) error {
	if !tx.In(ctx) {
		return ErrNoTransaction
	}
	if len(name) > MaxWorkspaceName || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return fmt.Errorf("%w: %d bytes", ErrWorkspaceName, len(name))
	}
	if err := s.stacks.Hold(ctx, acct, stack); err != nil {
		return err //nolint:wrapcheck // the stacks domain names the hold
	}
	return s.store.OpenWorkspace(ctx, acct, stack, name) //nolint:wrapcheck // the store names it
}
