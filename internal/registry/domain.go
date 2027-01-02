package registry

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
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryhttp "github.com/weaveplatform/infraweave/internal/registry/adapters/http"
	"github.com/weaveplatform/infraweave/internal/registry/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/registry/adapters/protocol"
	"github.com/weaveplatform/infraweave/internal/registry/adapters/protocol/filetoken"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/core/consumer"
	"github.com/weaveplatform/infraweave/internal/registry/core/gpg"
	"github.com/weaveplatform/infraweave/internal/registry/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/core/provider"
	"github.com/weaveplatform/infraweave/internal/registry/core/release"
	"github.com/weaveplatform/infraweave/internal/registry/core/sharing"
	"github.com/weaveplatform/infraweave/internal/registry/core/version"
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

// ProviderVersionEntity is the kind of the registry's Terraform provider
// versions, as the access domain's subjects name it.
const ProviderVersionEntity = "terraform_provider_version"

// Stream is the registry domain's migration stream.
func Stream() migrate.Stream { return postgres.Stream() }

// SealedColumns are the registry domain's sealed columns.
func SealedColumns() []crypt.Column { return postgres.SealedColumns() }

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
	DB       postgres.DB
	Keys     postgres.Sealer
	Spaces   accessapi.Spaces
	Authz    accessapi.Authorizer
	Accounts accessapi.Accounts
	// Owners finds an account by its slug: the namespace of a module on the
	// registry protocol, and an account a module is shared to.
	Owners       accessapi.AccountsBySlug
	Pools        workersapi.Pools
	PoolMetadata workersapi.PoolMetadataReader
	StackIDs     stacksapi.StackIDs
	// Stacks are held by the record of the versions they use, and name a
	// version's consumers.
	Stacks         stacksapi.Stacks
	Contexts       configapi.ModuleConfiguration
	Environment    configapi.Environment
	Policies       policyapi.ModulePolicyView
	ContextChanges configapi.ModuleChanges
	PolicyChanges  policyapi.ModuleChanges
	Integrations   cloudapi.ModuleIntegrations
	PublicURL      string
	// FileKeys derive the key the file URLs of proxy mode are sealed under;
	// a download in that mode is refused as unavailable while it is nil.
	FileKeys filetoken.Keys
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
	// Events is the outbox a version's outcome is appended to, over the
	// facts CheckFacts reads of its test runs and PolicySpaces of its
	// module's space, and Triggers asks for a release's trigger policies;
	// a version cannot leave PENDING while one of them is nil.
	Events       release.Events
	CheckFacts   runsapi.CheckFacts
	PolicySpaces accessapi.PolicySpaceReader
	Triggers     runsapi.ReleaseTriggers
	// Fetch fetches a pushed version's tarball, FetchClient's for the
	// settings; a push is refused as unavailable while it is nil. Its
	// redirects are followed to https URLs alone.
	Fetch *nethttp.Client
}

// Objects is the object store a version's archive is kept in and signed
// for download from, and a provider version's files
// are uploaded to; blobs.Objects is one.
type Objects interface {
	version.Objects
	version.Uploads
	protocol.Signer
	protocol.Files
	provider.Objects
}

// Settings are the registry's settings, under registry in the
// configuration file.
type Settings struct {
	Modules   ModuleSettings   `mapstructure:"modules"`
	Providers ProviderSettings `mapstructure:"providers"`
	Download  DownloadSettings `mapstructure:"download"`
}

// ProviderSettings are the settings of Terraform provider versions.
type ProviderSettings struct {
	// MaxSumsSize bounds a version's SHA256SUMS file, in bytes.
	MaxSumsSize int64 `mapstructure:"max_sums_size"`
	// MaxArchiveSize bounds a version's platform archive, in bytes.
	MaxArchiveSize int64 `mapstructure:"max_archive_size"`
	// MaxDocsSize bounds a version's documentation archive, in bytes once
	// decoded from base64.
	MaxDocsSize int64 `mapstructure:"max_docs_size"`
}

// DownloadSettings are the settings of a module version's download.
type DownloadSettings struct {
	// Mode is how a download hands out the archive: presigned, the object
	// store's own signed URL, or proxy, a URL of the server that streams it.
	Mode string `mapstructure:"mode"`
	// URLTTL is how long the signed URL a module version's download
	// answers lives.
	URLTTL time.Duration `mapstructure:"url_ttl"`
	// ProviderURLTTL is how long the three signed URLs a provider's
	// download answers live.
	ProviderURLTTL time.Duration `mapstructure:"provider_url_ttl"`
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

// DefaultSettings bound a version's archive at 64 MiB, a provider
// version's SHA256SUMS file at 1 MiB, its platform archive at 512 MiB and
// its documentation archive at 10 MiB, and hand out the object store's signed URL for a download, living 10
// minutes for a module version's archive and 1 minute for a provider's
// files.
//
// ref: decision 0014 § "Archive", § "Signed file URLs", § "Settings"
func DefaultSettings() Settings {
	return Settings{
		Modules:   ModuleSettings{MaxArchiveSize: 64 << 20, FetchTimeout: version.DefaultFetchTimeout},
		Providers: ProviderSettings{MaxSumsSize: 1 << 20, MaxArchiveSize: 512 << 20, MaxDocsSize: 10 << 20},
		Download:  DownloadSettings{Mode: protocol.Presigned, URLTTL: 10 * time.Minute, ProviderURLTTL: time.Minute},
	}
}

// ErrConfig reports a registry setting the server could not start with.
var ErrConfig = errors.New("invalid registry configuration")

// Validate rejects a largest archive, SHA256SUMS file, platform archive or
// documentation archive of 0 bytes or below, a download mode that is neither presigned nor proxy
// and a download URL lifetime, a module's or a provider's, that is not
// positive.
func (s Settings) Validate() error {
	if s.Modules.MaxArchiveSize <= 0 {
		return fmt.Errorf("%w: registry.modules.max_archive_size %d is not above 0", ErrConfig, s.Modules.MaxArchiveSize)
	}
	if s.Download.Mode != protocol.Presigned && s.Download.Mode != protocol.Proxy {
		return fmt.Errorf("%w: registry.download.mode %q is not %s or %s", ErrConfig, s.Download.Mode,
			protocol.Presigned, protocol.Proxy)
	}
	if s.Providers.MaxSumsSize <= 0 {
		return fmt.Errorf("%w: registry.providers.max_sums_size %d is not above 0", ErrConfig, s.Providers.MaxSumsSize)
	}
	if s.Providers.MaxArchiveSize <= 0 {
		return fmt.Errorf("%w: registry.providers.max_archive_size %d is not above 0", ErrConfig, s.Providers.MaxArchiveSize)
	}
	if s.Providers.MaxDocsSize <= 0 {
		return fmt.Errorf("%w: registry.providers.max_docs_size %d is not above 0", ErrConfig, s.Providers.MaxDocsSize)
	}
	if s.Download.URLTTL <= 0 {
		return fmt.Errorf("%w: registry.download.url_ttl %s is not above 0", ErrConfig, s.Download.URLTTL)
	}
	if s.Download.ProviderURLTTL <= 0 {
		return fmt.Errorf("%w: registry.download.provider_url_ttl %s is not above 0", ErrConfig, s.Download.ProviderURLTTL)
	}
	return nil
}

// Domain is the registry domain, constructed once per process.
type Domain struct {
	svc   *module.Service
	keys  *gpg.Service
	prov  *provider.Service
	pver  *provider.Versions
	ver   *version.Service
	share *sharing.Service
	cons  *consumer.Service
	rel   *release.Service
	store *postgres.Store
	api   registryhttp.Server
	// maxDocs is the largest documentation archive, in bytes once decoded.
	maxDocs int64
	// protocol serves the module registry protocol.
	protocol *protocol.Handler
	// contexts and environment resolve a module's elements for its runs.
	contexts    configapi.ModuleConfiguration
	environment configapi.Environment
}

// New constructs the domain on d.
func New(d Deps) *Domain {
	store := postgres.New(d.DB, d.Keys)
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
	rel := release.New(release.Deps{
		Store: store, Runs: d.CheckFacts, Spaces: d.PolicySpaces, Pools: d.PoolMetadata, Events: d.Events, Triggers: d.Triggers,
	})
	if d.Events != nil && d.CheckFacts != nil && d.PolicySpaces != nil && d.Triggers != nil {
		vd.Outcomes = rel
	}
	ver := version.New(vd)
	svc := module.New(module.Deps{
		Store: store, DB: d.DB, Spaces: d.Spaces, Authz: d.Authz, Pools: d.Pools,
		PoolMetadata: d.PoolMetadata, StackIDs: d.StackIDs, Changes: changes(d), Versions: ver, Runs: d.ModuleRuns,
	})
	keys := gpg.New(store, d.DB, nil)
	pver := provider.NewVersions(provider.VersionDeps{
		Store: store, Providers: store, DB: d.DB, Keys: keys, Authz: d.Authz, Objects: objectsOf(d),
		MaxSums:    d.Settings.Providers.MaxSumsSize,
		MaxArchive: d.Settings.Providers.MaxArchiveSize,
		MaxDocs:    d.Settings.Providers.MaxDocsSize,
	})
	prov := provider.New(provider.Deps{Store: store, DB: d.DB, Spaces: d.Spaces, Authz: d.Authz})
	share := sharing.New(sharing.Deps{
		Store: store, DB: d.DB, Spaces: d.Spaces, Authz: d.Authz, Accounts: d.Owners, Features: d.Features,
	})
	svc.BindAccountShares(share)
	cons := consumer.New(consumer.Deps{
		Store: store, Rule: share, Accounts: d.Owners, Authz: d.Authz, Stacks: d.Stacks, Host: Host(d.PublicURL),
	})
	prov.WithVersions(pver)
	owners := moduleOwners{store: store, svc: svc, contexts: d.Contexts, environment: d.Environment}
	td := version.TestRunDeps{Creator: d.Runs, Runtime: d.RuntimeConfigs, Elements: owners.elements}
	if d.Runs == nil || d.RuntimeConfigs == nil {
		td = version.TestRunDeps{}
	}
	ver.BindTestRuns(td)
	proto := protocol.New(protocol.Deps{
		Store: store, Accounts: d.Owners, Rule: share, Signer: d.Objects,
		URLTTL: d.Settings.Download.URLTTL, ProviderURLTTL: d.Settings.Download.ProviderURLTTL, Features: d.Features,
		Mode: d.Settings.Download.Mode, PublicURL: d.PublicURL, Keys: d.FileKeys, Files: d.Objects,
		Providers: pver,
	})
	return &Domain{
		svc: svc, keys: keys, prov: prov, pver: pver, ver: ver, share: share, cons: cons, rel: rel, store: store, contexts: d.Contexts, environment: d.Environment,
		protocol: proto,
		maxDocs:  d.Settings.Providers.MaxDocsSize,
		api: registryhttp.New(svc, d.Authz, d.Spaces, d.Accounts, registryhttp.Attached{
			Contexts: d.Contexts, Environment: d.Environment, Policies: d.Policies,
			Integrations: d.Integrations,
		}, Host(d.PublicURL)).WithKeys(keys).WithProviders(prov).WithProviderVersions(pver).WithFileURLs(proto).WithVersions(ver).WithSharing(share).WithConsumers(cons).WithRunViews(d.RunViews),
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

// RegisterEvents adds the registry's event kinds to kinds.
func RegisterEvents(kinds *outbox.Kinds) error {
	//nolint:wrapcheck // names the kind
	return kinds.Register(registryapi.VersionUpdatedKind, registryapi.VersionUpdatedVersion, registryapi.VersionUpdatedSchema)
}

// Releases reads a released version for its module's trigger policies.
func (d *Domain) Releases() policyapi.ModuleReleases { return d.rel }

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

// ProviderVersionsPattern is the provider registry protocol's route of a
// provider's versions.
const ProviderVersionsPattern = protocol.ProviderVersionsPattern

// ProviderDownloadPattern is the provider registry protocol's route of
// the package a version has for a platform.
const ProviderDownloadPattern = protocol.ProviderDownloadPattern

// OtherProvidersPattern is the provider registry protocol's route of
// every other path under its base.
const OtherProvidersPattern = protocol.OtherProvidersPattern

// FilesPattern is the route of a signed file download, which a server in
// proxy mode answers a download's URL under.
const FilesPattern = protocol.FilesPattern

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

// docsEnvelope is the room a documentation upload's body has beside its
// base64 archive, for the JSON around it.
const docsEnvelope = 4 << 10

// MaxDocsBody is how many bytes the body of a documentation upload may
// carry: the largest archive in base64 and its envelope, which internal/app
// bounds the operation by before anything reads it. A nil domain bounds it
// by the default.
func (d *Domain) MaxDocsBody() int64 {
	limit := DefaultSettings().Providers.MaxDocsSize
	if d != nil {
		limit = d.maxDocs
	}
	return (limit+2)/3*4 + docsEnvelope
}

// Discovery is the domain's entries of the service discovery document,
// each protocol's name and its path on the listener, which internal/app
// serves under the public URL.
//
// ref: decision 0014 § "Host and discovery"
func (*Domain) Discovery() map[string]string {
	return map[string]string{"modules.v1": ModulesBase, "providers.v1": protocol.ProvidersBase}
}

// SpaceOf is the space of a module by its ID, the lookup internal/app
// registers for Entity with the access domain.
func (d *Domain) SpaceOf() accessapi.SpaceOf { return d.svc.SpaceOf }

// ProviderSpaceOf is the space of a Terraform provider by its type, the
// lookup internal/app registers for ProviderEntity with the access domain.
func (d *Domain) ProviderSpaceOf() accessapi.SpaceOf { return d.prov.SpaceOf }

// ProviderVersionSpaceOf is the space of a Terraform provider version by its
// ID, its provider's, the lookup internal/app registers for
// ProviderVersionEntity with the access domain.
func (d *Domain) ProviderVersionSpaceOf() accessapi.SpaceOf { return d.pver.SpaceOf }

// Held are the registry's columns that hold other domains' rows, which
// internal/app counts for orphans.
func Held() []integrity.Held { return postgres.Held() }

// Keys are how other domains' columns find the registry's rows, which
// internal/app pairs with their held columns.
func Keys() []integrity.Key { return postgres.Keys() }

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

// Purge deletes the deleted account acct's modules, Terraform provider
// versions, GPG keys and Terraform providers, versions before the keys
// that sign them and the providers they belong to, and the shares of
// other accounts' modules to it and its stacks' use of them. internal/app runs it for each
// accessapi.Deleted.
func (d *Domain) Purge(ctx context.Context, acct kernel.AccountID) error {
	if err := d.share.Purge(ctx, acct, PurgeBatch); err != nil {
		return err //nolint:wrapcheck // the store names the purge
	}
	if err := d.cons.Purge(ctx, acct, PurgeBatch); err != nil {
		return err //nolint:wrapcheck // the store names the purge
	}
	if err := d.svc.Purge(ctx, acct, PurgeBatch); err != nil {
		return err //nolint:wrapcheck // the store names the purge
	}
	if err := d.pver.Purge(ctx, acct, PurgeBatch); err != nil {
		return err //nolint:wrapcheck // as above
	}
	if err := d.keys.Purge(ctx, acct, PurgeBatch); err != nil {
		return err //nolint:wrapcheck // as above
	}
	return d.prov.Purge(ctx, acct, PurgeBatch) //nolint:wrapcheck // as above
}

// TestHook judges each test case of a module version from how its run
// ended, the back edge internal/app binds in the runs domain.
func (d *Domain) TestHook() runsapi.TestHook { return d.ver }

// RunModules records the registry modules each stack's tracked run
// resolved, the back edge internal/app binds in the runs domain.
func (d *Domain) RunModules() runsapi.RunModules { return d.cons }

// StackGuard deletes a deleted stack's record of the module versions it
// used.
func (d *Domain) StackGuard() stacksapi.StackGuard { return d.cons }

// ModuleVersionsUsed renders the module versions stacks use, the back edge
// internal/app binds in the stacks domain.
func (d *Domain) ModuleVersionsUsed() stacksapi.ModuleVersionsUsed { return d.api.StackVersions() }

// SpaceGuard is the domain's say in the access domain's space deletes and
// moves, which internal/app registers there: a space a module lives in, or
// a module is shared to, is not deleted.
func (d *Domain) SpaceGuard() accessapi.SpaceGuard {
	return spaceGuard{SpaceGuard: d.svc.SpaceGuard(), shares: d.share}
}

// spaceGuard is the module service's guard, which also refuses the
// deletion of a space a module is shared to.
type spaceGuard struct {
	module.SpaceGuard
	shares *sharing.Service
}

// SpaceEntities implements accessapi.SpaceEntities.
func (spaceGuard) SpaceEntities() string {
	return "modules, modules shared to it or Terraform providers"
}

// SpaceInUse reports whether a module lives in space or is shared to it.
func (g spaceGuard) SpaceInUse(ctx context.Context, acct kernel.AccountID, space kernel.ULID) (bool, error) {
	if in, err := g.SpaceGuard.SpaceInUse(ctx, acct, space); err != nil || in {
		return in, err //nolint:wrapcheck // the store names the read
	}
	return g.shares.SpaceInUse(ctx, acct, space) //nolint:wrapcheck // as above
}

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
type RegistryAPI = registryhttp.Server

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

// BindPullRequests binds the vcs domain's read of modules' open pull
// requests.
func (d *Domain) BindPullRequests(r registryapi.PullRequestReader) { d.svc.BindPullRequests(r) }

// BindRepositoryTags binds the vcs domain's read of the tags of modules'
// repositories.
func (d *Domain) BindRepositoryTags(r registryapi.RepositoryTagReader) { d.svc.BindRepositoryTags(r) }

// BindEventIntegrations binds the events domain: r reads modules' webhooks and
// chat channels and g deletes a module's with it.
func (d *Domain) BindEventIntegrations(r stacksapi.EventIntegrations, g registryapi.ModuleDeletes) {
	d.svc.BindEventIntegrations(r, g)
}

// BindSources binds the vcs domain's reads of a module's repository,
// the back edge internal/app binds once that domain is constructed.
func (d *Domain) BindSources(m registryapi.ModuleSources) {
	d.svc.BindSources(m)
	d.ver.BindSources(m)
}

// objectsOf is d's object store as the provider version service takes
// it: nil, refusing every upload, when d has none.
func objectsOf(d Deps) provider.Objects {
	if d.Objects == nil {
		return nil
	}
	return d.Objects
}
