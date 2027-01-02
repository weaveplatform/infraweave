package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/state/adapters/backend"
	statehttp "github.com/weaveplatform/infraweave/internal/state/adapters/http"
	"github.com/weaveplatform/infraweave/internal/state/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/state/adapters/urls"
	stateapi "github.com/weaveplatform/infraweave/internal/state/api"
	"github.com/weaveplatform/infraweave/internal/state/core/imports"
	"github.com/weaveplatform/infraweave/internal/state/core/lock"
	"github.com/weaveplatform/infraweave/internal/state/core/port"
	"github.com/weaveplatform/infraweave/internal/state/core/retention"
	"github.com/weaveplatform/infraweave/internal/state/core/signed"
	"github.com/weaveplatform/infraweave/internal/state/core/version"
	"github.com/weaveplatform/infraweave/internal/state/core/workspace"
)

// Stream is the domain's migration stream, which internal/app registers
// after runs'.
func Stream() migrate.Stream { return postgres.Stream() }

// Held are the state columns that hold other domains' rows, for the
// nightly orphan count.
func Held() []integrity.Held { return postgres.Held() }

// Settings are the state domain's, under state in the configuration:
// MaxSize, state.max_size, is the largest state version in bytes a write
// may carry; NoncurrentRetention, state.noncurrent_retention, is how long
// a version is kept once a newer version of its workspace replaces it, a
// duration such as 2160h, where 0 keeps every version.
//
// ref: decision 0010 § "Writing a version"
// ref: decision 0010 § "Rollback, searches and retention"
type Settings struct {
	MaxSize             int64         `mapstructure:"max_size"`
	NoncurrentRetention time.Duration `mapstructure:"noncurrent_retention"`
}

// DefaultSettings bound a state version at 512 MiB and keep a version 90
// days once it is no longer current.
func DefaultSettings() Settings {
	return Settings{MaxSize: version.DefaultMaxSize, NoncurrentRetention: retention.DefaultRetention}
}

// ErrConfig reports a state setting the server could not start with.
var ErrConfig = errors.New("invalid state configuration")

// Validate rejects a state.max_size that is not positive and a negative
// state.noncurrent_retention.
func (s Settings) Validate() error {
	var errs []error
	if s.MaxSize <= 0 {
		errs = append(errs, fmt.Errorf("%w: state.max_size must be positive, got %d", ErrConfig,
			s.MaxSize))
	}
	if s.NoncurrentRetention < 0 {
		errs = append(errs, fmt.Errorf(
			"%w: state.noncurrent_retention must be 0 or more, got %s", ErrConfig,
			s.NoncurrentRetention))
	}
	return errors.Join(errs...)
}

// DB is the database the state domain stores workspaces, locks and
// versions in, and opens its transactions on.
type DB interface {
	tx.Querier
	tx.Beginner
}

// Objects are the objects of the states store, as blob_objects records
// them; blobs.Objects is one.
type Objects = port.Objects

// Deps are what the state domain takes from the platform and the domains
// before it: DB; Stacks, which holds a stack while its workspace is
// written, names a stack by its slug and lists the stacks of the spaces a
// workspace search reads; Access, the runs domain's decision of what a
// run token may do with its stack's state; Runs, the runs domain's list
// of a stack's runs that have not ended, which an import refuses a stack
// with a tracked run, task or destroy run among; Ends, the runs domain's
// answer of which runs have not ended, whose versions retention keeps;
// Authz, the access
// domain's decisions of a caller's actions and of the spaces it may read;
// Objects, which hold each version's object and each upload's; Jobs,
// which enqueues a deleted stack's purge; Keys, which derive the signed
// URLs' keys; PublicURL, server.public_url, and URLTTL,
// objectstore.signed_url_ttl, of the signed URLs; and Settings.
type Deps struct {
	DB        DB
	Stacks    stacksapi.Stacks
	Access    runsapi.StateAccess
	Runs      runsapi.StackRuns
	Ends      runsapi.RunEnds
	Authz     accessapi.Authorizer
	Reader    accessapi.StateReader
	Objects   Objects
	Jobs      port.Jobs
	Keys      signed.Keys
	PublicURL string
	URLTTL    time.Duration
	Settings  Settings
}

// Domain is the state domain.
type Domain struct {
	store      *postgres.Store
	workspaces *workspace.Service
	locks      *lock.Service
	versions   *version.Service
	imports    *imports.Service
	retention  *retention.Service
	backend    *backend.Handler
	urls       urls.Server
}

// New constructs the domain over d.
func New(d Deps) *Domain {
	store := postgres.New(d.DB)
	workspaces := workspace.New(workspace.Deps{Store: store, Stacks: d.Stacks, Authz: d.Authz})
	locks := lock.New(lock.Deps{
		DB: d.DB, Store: store, Stacks: d.Stacks, Workspaces: workspaces,
	})
	versions := version.New(version.Deps{
		DB: d.DB, Store: store, Stacks: d.Stacks, Objects: d.Objects,
	})
	imported := imports.New(imports.Deps{
		DB: d.DB, Store: store, Stacks: d.Stacks, Objects: d.Objects, Runs: d.Runs,
	})
	return &Domain{
		store:      store,
		workspaces: workspaces,
		locks:      locks,
		versions:   versions,
		imports:    imported,
		retention: retention.New(retention.Deps{
			DB: d.DB, Store: store, Objects: d.Objects, Jobs: d.Jobs, Ends: d.Ends,
			Retention: d.Settings.NoncurrentRetention,
		}),
		backend: backend.New(d.Access, d.Reader, d.Stacks, locks, versions, d.Settings.MaxSize),
		urls: urls.New(urls.Deps{
			Uploads: imported, Versions: versions, Stacks: d.Stacks, Authz: d.Authz,
			Signer: signed.New(d.Keys, time.Now), Public: d.PublicURL, TTL: d.URLTTL,
		}),
	}
}

// StateAPI is the domain's partial of the API's strict server, which
// internal/app embeds once: the signed URLs' stateUploadUrl and
// stateDownloadUrl, served by the domain's urls adapter, and the Tofu
// Workspaces operations, stackManagedStateImport,
// stackManagedStateRollback and stackSearchManagedStateVersions, served
// by its http adapter. It forwards each
// operation to its adapter rather than embedding the two, since an
// embedded adapter's methods would sit at the depth of the API's 501
// stubs, which then make each ambiguous.
type StateAPI struct {
	urls       urls.Server
	workspaces statehttp.Server
}

// API is the domain's partial of the API's strict server; a nil domain's
// is the zero partial, for tests that construct none.
func (d *Domain) API() StateAPI {
	if d == nil {
		return StateAPI{}
	}
	return StateAPI{urls: d.urls, workspaces: statehttp.New(statehttp.Deps{
		Workspaces: d.workspaces, Locks: d.locks, Imports: d.imports, Versions: d.versions,
	})}
}

// StateUploadUrl signs a URL to upload a state to.
func (a StateAPI) StateUploadUrl(ctx context.Context, req api.StateUploadUrlRequestObject) (api.StateUploadUrlResponseObject, error) {
	return a.urls.StateUploadUrl(ctx, req) //nolint:wrapcheck // the adapter answers it
}

// StateDownloadUrl signs a URL to download a stack's current state from.
func (a StateAPI) StateDownloadUrl(ctx context.Context, req api.StateDownloadUrlRequestObject) (api.StateDownloadUrlResponseObject, error) {
	return a.urls.StateDownloadUrl(ctx, req) //nolint:wrapcheck // the adapter answers it
}

// SearchTofuWorkspaces searches the workspaces the caller may read.
func (a StateAPI) SearchTofuWorkspaces(ctx context.Context, req api.SearchTofuWorkspacesRequestObject) (api.SearchTofuWorkspacesResponseObject, error) {
	return a.workspaces.SearchTofuWorkspaces(ctx, req) //nolint:wrapcheck // as above
}

// SearchTofuWorkspacesSuggestions suggests the values of the workspaces
// the caller may read.
func (a StateAPI) SearchTofuWorkspacesSuggestions(
	ctx context.Context,
	req api.SearchTofuWorkspacesSuggestionsRequestObject,
) (api.SearchTofuWorkspacesSuggestionsResponseObject, error) {
	return a.workspaces.SearchTofuWorkspacesSuggestions(ctx, req) //nolint:wrapcheck // as above
}

// TofuWorkspaceUnlock releases every lock held on a workspace.
func (a StateAPI) TofuWorkspaceUnlock(ctx context.Context, req api.TofuWorkspaceUnlockRequestObject) (api.TofuWorkspaceUnlockResponseObject, error) {
	return a.workspaces.TofuWorkspaceUnlock(ctx, req) //nolint:wrapcheck // as above
}

// TofuWorkspaceUnlockAll releases every lock held on each workspace of a
// stack.
func (a StateAPI) TofuWorkspaceUnlockAll(ctx context.Context, req api.TofuWorkspaceUnlockAllRequestObject) (api.TofuWorkspaceUnlockAllResponseObject, error) {
	return a.workspaces.TofuWorkspaceUnlockAll(ctx, req) //nolint:wrapcheck // as above
}

// StackManagedStateImport imports an uploaded state file into a stack's
// default workspace.
func (a StateAPI) StackManagedStateImport(ctx context.Context, req api.StackManagedStateImportRequestObject) (api.StackManagedStateImportResponseObject, error) {
	return a.workspaces.StackManagedStateImport(ctx, req) //nolint:wrapcheck // as above
}

// StackManagedStateRollback rolls a stack's default workspace back to an
// earlier version.
func (a StateAPI) StackManagedStateRollback(ctx context.Context, req api.StackManagedStateRollbackRequestObject) (api.StackManagedStateRollbackResponseObject, error) {
	return a.workspaces.StackManagedStateRollback(ctx, req) //nolint:wrapcheck // as above
}

// StackSearchManagedStateVersions searches the versions of a stack's
// default workspace.
func (a StateAPI) StackSearchManagedStateVersions(
	ctx context.Context,
	req api.StackSearchManagedStateVersionsRequestObject,
) (api.StackSearchManagedStateVersionsResponseObject, error) {
	return a.workspaces.StackSearchManagedStateVersions(ctx, req) //nolint:wrapcheck // as above
}

// Versions are what other domains read of a stack's managed state.
func (d *Domain) Versions() stateapi.Versions { return d.versions }

// Entity is the name the access domain resolves a Tofu workspace's space
// by, for an operation whose x-infraweave-subject names it.
//
// ref: decision 0010 § "Storage"
const Entity = "tofu_workspace"

// SpaceOf finds the space of a Tofu workspace's stack by the workspace's
// ID, which internal/app registers with the access domain for Entity.
func (d *Domain) SpaceOf() accessapi.SpaceOf { return d.workspaces.SpaceOf }

// Routes adds the state backend's routes and the signed URLs' to r, the
// API listener's router, under stateapi.BaseURL; on a nil domain, each
// answers 501.
func (d *Domain) Routes(r chi.Router) {
	if d == nil {
		backend.Unserved(r)
		urls.Unserved(r)
		return
	}
	d.backend.Routes(r)
	d.urls.Routes(r)
}

// StackGuard is the domain's guard of a stack's delete, which enqueues
// the purge of its state; internal/app registers it with the stacks
// domain.
func (d *Domain) StackGuard() stacksapi.StackGuard { return d.retention }

// ManagedState is the domain's part in a stack's creation, which
// internal/app binds to the stacks domain, so a stack whose state
// infraweave keeps lists its default workspace from its creation, with
// the state file its creation imports as the first version.
func (d *Domain) ManagedState() stacksapi.ManagedState { return d.imports }

// StateRollbacks is the domain's reader of which stacks are rolled back,
// which internal/app binds to the stacks domain, so a stack answers
// isStateRollback while its default workspace's current version is a
// rollback.
func (d *Domain) StateRollbacks() stacksapi.StateRollbacks { return d.versions }

// StackPurge is the job that purges a deleted stack's state.
var StackPurge = retention.PurgeKind

// Jobs are the domain's job handlers, which the scheduler registers:
// StackPurge's.
func (d *Domain) Jobs() []queue.Registration {
	return []queue.Registration{{Kind: StackPurge, Handler: d.retention.Purged}}
}

// Retention is the periodic task that deletes the versions whose
// retention has passed.
var Retention = retention.RetentionKind

// Cron is the domain's periodic task: Retention, daily, which deletes
// each version that a newer one replaced more than
// state.noncurrent_retention ago, its row and then its object, and logs
// to log how many a pass deleted.
func (d *Domain) Cron(log *slog.Logger) []cron.Task {
	return []cron.Task{{
		Kind:  Retention,
		Every: retention.RetentionEvery,
		Handler: func(ctx context.Context, _ queue.Job) error {
			n, err := d.retention.Retain(ctx)
			if n > 0 {
				log.InfoContext(ctx, "non-current state versions deleted", "versions", n)
			}
			return err //nolint:wrapcheck // the store, the runs domain or blobs names it
		},
	}}
}

// Purge deletes the deleted account acct's state, its versions' objects
// with them, retention.PurgeBatch rows a statement.
func (d *Domain) Purge(ctx context.Context, acct kernel.AccountID) error {
	return d.retention.Purge(ctx, acct, nil) //nolint:wrapcheck // the core names the purge
}

// LockRelease is the consumer that releases a run's locks once its
// run_updated names a terminal state; every replica subscribes it, and the
// outbox runs each event once.
const LockRelease = "state.lock_release"

// Subscribe subscribes the domain's consumers on events.
func (d *Domain) Subscribe(events *outbox.Outbox) error {
	//nolint:wrapcheck // names the consumer
	return events.Subscribe(runsapi.UpdatedKind, LockRelease, runUpdated(d.locks.RunEnded))
}

// runUpdated is the outbox handler that decodes a runsapi.Updated and
// runs end on its run and state; a document that does not decode never
// will, so its job dies at once.
func runUpdated(end func(ctx context.Context, acct kernel.AccountID, run kernel.ULID, st kernel.RunState) error) outbox.Handler {
	return func(ctx context.Context, ev outbox.Event, _ queue.Job) error {
		var u runsapi.Updated
		if err := json.Unmarshal(ev.Document, &u); err != nil {
			return queue.Permanent(
				fmt.Errorf("%s %s: %w", ev.Kind, ev.ID, err),
			) //nolint:wrapcheck // marks it
		}
		return end(ctx, kernel.AccountID{ULID: ev.Account}, u.Run.ID, u.State)
	}
}
