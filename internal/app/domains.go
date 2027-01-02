package app

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"go.opentelemetry.io/otel/metric"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	accessassembly "github.com/weaveplatform/infraweave/internal/access/assembly"
	"github.com/weaveplatform/infraweave/internal/app/config"
	cloudassembly "github.com/weaveplatform/infraweave/internal/cloud/assembly"
	configurationassembly "github.com/weaveplatform/infraweave/internal/configuration/assembly"
	eventsassembly "github.com/weaveplatform/infraweave/internal/events/assembly"
	expressionsassembly "github.com/weaveplatform/infraweave/internal/expressions/assembly"
	featuresassembly "github.com/weaveplatform/infraweave/internal/features/assembly"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/buildinfo"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/signer"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/outbound/health"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policiesassembly "github.com/weaveplatform/infraweave/internal/policies/assembly"
	registryassembly "github.com/weaveplatform/infraweave/internal/registry/assembly"
	runsassembly "github.com/weaveplatform/infraweave/internal/runs/assembly"
	schedulesassembly "github.com/weaveplatform/infraweave/internal/schedules/assembly"
	stacksassembly "github.com/weaveplatform/infraweave/internal/stacks/assembly"
	stateassembly "github.com/weaveplatform/infraweave/internal/state/assembly"
	vcsassembly "github.com/weaveplatform/infraweave/internal/vcs/assembly"
	vendorsassembly "github.com/weaveplatform/infraweave/internal/vendors/assembly"
	workersassembly "github.com/weaveplatform/infraweave/internal/workers/assembly"
)

// Domains are the business domains, constructed in the declared graph's
// order (repo-layout.md, "Declared graph"), so each is built after every
// domain whose api/ it imports. A back edge, a call to a domain built
// later, is bound here after construction.
type Domains struct {
	Features      *featuresassembly.Domain
	Access        *accessassembly.Domain
	Workers       *workersassembly.Domain
	Vendors       *vendorsassembly.Domain
	Stacks        *stacksassembly.Domain
	Configuration *configurationassembly.Domain
	Policies      *policiesassembly.Domain
	Runs          *runsassembly.Domain
	State         *stateassembly.Domain
	Cloud         *cloudassembly.Domain
	Registry      *registryassembly.Domain
	VCS           *vcsassembly.Domain
	Schedules     *schedulesassembly.Domain
	Events        *eventsassembly.Domain
	// Health keeps whether each integration works.
	Health      *health.Store
	Expressions *expressionsassembly.Domain
	// Auth authenticates the API's requests; nil refuses every credential.
	Auth accessapi.Authenticator
	// OperatorAuth authenticates the operator API's requests, admitting
	// operator principals alone; nil refuses every credential.
	OperatorAuth accessapi.Authenticator
	// WorkerAuth authenticates the worker API's requests, admitting worker
	// session tokens alone; nil refuses every credential.
	WorkerAuth accessapi.Authenticator
	// StateAuth authenticates the state backend's requests, admitting run
	// tokens as HTTP Basic passwords alone; nil refuses every credential.
	StateAuth accessapi.Authenticator
	// SCIMAuth authenticates the SCIM service provider's requests,
	// admitting SCIM client tokens alone; nil refuses every credential.
	SCIMAuth accessapi.Authenticator
	// RegistryAuth authenticates the module registry protocol's requests,
	// challenging none; nil refuses every credential.
	RegistryAuth accessapi.Authenticator
}

// Objects are the objects the domains record in blob_objects: those runs'
// workers upload, state's versions, retained VCS bodies and module
// versions' archives; blobs.Objects is one.
type Objects interface {
	runsassembly.Objects
	stateassembly.Objects
	vcsassembly.Objects
	policiesassembly.Objects
	registryassembly.Objects
	eventsassembly.Objects
}

// newDomains constructs every domain on db, sealing under keys and signing
// tokens through kms under the kms backend, with c's settings; runs'
// workers upload and state writes its versions through objects, nil for a
// test that stores nothing.
// The domains append their events to events, whose kinds newKinds
// registered, and subscribe their purges there, logging to log. It fails
// on a setting a domain reads a file for, and on an outbox whose purges
// are already subscribed.
func newDomains(
	meters metric.MeterProvider,
	c config.Config,
	db *sql.DB,
	keys *crypt.Keyring,
	objects Objects,
	kms []signer.KMS,
	events *outbox.Outbox,
	log *slog.Logger,
) (Domains, error) {
	hash, _, err := keys.DeriveKey("audit-secret-sha")
	if err != nil {
		return Domains{}, fmt.Errorf("derive the audit trail's key: %w", err)
	}
	audit.SetSecretKey(hash)
	if err := audit.SetMeter(meters.Meter("infraweave/audit")); err != nil {
		return Domains{}, err //nolint:wrapcheck // names the instrument
	}
	features := featuresassembly.New(featuresassembly.Deps{
		DB:       db.Primary(),
		Settings: c.Features,
	})
	access, err := accessassembly.New(accessassembly.Deps{
		DB:               db.Primary(),
		Features:         features.Entitlements(),
		Events:           events,
		Keys:             keys,
		KMS:              kms,
		Settings:         c.Auth,
		PublicURL:        c.Server.PublicURL,
		Audience:         strings.TrimSuffix(c.Server.PublicURL, "/") + BaseURL,
		OperatorAudience: strings.TrimSuffix(c.Server.PublicURL, "/") + OperatorBaseURL,
		Version:          buildinfo.Version(),
		Commit:           buildinfo.Commit(),
		BuildDate:        buildinfo.BuildDate(),
	})
	if err != nil {
		return Domains{}, err //nolint:wrapcheck // names the setting
	}
	workers := workersassembly.New(workersassembly.Deps{
		PublicPool:       c.Worker.PublicPool,
		DB:               db.Primary(),
		Keys:             keys,
		Spaces:           access.Spaces(),
		Authz:            access.Authorizer(),
		Public:           c.Server.PublicURL,
		Tokens:           access.Tokens(),
		Features:         features.Entitlements(),
		Quotas:           features.Entitlements(),
		Events:           events,
		Version:          buildinfo.Version(),
		PollMax:          c.Worker.PollTimeoutMax,
		OfflineAfter:     c.Worker.OfflineAfter,
		LostAfter:        c.Run.LostAfter,
		PreparingTimeout: c.Run.PreparingTimeoutDefault,
		SampleRetention:  c.Worker.Samples.Retention,
		Log:              log,
	})
	access.GuardSpaces(workers.SpaceGuard())
	access.ResolveSubjects(workersassembly.Entity, workers.SpaceOf())
	vendors := vendorsassembly.New(vendorsassembly.Deps{DB: db.Primary(), Settings: c.Vendors})
	stacks := stacksassembly.New(stacksassembly.Deps{
		DB:       db.Primary(),
		Spaces:   access.Spaces(),
		Authz:    access.Authorizer(),
		Bindings: access.Bindings(),
		Grants:   access.Grants(),
		Pools:    workers.Pools(),
		Events:   events,
		Catalog:  vendors.Catalog(),
	})
	workers.GuardPools(stacks.PoolGuard())
	workers.BindStacks(stacks.SpaceOf())
	access.GuardSpaces(stacks.SpaceGuard())
	access.ResolveSubjects(stacksassembly.Entity, stacks.SpaceOf())
	access.ResolveSubjects(stacksassembly.BindingEntity, stacks.BindingSpaceOf())
	access.ResolveSubjects(stacksassembly.DependencyEntity, stacks.DependencySpaceOf())
	access.ResolveSubjects(stacksassembly.ReferenceEntity, stacks.ReferenceSpaceOf())
	configuration := configurationassembly.New(configurationassembly.Deps{
		DB:           db.Primary(),
		Keys:         keys,
		Spaces:       access.Spaces(),
		Stacks:       stacks.Stacks(),
		Authz:        access.Authorizer(),
		Events:       events,
		Features:     features.Entitlements(),
		Organization: access.AccountOrganization,
	})
	access.GuardSpaces(configuration.SpaceGuard())
	access.ResolveSubjects(configurationassembly.Entity, configuration.SpaceOf())
	access.ResolveSubjects(
		configurationassembly.AttachmentEntity,
		configuration.AttachmentSpaceOf(),
	)
	stacks.GuardStacks(configuration.StackGuard())
	stacks.BindConfiguration(configuration.Configuration())
	policyRuntime, err := rego.New(c.Policy)
	if err != nil {
		return Domains{}, fmt.Errorf("construct policy runtime: %w", err)
	}
	policies := policiesassembly.New(
		policiesassembly.Deps{
			LoginChanges: access.LoginPolicyChanges(),
			DB:           db.Primary(),
			Spaces:       access.Spaces(),
			Authz:        access.Authorizer(),
			Runtime:      policyRuntime,
			Events:       events,
			Stacks:       stacks.Stacks(),
			Targets:      stacks.AttachmentTargets(),
			Keys:         keys,
			Objects:      objects,
		},
	)
	access.BindLoginEvaluator(policies.LoginEvaluator())
	access.ResolveSubjects(policiesassembly.Entity, policies.SpaceOf())
	access.ResolveSubjects(policiesassembly.AttachmentEntity, policies.AttachmentSpaceOf())
	access.ResolveSubjects(policiesassembly.CaptureEntity, policies.CaptureSpaceOf())
	stacks.BindPolicies(policies.StackPolicies())
	stacks.GuardStacks(policies.StackGuard())
	access.GuardSpaces(policies.SpaceGuard())
	runs := runsassembly.New(runsassembly.Deps{
		RegistryHost:        registryassembly.Host(c.Server.PublicURL),
		PublicLimits:        features.Entitlements(),
		Workers:             workers.AccountWorkers(),
		Seats:               access.AccountSeats(),
		Quotas:              features.Entitlements(),
		AccountOrganization: access.AccountOrganization,
		PublicPoolEnabled:   c.Worker.PublicPool.Enabled,
		PolicyTaskInputs:    policies.TaskInputBuilder(),
		PolicyReleaseInputs: policies.ModuleTriggerInputBuilder(),
		PolicyErrors:        policies.InternalErrors(),
		ClaimSpaces:         access.ClaimSpaces(),
		ClaimStacks:         stacks.ClaimTargets(),
		PolicyIdentities:    policies.Identities(),
		PolicySamples:       policies.SampleRetentions(),
		PolicySampleReader:  policies.SampleReader(),
		PolicyEvaluator:     policies.Evaluator(),
		PolicySelection:     policies.Selection(),
		PolicyInputs:        policies.RunInputBuilder(),
		ReviewMetadata:      access.ReviewMetadata(),
		PolicyStacks:        stacks.PolicySnapshots(),
		PolicyPools:         workers.PoolMetadata(),
		PolicyRoles:         access.StackRoles(),
		PolicySpaces:        access.PolicySpaces(),
		PolicyContexts:      configuration.PolicyContexts(),
		DB:                  db.Primary(),
		Keys:                keys,
		Objects:             objects,
		Spaces:              access.Spaces(),
		Accounts:            access.Accounts(),
		Authz:               access.Authorizer(),
		Tokens:              access.Tokens(),
		Features:            features.Entitlements(),
		Stacks:              stacks.Stacks(),
		StackDependencies:   stacks.Dependencies(),
		Environment:         configuration.Environment(),
		Catalog:             vendors.Catalog(),
		Events:              events,
		Jobs:                queue.New(db.Primary()),
		Settings:            c.Run,
		RuntimeSettings:     c.Runs,
		LogRetention:        c.ObjectStore.Retention.RunLogs,
	})
	stacks.GuardStacks(runs.StackGuard())
	access.GuardSpaces(runs.SpaceGuard())
	access.ResolveSubjects(runsassembly.Entity, runs.SpaceOf())
	access.BindRuns(runs.RunAccess())
	access.BindUsage(runs.UsageFigures())
	stacks.SetStackStatus(runs.StackStatus())
	stacks.BindDestroyer(runs.StackDestroyer())
	workers.BindScheduler(runs.Scheduler())
	workers.BindPoolAssignments(runs.PoolAssignments())
	workers.BindReports(runs.Reports())
	workers.BindLiveness(runs.Liveness())
	workers.BindSignals(runs.Signals())
	workers.BindProjections(runs.Queues(), stacks.PoolUsers())
	registry, err := expr.NewRegistry(
		c.Expressions,
		slices.Concat(
			configuration.Surfaces(), runs.Surfaces(), vendors.Surfaces(), policies.Surfaces(),
			stacks.Surfaces(), eventsassembly.Surfaces(),
		)...,
	)
	if err != nil {
		return Domains{}, err //nolint:wrapcheck // names the surface or the setting
	}
	configuration.BindExpressions(registry)
	stacks.BindExpressions(registry)
	runs.BindExpressions(registry)
	state := stateassembly.New(stateassembly.Deps{
		DB:        db.Primary(),
		Stacks:    stacks.Stacks(),
		Access:    runs.StateAccess(),
		Runs:      runs.StackRuns(),
		Ends:      runs.RunEnds(),
		Authz:     access.Authorizer(),
		Reader:    access.StateReader(),
		Objects:   objects,
		Jobs:      queue.New(db.Primary()),
		Keys:      keys,
		PublicURL: c.Server.PublicURL,
		URLTTL:    c.ObjectStore.SignedURLTTL,
		Settings:  c.State,
	})
	stacks.GuardStacks(state.StackGuard())
	stacks.BindManagedState(state.ManagedState())
	stacks.BindStateRollbacks(state.StateRollbacks())
	runs.SetVersions(stateOutputs{versions: state.Versions()})
	access.ResolveSubjects(stateassembly.Entity, state.SpaceOf())
	kept := health.New(db.Primary(), events, log)
	cloud, err := cloudassembly.New(cloudassembly.Deps{
		Health:       kept,
		DB:           db.Primary(),
		Keys:         keys,
		Trusts:       access.FederationTrusts(),
		Assertions:   access.PlatformAssertions(),
		Pools:        workers.PoolIdentities(),
		Spaces:       access.Spaces(),
		Accounts:     access.Accounts(),
		Stacks:       stacks.Stacks(),
		Authz:        access.Authorizer(),
		Features:     features.Entitlements(),
		Organization: access.AccountOrganization,
		Settings:     c.Cloud,
		Meter:        meters.Meter("infraweave/cloud"),
		Log:          log,
		Events:       events,
	})
	if err != nil {
		return Domains{}, err //nolint:wrapcheck // names the instrument
	}
	access.GuardSpaces(cloud.SpaceGuard())
	stacks.GuardStacks(cloud.StackGuard())
	access.ResolveSubjects(cloudassembly.Entity, cloud.SpaceOf())
	access.ResolveSubjects(cloudassembly.AttachmentEntity, cloud.AttachmentSpaceOf())
	access.ResolveSubjects(cloudassembly.AzureEntity, cloud.AzureSpaceOf())
	access.ResolveSubjects(cloudassembly.AzureAttachmentEntity, cloud.AzureAttachmentSpaceOf())
	stacks.BindCloudAttachments(cloud.StackAttachments())
	runs.BindCredentials(cloud.Credentials())
	stacks.BindCredentials(cloud.StackCredentials())
	fetch, err := registryassembly.FetchClient(c.Registry)
	if err != nil {
		return Domains{}, err //nolint:wrapcheck // names the setting
	}
	registryDomain := registryassembly.New(registryassembly.Deps{
		DB:             db.Primary(),
		Keys:           keys,
		Spaces:         access.Spaces(),
		Authz:          access.Authorizer(),
		Accounts:       access.Accounts(),
		Owners:         access.AccountsBySlug(),
		Pools:          workers.Pools(),
		PoolMetadata:   workers.PoolMetadata(),
		StackIDs:       stacks.StackIDs(),
		Stacks:         stacks.Stacks(),
		Contexts:       configuration.ModuleConfiguration(),
		Environment:    configuration.Environment(),
		ContextChanges: configuration.ModuleChanges(),
		Policies:       policies.ModulePolicies(),
		PolicyChanges:  policies.ModuleChanges(),
		Integrations:   cloud.ModuleIntegrations(),
		PublicURL:      c.Server.PublicURL,
		FileKeys:       keys,
		Features:       features.Entitlements(),
		Objects:        objects,
		Queue:          queue.New(db.Primary()),
		Settings:       c.Registry,
		Runs:           runs.Creator(),
		RuntimeConfigs: runs.RuntimeConfigs(),
		ModuleRuns:     runs.ModuleRuns(),
		RunViews:       runs.ModuleRunViews(),
		Events:         events,
		CheckFacts:     runs.CheckFacts(),
		PolicySpaces:   access.PolicySpaces(),
		Triggers:       runs.ReleaseTriggers(),
		Fetch:          fetch,
	})
	runs.BindTestHooks(registryDomain.TestHook())
	runs.BindParseHooks(registryDomain.ParseHook())
	runs.BindModules(registryDomain.RunModules())
	runs.BindModuleReleases(registryDomain.Releases())
	stacks.GuardStacks(registryDomain.StackGuard())
	stacks.BindModuleVersions(registryDomain.ModuleVersionsUsed())
	registryDomain.BindRuns(runs.RunAccess())
	access.ResolveSubjects(registryassembly.Entity, registryDomain.SpaceOf())
	access.ResolveSubjects(registryassembly.ProviderEntity, registryDomain.ProviderSpaceOf())
	access.ResolveSubjects(registryassembly.ProviderVersionEntity, registryDomain.ProviderVersionSpaceOf())
	access.ResolveSubjects(AttachmentTarget, attachmentTargets(stacks.SpaceOf(), registryDomain.SpaceOf()))
	configuration.BindModules(registryDomain.ContextAttachments())
	policies.BindModules(registryDomain.PolicyAttachments())
	cloud.BindModules(registryDomain.CloudAttachments())
	registryDomain.GuardModules(configuration.ModuleGuard(), policies.ModuleGuard(), cloud.ModuleGuard())
	access.GuardSpaces(registryDomain.SpaceGuard())
	stacks.BindModuleIDs(registryDomain.ModuleIDs())
	stacks.BindPoolModules(registryDomain.PoolModules())
	stacks.BindModuleStars(registryDomain.ModuleStars())
	workers.GuardPools(registryDomain.PoolGuard())
	workers.BindModules(registryDomain.SpaceOf())
	vcs, err := vcsassembly.New(vcsassembly.Deps{
		Health:           kept,
		DB:               db.Primary(),
		Keys:             keys,
		Spaces:           access.Spaces(),
		Authz:            access.Authorizer(),
		Stacks:           stacks.Stacks(),
		Modules:          registryDomain.Modules(),
		Histories:        runs,
		PlanningLogs:     runs.PlanningLogs(),
		CommitRuns:       runs.CommitRuns(),
		CheckFacts:       runs.CheckFacts(),
		Settings:         c.VCS,
		Meter:            meters.Meter("infraweave/vcs"),
		Public:           c.Server.PublicURL,
		Log:              log,
		Events:           events,
		Objects:          objects,
		PushEventTimeout: c.Policy.Timeouts.PushEvent,
		Features:         features.Entitlements(),
		Creator:          runs.Creator(),
		Supersede:        runs.Supersede(),
		Policies:         policies.Evaluator(), PolicyInputs: policies.PushInputBuilder(), PolicyStacks: stacks.PolicySnapshots(),
		PolicyLocks:     stacks.PolicyLocks(),
		PolicySelection: policies.Selection(), PolicyIdentities: policies.Identities(),
		PolicySpaces: access.PolicySpaces(), PolicyPools: workers.PoolMetadata(), PolicyRoles: access.StackRoles(),
		PolicyContexts: configuration.PolicyContexts(), PolicyRuns: runs.PushRunReader(), PolicyCancellations: runs.PushCancellations(),
		PolicyAllowed: func(ctx context.Context, account kernel.AccountID) (bool, error) {
			org, err := access.AccountOrganization(ctx, account)
			if err != nil {
				return false, fmt.Errorf("VCS policy account organization: %w", err)
			}
			return features.Allowed(ctx, org, account, "policies")
		},
	})
	if err != nil {
		return Domains{}, err //nolint:wrapcheck // names the setting
	}
	access.GuardSpaces(vcs.SpaceGuard())
	stacks.GuardStacks(vcs.StackGuard())
	access.ResolveSubjects(vcsassembly.Entity, vcs.SpaceOf())
	stacks.BindSources(vcs.StackSources())
	runs.BindSources(vcs.RunSources(), vcs.StackSources())
	runs.BindModuleSources(vcs.ModuleRunSources())
	stacks.BindIntegrations(vcs.StackIntegrations())
	registryDomain.BindIntegrations(vcs.ModuleIntegrations())
	registryDomain.BindSources(vcs.ModuleSources())
	runs.BindModuleOwners(registryDomain.ModuleOwners())
	runs.BindVersionRuns(registryDomain.VersionRuns())
	runs.BindTestRetries(registryDomain.TestRetries())
	stacks.BindRepositoryTags(vcs.RepositoryTags())
	registryDomain.BindRepositoryTags(vcs.ModuleRepositoryTags())
	stacks.BindPullRequests(vcs.PullRequests())
	registryDomain.BindPullRequests(vcs.ModulePullRequests())
	schedules := schedulesassembly.New(schedulesassembly.Deps{
		DB:      db.Primary(),
		Keys:    keys,
		Stacks:  stacks.Stacks(),
		States:  stacks.PolicySnapshots(),
		Authz:   access.Authorizer(),
		Runtime: runs.RuntimeConfigs(),
		Ends:    runs.RunEnds(),
		Jobs:    queue.New(db.Primary()),
		Creator: runs.Creator(),
		Deletes: stacks.Deletes(),
		Log:     log,
	})
	stacks.GuardStacks(schedules.StackGuard())
	stacks.BindSchedules(schedules.Schedules())
	runs.BindDriftHooks(schedules.DriftHook())
	eventSinks, err := eventsassembly.New(eventsassembly.Deps{
		Health:       kept,
		DB:           db.Primary(),
		Keys:         keys,
		Events:       events,
		Feedback:     vcs.Feedback(),
		Comments:     vcs.Comments(),
		Log:          log,
		Settings:     c.Events.Deliveries,
		Usage:        c.Events.WorkerUsage,
		Inbox:        c.Events.Notifications,
		Audit:        c.Audit,
		Webhooks:     c.Events.Webhooks,
		Streams:      c.Events.Streams,
		Meter:        meters.Meter("infraweave/events"),
		Slack:        c.Slack,
		Teams:        c.Teams,
		Retention:    c.Events.Retention,
		Public:       c.Server.PublicURL,
		Objects:      objects,
		Policies:     policies.Evaluator(),
		Identities:   policies.Identities(),
		PolicyInputs: policies.NotificationInputBuilder(),
		Runs:         runs.EventRuns(),
		RunFacts:     runs.CheckFacts(),
		RunCards:     runs.RunCards(),
		RunActions:   runs.Actions(),
		Logs:         runs.PhaseLogs(),
		RunLogs:      runs.FollowLogs(),
		Expressions:  registry,
		Accounts:     access.Accounts(),
		Authz:        access.Authorizer(),
		ChatAccess:   access.ChatAuthorizer(),
		Bindings:     access.Bindings(),
		Spaces:       access.Spaces(),
		Stacks:       stacks.Stacks(),
		Modules:      registryDomain.Modules(),
		Samples:      workers.AccountSamples(),
		NotificationsAllowed: func(ctx context.Context, account kernel.AccountID) (bool, error) {
			org, err := access.AccountOrganization(ctx, account)
			if err != nil {
				return false, fmt.Errorf("notification policy account organization: %w", err)
			}
			allowed, err := features.Allowed(ctx, org, account, "policies")
			if err != nil || !allowed {
				return false, err //nolint:wrapcheck // names the feature
			}
			return features.Allowed(ctx, org, account, "notification-policies")
		},
		WebhooksAllowed: func(ctx context.Context, account kernel.AccountID) (bool, error) {
			org, err := access.AccountOrganization(ctx, account)
			if err != nil {
				return false, fmt.Errorf("webhook account organization: %w", err)
			}
			return features.Allowed(ctx, org, account, "webhooks") //nolint:wrapcheck // names the feature
		},
		AuditAllowed: func(ctx context.Context, account kernel.AccountID) (bool, error) {
			org, err := access.AccountOrganization(ctx, account)
			if err != nil {
				return false, fmt.Errorf("audit trail account organization: %w", err)
			}
			return features.Allowed(ctx, org, account, "audit-trail") //nolint:wrapcheck // names the feature
		},
		SlackAllowed: func(ctx context.Context, account kernel.AccountID) (bool, error) {
			org, err := access.AccountOrganization(ctx, account)
			if err != nil {
				return false, fmt.Errorf("Slack account organization: %w", err) //nolint:staticcheck // a name
			}
			return features.Allowed(ctx, org, account, "slack") //nolint:wrapcheck // names the feature
		},
		TeamsAllowed: func(ctx context.Context, account kernel.AccountID) (bool, error) {
			org, err := access.AccountOrganization(ctx, account)
			if err != nil {
				return false, fmt.Errorf("Teams account organization: %w", err) //nolint:staticcheck // a name
			}
			return features.Allowed(ctx, org, account, "teams") //nolint:wrapcheck // names the feature
		},
	})
	if err != nil {
		return Domains{}, err //nolint:wrapcheck // names the event setting or instrument
	}
	access.GuardSpaces(eventSinks.SpaceGuard())
	access.ResolveSubjects(eventsassembly.WebhookEntity, eventSinks.WebhookSpaceOf())
	stacks.GuardStacks(eventSinks.WebhookOwner())
	stacks.BindEventIntegrations(eventSinks.EventIntegrations())
	registryDomain.BindEventIntegrations(eventSinks.EventIntegrations(), eventSinks.WebhookOwner())
	counts := eventSinks.NotificationCounts()
	stacks.BindNotificationCounts(counts)
	policies.BindNotificationCounts(counts)
	workers.BindNotificationCounts(counts)
	cloud.BindNotificationCounts(counts)
	d := Domains{
		Features:      features,
		Access:        access,
		Workers:       workers,
		Health:        kept,
		Vendors:       vendors,
		Stacks:        stacks,
		Configuration: configuration,
		Policies:      policies,
		Runs:          runs,
		State:         state,
		Cloud:         cloud,
		Registry:      registryDomain,
		VCS:           vcs,
		Schedules:     schedules,
		Events:        eventSinks,
		Expressions:   expressionsassembly.New(registry),
		Auth:          access.Authenticator(),
		OperatorAuth:  access.OperatorAuthenticator(),
		WorkerAuth:    access.WorkerAuthenticator(),
		StateAuth:     access.StateAuthenticator(),
		SCIMAuth:      access.SCIMAuthenticator(),
		RegistryAuth:  access.RegistryAuthenticator(),
	}
	if err := subscribePurges(events, d); err != nil {
		return Domains{}, err
	}
	if err := configuration.Subscribe(events); err != nil {
		return Domains{}, err //nolint:wrapcheck // names the consumer
	}
	if err := policies.Subscribe(events); err != nil {
		return Domains{}, err //nolint:wrapcheck // names the consumer
	}
	if err := vcs.Subscribe(events); err != nil {
		return Domains{}, err //nolint:wrapcheck // names the consumer
	}
	if err := runs.Subscribe(events); err != nil {
		return Domains{}, err //nolint:wrapcheck // names the consumer
	}
	if err := state.Subscribe(events); err != nil {
		return Domains{}, err //nolint:wrapcheck // names the consumer
	}
	if err := eventSinks.Subscribe(events); err != nil {
		return Domains{}, err //nolint:wrapcheck // names the consumer
	}
	return d, nil
}

// Allowed is queue.Entitlements over the domains: a job's account names
// its organization through access, whose entitlement and the account's
// opt-in to feature previews features decides on. A job of an account
// that no longer exists is refused only a switched-off feature, and its
// handler finds the account gone.
func (d Domains) Allowed(ctx context.Context, account kernel.ULID, feature string) (bool, error) {
	acct := kernel.AccountID{ULID: account}
	org, err := d.Access.AccountOrganization(ctx, acct)
	if err != nil {
		return false, err //nolint:wrapcheck // the store names the read
	}
	return d.Features.Allowed(ctx, org, acct, feature) //nolint:wrapcheck // as above
}

var _ queue.Entitlements = Domains{}

// newKinds is every domain's event kinds, which the outbox checks each
// event against.
func newKinds() *outbox.Kinds {
	kinds := outbox.NewKinds()
	// Each kind's schema is a constant, registered once, so never an error.
	_ = internalerror.Register(kinds)
	_ = accessassembly.RegisterEvents(kinds)
	_ = stacksassembly.RegisterEvents(kinds)
	_ = configurationassembly.RegisterEvents(kinds)
	_ = policiesassembly.RegisterEvents(kinds)
	_ = workersassembly.RegisterEvents(kinds)
	_ = runsassembly.RegisterEvents(kinds)
	_ = registryassembly.RegisterEvents(kinds)
	_ = eventsassembly.RegisterEvents(kinds)
	return kinds
}

// cron is every domain's periodic tasks, with the nightly orphan count
// over q, which the scheduler role runs, logging to log.
func (d Domains) cron(q tx.Querier, log *slog.Logger, orphans *observe.Gauge) []cron.Task {
	return slices.Concat(d.Access.Cron(), d.Vendors.Cron(log), d.Workers.Cron(),
		d.Policies.Cron(), d.Runs.Cron(log), d.State.Cron(log), d.Cloud.Cron(log), d.VCS.Cron(), d.Events.Cron(),
		[]cron.Task{orphansTask(q, log, orphans)})
}
