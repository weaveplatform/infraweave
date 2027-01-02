package stacks

import (
	"context"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	stackshttp "github.com/weaveplatform/infraweave/internal/stacks/adapters/http"
	"github.com/weaveplatform/infraweave/internal/stacks/adapters/postgres"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/dependency"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
	vendorsapi "github.com/weaveplatform/infraweave/internal/vendors/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// Stream is the stacks domain's migration stream.
func Stream() migrate.Stream { return postgres.Stream() }

// Held are the stacks columns that hold other domains' rows, for the
// nightly orphan count.
func Held() []integrity.Held { return postgres.Held() }

// Keys are the stacks rows other domains hold, for the nightly orphan
// count.
func Keys() []integrity.Key { return postgres.Keys() }

// Entity is the kind of entity the access domain's middleware finds a
// stack's space for, as the API's x-infraweave-subject names it, and
// BindingEntity the kind it finds a stack binding's stack's space for.
// DependencyEntity and ReferenceEntity are a stack dependency and one of
// its references, each found in its dependant's space.
const (
	Entity           = "stack"
	BindingEntity    = "stack_role_binding"
	DependencyEntity = "stack_dependency"
	ReferenceEntity  = "stack_dependency_reference"
)

// Deps are what the stacks domain takes from the platform and the access,
// workers and vendors domains: the database, the spaces a stack lives in
// and holds, the authorizer that decides the checks beyond each route's
// and a stack's allowedActions, the stacks' role bindings and the grants
// that reach a space for them, the worker pools a stack names, the
// outbox its writes append StackChanged to, and the version catalogue a
// Terragrunt stack's effective versions are read from.
type Deps struct {
	DB       postgres.DB
	Spaces   accessapi.Spaces
	Authz    accessapi.Authorizer
	Bindings accessapi.Bindings
	Grants   accessapi.Grants
	Pools    workersapi.Pools
	Events   *outbox.Outbox
	Catalog  vendorsapi.Catalog
	Now      func() time.Time
}

// Domain is the stacks domain, constructed once per process.
type Domain struct {
	stacks *stack.Service
	graph  *dependency.Service
	store  *postgres.Store
	deps   *postgres.Dependencies
	api    stackshttp.Server
}

// New constructs the domain on d.
func New(d Deps) *Domain {
	store, deps := postgres.New(d.DB), postgres.NewDependencies(d.DB)
	svc := stack.New(stack.Deps{
		Store: store, DB: d.DB, Spaces: d.Spaces, Authz: d.Authz, Bindings: d.Bindings,
		Grants: d.Grants, Pools: d.Pools, Users: store, Dependants: deps, Events: d.Events, Now: d.Now,
	})
	graph := dependency.New(dependency.Deps{Store: deps, DB: d.DB, Stacks: svc, Authz: d.Authz})
	return &Domain{
		stacks: svc, graph: graph, store: store, deps: deps,
		api: stackshttp.New(svc, graph, d.Authz, d.Spaces, d.Catalog),
	}
}

// PurgeBatch is how many stacks one statement of Purge deletes, so no
// transaction holds an account's every stack and its rows at once.
const PurgeBatch = 500

// Purge deletes the deleted account acct's stacks, with their hooks,
// labels, stars and dependencies, PurgeBatch at a time. internal/app runs it for each
// accessapi.Deleted; a purge stopped part way keeps what it deleted, and
// running it again finishes.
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
	return kinds.Register(stacksapi.ChangedKind, stacksapi.ChangedVersion, stacksapi.ChangedSchema)
}

// Stacks is what other domains call of this one.
func (d *Domain) Stacks() stacksapi.Stacks { return d.stacks }

// Deletes is the stack delete a domain above this one decides on itself,
// such as a scheduled delete.
func (d *Domain) Deletes() stacksapi.StackDeletes { return d.stacks }

// Dependencies reads the account's stack dependency graph for the
// domains above stacks: a stack's upstreams and dependants, and the
// transitive closure either way, in the caller's transaction.
func (d *Domain) Dependencies() stacksapi.StackDependencies { return d.deps }

// Surfaces are the expression surfaces the domain owns: the
// output-reference surface, whose expressions reshape the upstream output
// a dependency reference hands its dependant.
//
// ref: decision 0024 § "Who declares a surface"
func (d *Domain) Surfaces() []expr.Surface { return []expr.Surface{d.graph.Surface()} }

// BindExpressions binds the registry a dependency reference's expression
// is checked with when it is saved, which internal/app builds from every
// domain's surfaces, this domain's among them; until then a reference
// with an expression is refused.
func (d *Domain) BindExpressions(r *expr.Registry) { d.graph.BindExpressions(r) }

// DependencySpaceOf finds a stack dependency's dependant's space by the
// dependency's ID, which internal/app registers with the access domain
// for DependencyEntity.
func (d *Domain) DependencySpaceOf() accessapi.SpaceOf { return d.graph.SpaceOf }

// ReferenceSpaceOf finds a dependency reference's dependant's space by
// the reference's ID, which internal/app registers with the access domain
// for ReferenceEntity.
func (d *Domain) ReferenceSpaceOf() accessapi.SpaceOf { return d.graph.ReferenceSpaceOf }

// PoolUsers reads the stacks that select each pool as a caller may read
// them, which internal/app binds into the workers domain's pool
// projections.
func (d *Domain) PoolUsers() workersapi.Users { return d.stacks }

// ClaimTargets supplies nonblocking assignment fences in the caller transaction.
func (d *Domain) ClaimTargets() stacksapi.ClaimTargets { return d.stacks }

// PolicySnapshots supplies account-owned settings, labels and actual state.
func (d *Domain) PolicySnapshots() stacksapi.PolicySnapshots { return d.stacks }

// AttachmentTargets provides the bounded stack-owned preview query.
func (d *Domain) AttachmentTargets() stacksapi.AttachmentTargets { return d.store }

// GuardStacks registers another domain's stacksapi.StackGuard, which
// every later stack move and delete asks.
func (d *Domain) GuardStacks(g stacksapi.StackGuard) { d.stacks.Guard(g) }

// BindSources binds the vcs domain's resolver of a stack's refs, which
// the commit operations reach the stack's repository through.
func (d *Domain) BindSources(src stacksapi.StackSources) { d.stacks.BindSources(src) }

// BindIntegrations binds the vcs domain's check of the VCS integration a
// stack's write names.
func (d *Domain) BindIntegrations(in stacksapi.StackIntegrations) {
	d.stacks.BindIntegrations(in)
}

// BindDestroyer binds the runs domain's creation of a stack's destroy
// run, a back edge internal/app binds after it constructs that domain;
// until then a delete with destroyResources is refused.
func (d *Domain) BindDestroyer(x stacksapi.StackDestroyer) { d.stacks.BindDestroyer(x) }

// BindManagedState binds the state domain's opening of a new stack's
// default workspace, a back edge internal/app binds after it constructs
// that domain; until then a stack whose state infraweave keeps is created
// with none.
func (d *Domain) BindManagedState(m stacksapi.ManagedState) { d.stacks.BindManagedState(m) }

// BindConfiguration binds the configuration domain's reader of a stack's
// contexts and config elements, a back edge internal/app binds after it
// constructs that domain; until then a stack has neither.
func (d *Domain) BindConfiguration(c stacksapi.StackConfiguration) {
	d.api.BindConfiguration(c)
}

// BindCloudAttachments binds the cloud domain's reader of each stack's AWS
// and Azure integration attachments, a back edge internal/app binds after it
// constructs that domain; until then a stack lists none.
func (d *Domain) BindCloudAttachments(a stacksapi.StackCloudAttachments) {
	d.api.BindCloudAttachments(a)
}

// BindCredentials binds the cloud domain's reader of the computed
// variables each stack's runs receive their cloud credentials in, a back
// edge internal/app binds after it constructs that domain; until then a
// stack's runtimeConfig lists none.
func (d *Domain) BindCredentials(c stacksapi.StackCredentials) { d.api.BindCredentials(c) }

// BindPolicies binds readable policy attachments after policies construction.
func (d *Domain) BindPolicies(p stacksapi.StackPolicies) { d.api.BindPolicies(p) }

// SetStackStatus binds the runs domain's reader of the run blocking each
// stack, a back edge internal/app binds after it constructs that domain;
// until then no run blocks a stack.
func (d *Domain) SetStackStatus(s stacksapi.StackStatus) { d.api.SetStackStatus(s) }

// BindStateRollbacks binds the state domain's reader of which stacks are
// rolled back, a back edge internal/app binds after it constructs that
// domain; until then no stack answers isStateRollback.
func (d *Domain) BindStateRollbacks(r stacksapi.StateRollbacks) { d.api.BindStateRollbacks(r) }

// BindSchedules binds the schedules domain's reader of each stack's
// scheduled runs, tasks and deletes, a back edge internal/app binds after
// it constructs that domain; until then a stack lists none.
func (d *Domain) BindSchedules(s stacksapi.StackSchedules) { d.api.BindSchedules(s) }

// BindModuleVersions binds the registry domain's reader of the module
// versions each stack uses, a back edge internal/app binds after it
// constructs that domain.
func (d *Domain) BindModuleVersions(m stacksapi.ModuleVersionsUsed) { d.api.BindModuleVersions(m) }

// BindEventIntegrations binds the events domain's webhooks and chat channels of
// stacks, which a stack's integrations show.
func (d *Domain) BindEventIntegrations(w stacksapi.EventIntegrations) { d.api.BindEventIntegrations(w) }

// BindNotificationCounts binds the events domain's count of each stack's
// open notifications, a back edge internal/app binds after it constructs
// that domain; until then a stack answers none.
func (d *Domain) BindNotificationCounts(n kernel.NotificationCounts) { d.api.BindNotificationCounts(n) }

// BindRepositoryTags binds the vcs domain's reader of the tags of stacks'
// repositories, a back edge internal/app binds after it constructs that
// domain; until then a stack lists none.
func (d *Domain) BindRepositoryTags(r stacksapi.RepositoryTagReader) { d.api.BindRepositoryTags(r) }

// BindPullRequests binds the VCS request history reader after construction.
func (d *Domain) BindPullRequests(r stacksapi.PullRequestReader) { d.api.BindPullRequests(r) }

// SpaceGuard is the domain's say in the access domain's space deletes and
// moves, which internal/app registers there.
func (d *Domain) SpaceGuard() accessapi.SpaceGuard { return d.stacks }

// PoolGuard is the domain's say in the workers domain's pool deletes and
// moves, which internal/app registers there.
func (d *Domain) PoolGuard() workersapi.PoolGuard { return d.stacks }

// StackIDs is the domain's fence on the ID a stack and a module share,
// which internal/app hands the registry.
func (d *Domain) StackIDs() stacksapi.StackIDs { return d.stacks }

// BindModuleIDs binds the registry's ModuleIDs, which a stack's create
// asks whether a module holds its slug.
func (d *Domain) BindModuleIDs(m stacksapi.ModuleIDs) { d.stacks.BindModuleIDs(m) }

// BindPoolModules binds the registry's reads of the modules that run on
// private worker pools, which a pool's users list beside its stacks.
func (d *Domain) BindPoolModules(m stacksapi.PoolModules) { d.stacks.BindPoolModules(m) }

// BindModuleStars binds the registry's star on a module, which a star on
// an ID that names no stack sets.
func (d *Domain) BindModuleStars(m stacksapi.ModuleStars) { d.stacks.BindModuleStars(m) }

// SpaceOf finds a stack's space by its slug, which internal/app registers
// with the access domain for Entity.
func (d *Domain) SpaceOf() accessapi.SpaceOf { return d.stacks.SpaceOf }

// BindingSpaceOf finds the space of a stack binding's stack by the
// binding's ID, which internal/app registers with the access domain for
// BindingEntity.
func (d *Domain) BindingSpaceOf() accessapi.SpaceOf { return d.stacks.BindingSpaceOf }

// StacksAPI is the domain's partial of the API's strict server, which
// internal/app embeds under this alias.
type StacksAPI = stackshttp.Server

// API is the domain's partial of the API's strict server; a nil domain's
// is the zero partial, for tests that construct none.
func (d *Domain) API() StacksAPI {
	if d == nil {
		return StacksAPI{}
	}
	return d.api
}
