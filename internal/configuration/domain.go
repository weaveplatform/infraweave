package configuration

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	configurationhttp "github.com/weaveplatform/infraweave/internal/configuration/adapters/http"
	"github.com/weaveplatform/infraweave/internal/configuration/adapters/postgres"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/configuration/core/contexts"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Stream is the configuration domain's migration stream.
func Stream() migrate.Stream { return postgres.Stream() }

// Held are the configuration columns that hold other domains' rows, for
// the nightly orphan count.
func Held() []integrity.Held { return postgres.Held() }

// Keys are the configuration rows' key columns that other domains' held
// columns name, for the nightly orphan count.
func Keys() []integrity.Key { return postgres.Keys() }

// SealedColumns are the configuration domain's sealed columns.
func SealedColumns() []crypt.Column { return postgres.SealedColumns() }

// The kinds of entity the access domain's middleware finds a space for,
// as the API's x-infraweave-subject names them: a context, in its own
// space, and an attachment, in its stack's.
const (
	Entity           = "context"
	AttachmentEntity = "context_attachment"
)

// Deps are what the configuration domain takes from the platform and the
// domains below it: the database, the keys every element's value is
// sealed under, the spaces a context lives in and holds, the stacks it
// attaches to and holds, the authorizer that decides the checks beyond
// each route's, the outbox its writes append configapi.Changed to, and
// the features domain's options and the account's organization, which
// decide whether a stack's runtime configuration lists the OIDC
// federation token.
type Deps struct {
	DB           postgres.DB
	Keys         postgres.Sealer
	Spaces       accessapi.Spaces
	Stacks       stacksapi.Stacks
	Authz        accessapi.Authorizer
	Events       *outbox.Outbox
	Now          func() time.Time
	Features     featuresapi.Options
	Organization func(context.Context, kernel.AccountID) (kernel.OrganizationID, error)
}

// Domain is the configuration domain, constructed once per process.
type Domain struct {
	svc   *contexts.Service
	store *postgres.Store
	api   configurationhttp.Server
}

// New constructs the domain on d.
func New(d Deps) *Domain {
	store := postgres.New(d.DB, d.Keys)
	svc := contexts.New(contexts.Deps{
		Store: store, DB: d.DB, Spaces: d.Spaces, Stacks: d.Stacks, Authz: d.Authz,
		Events: d.Events, Now: d.Now, Features: d.Features, Organization: d.Organization,
	})
	return &Domain{svc: svc, store: store, api: configurationhttp.New(svc, d.Authz, d.Spaces)}
}

// PurgeBatch is how many rows one statement of Purge deletes, so no
// transaction holds an account's every context and element at once.
const PurgeBatch = 500

// Purge deletes the deleted account acct's contexts, with their config
// elements and attachments, and its stacks' own elements, PurgeBatch rows
// at a time. internal/app runs it for each accessapi.Deleted; a purge
// stopped part way keeps what it deleted, and running it again finishes.
func (d *Domain) Purge(ctx context.Context, acct kernel.AccountID) error {
	for {
		done, err := d.store.Purge(ctx, acct, PurgeBatch)
		if err != nil || done {
			return err //nolint:wrapcheck // the store names the purge
		}
	}
}

// RegisterEvents adds the domain's event kinds to kinds, before the
// scheduler starts.
func RegisterEvents(kinds *outbox.Kinds) error {
	//nolint:wrapcheck // names the kind
	return kinds.Register(configapi.ChangedKind, configapi.ChangedVersion, configapi.ChangedSchema)
}

// Autoattach is the consumer that brings a stack's automatic attachments
// in line with its labels and space after each stacksapi.Changed; every
// replica subscribes it, and the outbox runs each event once.
const Autoattach = "configuration.autoattach"

// Subscribe subscribes the domain's consumers on events.
func (d *Domain) Subscribe(events *outbox.Outbox) error {
	//nolint:wrapcheck // names the consumer
	return events.Subscribe(stacksapi.ChangedKind, Autoattach, stackChanged(d.svc.StackChanged))
}

// stackChanged is the outbox handler that decodes a stacksapi.Changed and
// runs run on its stack; a document that does not decode never will, so
// its job dies at once.
func stackChanged(run func(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) error) outbox.Handler {
	return func(ctx context.Context, ev outbox.Event, _ queue.Job) error {
		var ch stacksapi.Changed
		if err := json.Unmarshal(ev.Document, &ch); err != nil {
			return queue.Permanent(
				fmt.Errorf("%s %s: %w", ev.Kind, ev.ID, err),
			) //nolint:wrapcheck // marks it
		}
		return run(ctx, kernel.AccountID{ULID: ev.Account}, ch.Stack)
	}
}

// Surfaces are the expression surfaces the domain declares: the
// environment's, configapi.Surface.
func (d *Domain) Surfaces() []expr.Surface { return []expr.Surface{d.svc.Surface()} }

// BindExpressions binds the registry a value's templates are checked
// with when it is saved, which internal/app builds from every domain's
// Surfaces before serving.
func (d *Domain) BindExpressions(r *expr.Registry) { d.svc.BindExpressions(r) }

// Environment resolves a stack's environment for a run's spec.
func (d *Domain) Environment() configapi.Environment { return d.svc }

// SpaceGuard is the domain's say in the access domain's space deletes and
// moves, which internal/app registers there.
func (d *Domain) SpaceGuard() accessapi.SpaceGuard { return d.svc.SpaceGuard() }

// StackGuard is the domain's say in the stacks domain's stack deletes and
// moves, which internal/app registers there.
func (d *Domain) StackGuard() stacksapi.StackGuard { return d.svc.StackGuard() }

// ModuleChanges hears of each module write, which internal/app hands the
// registry.
func (d *Domain) ModuleChanges() configapi.ModuleChanges { return d.svc }

// ModuleGuard is the domain's say in a module's move, which internal/app
// hands the registry.
func (d *Domain) ModuleGuard() configapi.ModuleGuard { return d.svc.ModuleGuard() }

// ModuleConfiguration reads the contexts a module's view shows, which
// internal/app hands the registry.
func (d *Domain) ModuleConfiguration() configapi.ModuleConfiguration { return d.svc.ModuleView() }

// BindModules binds the registry's side of a module's attachments, which
// internal/app constructs after this domain.
func (d *Domain) BindModules(m configapi.ModuleAttachments) { d.svc.BindModules(m) }

// Configuration is the stack view's reader of contexts and config
// elements, the back edge internal/app binds in the stacks domain.
func (d *Domain) Configuration() stacksapi.StackConfiguration { return d.svc }

// SpaceOf finds a context's space by its slug, which internal/app
// registers with the access domain for Entity.
func (d *Domain) SpaceOf() accessapi.SpaceOf { return d.svc.SpaceOf }

// AttachmentSpaceOf finds the space of an attachment's stack by the
// attachment's ID, which internal/app registers for AttachmentEntity.
func (d *Domain) AttachmentSpaceOf() accessapi.SpaceOf { return d.svc.AttachmentSpaceOf }

// ConfigurationAPI is the domain's partial of the API's strict server,
// which internal/app embeds under this alias.
type ConfigurationAPI = configurationhttp.Server

// API is the domain's partial of the API's strict server; a nil domain's
// is the zero partial, for tests that construct none.
func (d *Domain) API() ConfigurationAPI {
	if d == nil {
		return ConfigurationAPI{}
	}
	return d.api
}
