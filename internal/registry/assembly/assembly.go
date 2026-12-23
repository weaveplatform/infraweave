package assembly

import (
	"context"
	"errors"
	"fmt"
	nethttp "net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/http"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/adapters/protocol"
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
	// Features decides whether a caller of the module registry protocol
	// has modules; nil admits every caller.
	Features featuresapi.Options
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
	// RunViews renders the runs a module's local preview starts; the
	// preview is refused as unavailable while it is nil.
	RunViews runsapi.ModuleRunViews
	// Fetch fetches a pushed version's tarball, FetchClient's for the
	// settings; a push is refused as unavailable while it is nil. Its
	// redirects are followed to https URLs alone.
	Fetch *nethttp.Client
}

// Objects is the object store a version's archive is kept in and signed
// for download from; blobs.Objects is one.
type Objects interface {
	version.Objects
	version.Uploads
	protocol.Signer
}

// Settings are the registry's settings, under registry in the
// configuration file.
type Settings struct {
	Modules  ModuleSettings   `mapstructure:"modules"`
	Download DownloadSettings `mapstructure:"download"`
}

// DownloadSettings are the settings of a module version's download.
type DownloadSettings struct {
	// URLTTL is how long the signed URL a download answers lives.
	URLTTL time.Duration `mapstructure:"url_ttl"`
}

// ModuleSettings are the settings of module versions.
type ModuleSettings struct {
	// MaxArchiveSize bounds a version's fetched tree and its archive, in
	// bytes, and a pushed version's tarball.
	MaxArchiveSize int64 `mapstructure:"max_archive_size"`
	// CAFile is a PEM file of certificate authorities a pushed version's
	// tarball fetch trusts beside the system's, read at start; empty for
	// the system's alone.
	CAFile string `mapstructure:"ca_file"`
	// FetchTimeout bounds a pushed version's tarball fetch, 30 seconds;
	// no configuration key sets it.
	FetchTimeout time.Duration `mapstructure:"-"`
}

// DefaultSettings bound a version's archive at 64 MiB and sign a
// download's URL for 10 minutes.
//
// ref: decision 0014 § "Archive", § "Signed file URLs"
func DefaultSettings() Settings {
	return Settings{
		Modules:  ModuleSettings{MaxArchiveSize: 64 << 20, FetchTimeout: version.DefaultFetchTimeout},
		Download: DownloadSettings{URLTTL: 10 * time.Minute},
	}
}

// ErrConfig reports a registry setting the server could not start with.
var ErrConfig = errors.New("invalid registry configuration")

// Validate rejects a largest archive of 0 bytes or below and a download
// URL lifetime that is not positive.
func (s Settings) Validate() error {
	if s.Modules.MaxArchiveSize <= 0 {
		return fmt.Errorf("%w: registry.modules.max_archive_size %d is not above 0", ErrConfig, s.Modules.MaxArchiveSize)
	}
	if s.Download.URLTTL <= 0 {
		return fmt.Errorf("%w: registry.download.url_ttl %s is not above 0", ErrConfig, s.Download.URLTTL)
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
	// protocol serves the module registry protocol.
	protocol *protocol.Handler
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
	if d.Objects != nil {
		vd.Uploads = d.Objects
	}
	if d.Fetch != nil {
		fetch := *d.Fetch
		fetch.CheckRedirect = httpsRedirects
		vd.Fetch, vd.FetchTimeout = &fetch, d.Settings.Modules.FetchTimeout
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
		protocol: protocol.New(protocol.Deps{
			Store: store, Accounts: d.Accounts, Authz: d.Authz, Signer: d.Objects,
			URLTTL: d.Settings.Download.URLTTL, Features: d.Features,
		}),
		api: http.New(svc, d.Authz, d.Spaces, d.Accounts, http.Attached{
			Contexts: d.Contexts, Environment: d.Environment, Policies: d.Policies,
			Integrations: d.Integrations,
		}, Host(d.PublicURL)).WithKeys(keys).WithProviders(prov).WithVersions(ver).WithRunViews(d.RunViews),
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

// Host is the registry host of the public URL u, its port included unless
// it is 443, which Terraform and OpenTofu leave out of a host they
// normalize; empty for a URL that does not parse.
func Host(u string) string {
	parsed, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(parsed.Host, ":443")
}

// ModulesBase is the base path of the module registry protocol.
//
// ref: decision 0014 § "Routes and packages"
const ModulesBase = protocol.Base

// VersionsPattern is the module registry protocol's route of a
// module's versions.
const VersionsPattern = protocol.VersionsPattern

// DownloadPattern is the module registry protocol's route of a module
// version's download.
const DownloadPattern = protocol.DownloadPattern

// OtherPattern is the module registry protocol's route of every other
// path under ModulesBase.
const OtherPattern = protocol.OtherPattern

// BindRuns makes runs the reader of a run principal's run, which the
// module registry protocol reads a module-owned run's space through.
func (d *Domain) BindRuns(runs accessapi.Runs) { d.protocol.BindRuns(runs) }

// Routes mounts the module registry protocol on r, the API listener's
// router; a nil domain mounts nothing.
func (d *Domain) Routes(r chi.Router) {
	if d != nil {
		d.protocol.Routes(r)
	}
}

// Discovery is the domain's entries of the service discovery document,
// each protocol's name and its path on the listener, which internal/app
// serves under the public URL.
//
// ref: decision 0014 § "Host and discovery"
func (*Domain) Discovery() map[string]string {
	return map[string]string{"modules.v1": ModulesBase}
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
