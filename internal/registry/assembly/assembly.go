package assembly

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/http"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/gpg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/provider"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// Entity is the kind of the registry's modules, as the access domain's
// subjects name it.
const Entity = "module"

// ProviderEntity is the kind of the registry's Terraform providers, as the
// access domain's subjects name it.
const ProviderEntity = "terraform_provider"

// Stream is the registry domain's migration stream.
func Stream() migrate.Stream { return pg.Stream() }

// SealedColumns are the registry domain's sealed columns.
func SealedColumns() []crypt.Column { return pg.SealedColumns() }

// Deps are what the registry domain takes from the platform and the
// domains below it: the database, the keys its sealed columns are sealed
// under, the access domain's spaces, which a module names and holds, its
// authorizer and its accounts, which name a module's owner, the workers
// domain's pools, which a module names and holds, and their metadata,
// which a space move weighs, the configuration domain's contexts and
// environment and the policies domain's policies, which a module's view
// shows, the ContextChanges and PolicyChanges of those domains, which
// hear of each module write, and the installation's public URL, whose
// host every module's source address starts with.
type Deps struct {
	DB             pg.DB
	Keys           pg.Sealer
	Spaces         accessapi.Spaces
	Authz          accessapi.Authorizer
	Accounts       accessapi.Accounts
	Pools          workersapi.Pools
	PoolMetadata   workersapi.PoolMetadataReader
	StackIDs       stacksapi.StackIDs
	Contexts       configapi.ModuleConfiguration
	Environment    configapi.Environment
	Policies       policyapi.ModulePolicyView
	ContextChanges configapi.ModuleChanges
	PolicyChanges  policyapi.ModuleChanges
	Integrations   cloudapi.ModuleIntegrations
	PublicURL      string
	// Objects is the object store a version's archive is kept in and
	// Queue the job queue its archive job runs on; a release is refused
	// as unavailable while either is nil.
	Objects  Objects
	Queue    *queue.Queue
	Settings Settings
	// Runs creates a version's test runs, each checked by RuntimeConfigs
	// and carrying the module's elements Environment resolves; a version
	// with test cases is refused as unavailable while either is nil.
	Runs           runsapi.Creator
	RuntimeConfigs runsapi.RuntimeConfigs
	// ModuleRuns deletes a deleted module's runs and keeps a module one
	// of whose runs is under way.
	ModuleRuns runsapi.ModuleRuns
}

// Objects is the object store a version's archive is kept in;
// blobs.Objects is one.
type Objects = version.Objects

// Settings are the registry's settings, under registry in the
// configuration file.
type Settings struct {
	Modules ModuleSettings `mapstructure:"modules"`
}

// ModuleSettings are the settings of module versions.
type ModuleSettings struct {
	// MaxArchiveSize bounds a version's fetched tree and its archive, in
	// bytes.
	MaxArchiveSize int64 `mapstructure:"max_archive_size"`
}

// DefaultSettings bound a version's archive at 64 MiB.
//
// ref: decision 0014 § "Archive"
func DefaultSettings() Settings {
	return Settings{Modules: ModuleSettings{MaxArchiveSize: 64 << 20}}
}

// ErrConfig reports a registry setting the server could not start with.
var ErrConfig = errors.New("invalid registry configuration")

// Validate rejects a largest archive of 0 bytes or below.
func (s Settings) Validate() error {
	if s.Modules.MaxArchiveSize <= 0 {
		return fmt.Errorf("%w: registry.modules.max_archive_size %d is not above 0", ErrConfig, s.Modules.MaxArchiveSize)
	}
	return nil
}

// Domain is the registry domain, constructed once per process.
type Domain struct {
	svc   *module.Service
	keys  *gpg.Service
	prov  *provider.Service
	ver   *version.Service
	store *pg.Store
	api   http.Server
	// contexts and environment resolve a module's elements for its runs.
	contexts    configapi.ModuleConfiguration
	environment configapi.Environment
}

// New constructs the domain on d.
func New(d Deps) *Domain {
	store := pg.New(d.DB, d.Keys)
	vd := version.Deps{
		Store: store, Modules: store, DB: d.DB, Objects: d.Objects,
		MaxArchive: d.Settings.Modules.MaxArchiveSize,
	}
	if d.Queue != nil {
		vd.Jobs = d.Queue
	}
	ver := version.New(vd)
	svc := module.New(module.Deps{
		Store: store, DB: d.DB, Spaces: d.Spaces, Authz: d.Authz, Pools: d.Pools,
		PoolMetadata: d.PoolMetadata, StackIDs: d.StackIDs, Changes: changes(d), Versions: ver, Runs: d.ModuleRuns,
	})
	keys := gpg.New(store, d.DB, nil)
	prov := provider.New(provider.Deps{Store: store, DB: d.DB, Spaces: d.Spaces, Authz: d.Authz})
	owners := moduleOwners{store: store, svc: svc, contexts: d.Contexts, environment: d.Environment}
	td := version.TestRunDeps{Creator: d.Runs, Runtime: d.RuntimeConfigs, Elements: owners.elements}
	if d.Runs == nil || d.RuntimeConfigs == nil {
		td = version.TestRunDeps{}
	}
	ver.BindTestRuns(td)
	return &Domain{
		svc: svc, keys: keys, prov: prov, ver: ver, store: store, contexts: d.Contexts, environment: d.Environment,
		api: http.New(svc, d.Authz, d.Spaces, d.Accounts, http.Attached{
			Contexts: d.Contexts, Environment: d.Environment, Policies: d.Policies,
			Integrations: d.Integrations,
		}, host(d.PublicURL)).WithKeys(keys).WithProviders(prov).WithVersions(ver),
	}
}

// changes are the domains of d that hear of each module write.
func changes(d Deps) []module.Changes {
	var out []module.Changes
	if d.ContextChanges != nil {
		out = append(out, d.ContextChanges)
	}
	if d.PolicyChanges != nil {
		out = append(out, d.PolicyChanges)
	}
	return out
}

// host is the host of the public URL u, which a module's source address
// starts with; empty for a URL that does not parse.
func host(u string) string {
	parsed, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return parsed.Host
}

// SpaceOf is the space of a module by its ID, the lookup internal/app
// registers for Entity with the access domain.
func (d *Domain) SpaceOf() accessapi.SpaceOf { return d.svc.SpaceOf }

// ProviderSpaceOf is the space of a Terraform provider by its type, the
// lookup internal/app registers for ProviderEntity with the access domain.
func (d *Domain) ProviderSpaceOf() accessapi.SpaceOf { return d.prov.SpaceOf }

// Held are the registry's columns that hold other domains' rows, which
// internal/app counts for orphans.
func Held() []integrity.Held { return pg.Held() }

// Keys are how other domains' columns find the registry's rows, which
// internal/app pairs with their held columns.
func Keys() []integrity.Key { return pg.Keys() }

// PurgeBatch is how many modules, GPG keys or providers one statement of
// Jobs are the registry's job handlers: the archive job, which runs for
// an account whose entitlement includes modules.
func (d *Domain) Jobs() []queue.Registration {
	return []queue.Registration{{
		Kind: version.ArchiveKind, Handler: d.ver.Archive,
		Options: queue.HandlerOptions{Timeout: 10 * time.Minute, Feature: "modules"},
	}}
}

// Purge deletes, so no transaction holds an account's every row at once.
const PurgeBatch = 500

// Purge deletes the deleted account acct's modules, GPG keys and
// Terraform providers. internal/app runs it for each accessapi.Deleted.
func (d *Domain) Purge(ctx context.Context, acct kernel.AccountID) error {
	if err := d.svc.Purge(ctx, acct, PurgeBatch); err != nil {
		return err //nolint:wrapcheck // the store names the purge
	}
	if err := d.keys.Purge(ctx, acct, PurgeBatch); err != nil {
		return err //nolint:wrapcheck // as above
	}
	return d.prov.Purge(ctx, acct, PurgeBatch) //nolint:wrapcheck // as above
}

// TestHook judges each test case of a module version from how its run
// ended, the back edge internal/app binds in the runs domain.
func (d *Domain) TestHook() runsapi.TestHook { return d.ver }

// SpaceGuard is the domain's say in the access domain's space deletes and
// moves, which internal/app registers there.
func (d *Domain) SpaceGuard() accessapi.SpaceGuard { return d.svc.SpaceGuard() }

// ModuleIDs is the domain's side of the ID a stack and a module share,
// which internal/app binds to the stacks domain.
func (d *Domain) ModuleIDs() stacksapi.ModuleIDs { return d.svc }

// ContextAttachments keeps the contexts the configuration domain attaches
// to a module, the back edge internal/app binds in that domain.
func (d *Domain) ContextAttachments() configapi.ModuleAttachments {
	return d.svc.ContextAttachments()
}

// GuardModules binds the configuration, the policies and the cloud
// domains' say in a module's move, which internal/app hands the registry
// after it is constructed.
func (d *Domain) GuardModules(contexts configapi.ModuleGuard, policies policyapi.ModuleGuard, cloud cloudapi.ModuleGuard) {
	d.svc.Guard(contexts, policies, cloud)
}

// PolicyAttachments keeps the policies the policies domain attaches to a
// module, the back edge internal/app binds in that domain.
func (d *Domain) PolicyAttachments() policyapi.ModuleAttachments {
	return d.svc.PolicyAttachments()
}

// CloudAttachments keeps the AWS and Azure integrations the cloud domain
// attaches to a module, the back edge internal/app binds in that domain.
func (d *Domain) CloudAttachments() cloudapi.ModuleAttachments {
	return d.svc.CloudAttachments()
}

// PoolGuard is the domain's say in the workers domain's pool deletes and
// moves, which internal/app registers there, so a pool a module names is
// kept.
func (d *Domain) PoolGuard() workersapi.PoolGuard { return d.svc }

// RegistryAPI is the domain's partial of the API's strict server, which
// internal/app embeds under this alias.
type RegistryAPI = http.Server

// API is the domain's partial of the API's strict server; a nil domain's
// is the zero partial, for tests that construct none.
func (d *Domain) API() RegistryAPI {
	if d == nil {
		return RegistryAPI{}
	}
	return d.api
}

// BindIntegrations binds the vcs domain's check of the integration a
// module's write names, the back edge internal/app binds once that domain
// is constructed.
func (d *Domain) BindIntegrations(i registryapi.ModuleIntegrations) { d.svc.BindIntegrations(i) }

// BindSources binds the vcs domain's reads of a module's repository,
// the back edge internal/app binds once that domain is constructed.
func (d *Domain) BindSources(m registryapi.ModuleSources) {
	d.svc.BindSources(m)
	d.ver.BindSources(m)
}
