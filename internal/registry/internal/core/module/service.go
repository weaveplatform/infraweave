package module

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// DefaultWorkflowTool is the workflow tool of a module created without
// one: OpenTofu is a preset the console's wizard sends, not the API's
// default.
//
// ref: decision 0014 § "Modules"
const DefaultWorkflowTool = "TERRAFORM_FOSS"

// Deps are what the service is constructed over: the store, the database
// a write's transaction begins on, the access domain's spaces, which a
// module holds while it is written, and its authorizer, the workers
// domain's pools, which a module holds while it names one, and their
// metadata, which a space move weighs, the stacks domain's fence on the
// ID a stack and a module share, the domains that hear of each module
// write in its transaction, and the clock, time.Now when nil.
type Deps struct {
	Store        port.Store
	DB           tx.Beginner
	Spaces       accessapi.Spaces
	Authz        accessapi.Authorizer
	Pools        workersapi.Pools
	PoolMetadata workersapi.PoolMetadataReader
	StackIDs     stacksapi.StackIDs
	Changes      []Changes
	// Versions deletes a deleted module's version archives; none are
	// kept when nil.
	Versions Versions
	// Runs deletes a deleted module's runs and refuses the deletion while
	// one of them is under way; none are deleted when nil.
	Runs runsapi.ModuleRuns
	Now  func() time.Time
}

// Versions deletes the archives of a module's versions, in the
// transaction that deletes the module; the version service is one.
type Versions interface {
	DeleteArchives(ctx context.Context, acct kernel.AccountID, module kernel.ULID) error
}

// Changes hears of a module's write, its create, update or delete, in the
// write's transaction; configapi.ModuleChanges is one.
type Changes interface {
	ModuleChanged(ctx context.Context, acct kernel.AccountID, module kernel.ULID) error
}

// Service is the registry's module logic. Every write runs in one
// transaction that holds the space the module names, so no delete or
// move of the space removes it first.
type Service struct {
	store    port.Store
	db       tx.Beginner
	spaces   accessapi.Spaces
	authz    accessapi.Authorizer
	pools    workersapi.Pools
	metadata workersapi.PoolMetadataReader
	stackIDs stacksapi.StackIDs
	changes  []Changes
	guards   []Guard // nil until Guard
	// integrations is nil until BindIntegrations, and refuses every
	// integration a write names until then.
	integrations registryapi.ModuleIntegrations
	// sources reads a module's repository; nil until BindSources.
	sources registryapi.ModuleSources
	// requests reads a module's open pull requests; nil, for none, until
	// BindPullRequests.
	requests registryapi.PullRequestReader
	// tags reads the tags of modules' repositories; nil, for none, until
	// BindRepositoryTags.
	tags     registryapi.RepositoryTagReader
	versions Versions
	runs     runsapi.ModuleRuns
	events   stacksapi.EventIntegrations
	deletes  registryapi.ModuleDeletes
	// accountShares writes a module's account shares; nil until
	// BindAccountShares, and writes none until then.
	accountShares AccountShares
	now           func() time.Time
}

// New returns the service over d.
func New(d Deps) *Service {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	return &Service{
		store: d.Store, db: d.DB, spaces: d.Spaces, authz: d.Authz, pools: d.Pools,
		metadata: d.PoolMetadata, stackIDs: d.StackIDs, changes: d.Changes, versions: d.Versions, runs: d.Runs, now: now,
	}
}

// Denied is an action the caller may not perform where the request acts.
type Denied struct{ Action accessapi.Action }

func (d *Denied) Error() string { return fmt.Sprintf("you may not perform %s here", d.Action) }

// Missing is an entity a request names that the account lacks or the
// caller cannot read, which answers as one that does not exist: a space
// or a module, by Kind.
type Missing struct{ Kind, ID string }

func (m *Missing) Error() string { return fmt.Sprintf("registry: no %s %q", m.Kind, m.ID) }

// Settings are a module's writable settings. A nil pointer is a setting
// the request leaves out, which a create sets to its default.
type Settings struct {
	Branch         string
	Space          string
	Labels         []string
	Description    *string
	ProjectRoot    *string
	SparsePaths    []string
	Administrative *bool
	GithubDeploy   *bool
	Disabled       *bool
	LocalPreview   *bool
	Protected      *bool
	RunnerImage    *string
	SkipVendor     *bool
	WorkflowTool   *string
	WorkerPool     *string
	// SharedAccounts are the subdomains of the accounts the module is
	// shared to, the account side of its shares; nil keeps them.
	SharedAccounts *[]string
}

// CreateInput is a module's create: its repository and how it is named,
// and the settings it starts with. Space is the top-level space, which
// Settings.Space overrides.
type CreateInput struct {
	Name              string
	TerraformProvider string
	Namespace         string
	Provider          string
	Repository        string
	RepositoryURL     *string
	Space             string
	VCSIntegration    *string
	Settings          Settings
}

// SpaceOf is the space of acct's module slug, which the access domain's
// middleware decides a module's operations on; accessapi.ErrNoSubject
// when acct lacks it.
func (s *Service) SpaceOf(ctx context.Context, acct kernel.AccountID, slug string) (kernel.ULID, error) {
	m, err := s.store.BySlug(ctx, acct, slug, port.NoLock)
	if errors.Is(err, port.ErrNotFound) {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	return m.Space, err //nolint:wrapcheck // the store names the read
}

// Module reads acct's module slug.
func (s *Service) Module(ctx context.Context, acct kernel.AccountID, slug string) (port.Module, error) {
	m, err := s.store.BySlug(ctx, acct, slug, port.NoLock)
	if errors.Is(err, port.ErrNotFound) {
		return port.Module{}, &Missing{Kind: "module", ID: slug}
	}
	return m, err //nolint:wrapcheck // the store names the read
}

// Create creates a module of p's account from in. Its space is
// Settings.Space, else Space, else the account's top space: the route
// decides nothing, since the space is named in either place or in
// neither, so MODULE_CREATE is decided here on the space resolved.
//
// ref: Spacelift as observed, 2026-12-20: updateInput.space wins
func (s *Service) Create(ctx context.Context, p kernel.Principal, in CreateInput) (port.Module, error) {
	id, err := Identify(in.Repository, in.Name, in.TerraformProvider)
	if err != nil {
		return port.Module{}, err
	}
	slug := in.Settings.Space
	if slug == "" {
		slug = in.Space
	}
	draft := func(ctx context.Context) (port.Module, error) {
		space, err := s.space(ctx, p, slug)
		if err != nil {
			return port.Module{}, err
		}
		if err := s.require(ctx, p, accessapi.ActionModuleCreate, space); err != nil {
			return port.Module{}, err
		}
		now := s.now()
		m := port.Module{
			Account: p.AccountID, ID: kernel.NewULID(), Slug: id.ID, Name: id.Name,
			TerraformProvider: id.Provider, Space: space, Provider: in.Provider,
			Namespace: in.Namespace, Repository: in.Repository, RepositoryURL: in.RepositoryURL,
			WorkflowTool: DefaultWorkflowTool, GithubDeploy: true,
			Version: 1, CreatedAt: now, UpdatedAt: now,
		}
		apply(&m, in.Settings)
		return m, nil
	}
	// The branch is resolved through the integration the create binds,
	// once the caller may create in the space and bind it, so no caller
	// reads a repository through an integration its space does not reach.
	m, err := draft(ctx)
	if err != nil {
		return port.Module{}, err
	}
	if err := s.bindIntegration(ctx, &m, in.VCSIntegration); err != nil {
		return port.Module{}, err
	}
	head, err := s.checkBranch(ctx, m, "/updateInput/branch")
	if err != nil {
		return port.Module{}, err
	}
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		var err error
		if m, err = draft(ctx); err != nil {
			return err
		}
		if err := s.bindPool(ctx, &m, in.Settings.WorkerPool, "/updateInput/workerPool"); err != nil {
			return err
		}
		if err := s.bindIntegration(ctx, &m, in.VCSIntegration); err != nil {
			return err
		}
		m.TrackedCommit = head
		if err := s.reserve(ctx, m); err != nil {
			return err
		}
		if err := s.store.Create(ctx, m); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if err := s.shareAccounts(ctx, p, m, in.Settings.SharedAccounts, "/updateInput/sharedAccounts"); err != nil {
			return err
		}
		if err := s.changed(ctx, m.Account, m.ID); err != nil {
			return err
		}
		return audit.Change(ctx, p, audit.ModuleCreate, resource(m)) //nolint:wrapcheck // the trail names the write
	})
	return m, err //nolint:wrapcheck // each step in the transaction names itself
}

// apply writes the settings in names onto m, leaving each one in leaves
// out as m has it.
func apply(m *port.Module, in Settings) {
	m.Branch = in.Branch
	m.Labels = sortedLabels(in.Labels)
	m.Description, m.ProjectRoot, m.RunnerImage = in.Description, in.ProjectRoot, in.RunnerImage
	m.SparsePaths = in.SparsePaths
	set := func(dst *bool, v *bool) {
		if v != nil {
			*dst = *v
		}
	}
	set(&m.Administrative, in.Administrative)
	set(&m.GithubDeploy, in.GithubDeploy)
	set(&m.Disabled, in.Disabled)
	set(&m.LocalPreview, in.LocalPreview)
	set(&m.Protected, in.Protected)
	set(&m.SkipVendor, in.SkipVendor)
	if in.WorkflowTool != nil {
		m.WorkflowTool = *in.WorkflowTool
	}
}

// sortedLabels is labels sorted and without repeats, as a module answers
// them.
func sortedLabels(labels []string) []string {
	out := slices.Clone(labels)
	slices.Sort(out)
	out = slices.Compact(out)
	if out == nil {
		out = []string{}
	}
	return out
}

// space is the ID of the space slug, the top space when it is empty, held
// in the module's transaction; a space p cannot read is a *Missing.
func (s *Service) space(ctx context.Context, p kernel.Principal, slug string) (kernel.ULID, error) {
	id := p.AccountID.ULID
	if slug != "" {
		var err error
		if id, err = s.spaces.Find(ctx, p.AccountID, slug); errors.Is(err, accessapi.ErrNoSpace) {
			return kernel.ULID{}, &Missing{Kind: "space", ID: slug}
		} else if err != nil {
			return kernel.ULID{}, err //nolint:wrapcheck // the access domain names the read
		}
	}
	read, err := s.authz.Authorize(ctx, p, accessapi.ActionSpaceRead, id)
	switch {
	case err != nil:
		return kernel.ULID{}, err //nolint:wrapcheck // the snapshot's read names itself
	case !read:
		return kernel.ULID{}, &Missing{Kind: "space", ID: slug}
	}
	if err := s.spaces.Hold(ctx, p.AccountID, id); errors.Is(err, accessapi.ErrNoSpace) {
		return kernel.ULID{}, &Missing{Kind: "space", ID: slug}
	} else if err != nil {
		return kernel.ULID{}, err //nolint:wrapcheck // the access domain names the lock
	}
	return id, nil
}

// require refuses p action in space, as a *Denied.
func (s *Service) require(ctx context.Context, p kernel.Principal, action accessapi.Action, space kernel.ULID) error {
	ok, err := s.authz.Authorize(ctx, p, action, space)
	switch {
	case err != nil:
		return err //nolint:wrapcheck // the snapshot's read names itself
	case !ok:
		return &Denied{Action: action}
	}
	return nil
}

// resource is m as an audit entry names it.
func resource(m port.Module) kernel.AuditResource {
	return audit.Resource("MODULE", m.ID, m.Slug, m.Name)
}

// changed tells every domain that hears of module writes of acct's module
// id's write, in its transaction.
func (s *Service) changed(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error {
	for _, c := range s.changes {
		if err := c.ModuleChanged(ctx, acct, id); err != nil {
			return err //nolint:wrapcheck // each domain names its change
		}
	}
	return nil
}
