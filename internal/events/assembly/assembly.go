package assembly

import (
	"context"
	"crypto/fips140"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/http"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/metrics"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/slack"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/teams"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/calling"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/chatting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/commenting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/delivery"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/destinations"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/inbox"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/rendering"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/routing"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/sending"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/shipping"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/streaming"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/trail"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/usage"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/buildinfo"
	"github.com/weaveplatform/infraweave/internal/platform/cron"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/egress"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
	"github.com/weaveplatform/infraweave/internal/platform/outbound/health"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/integrity"
	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
	"github.com/weaveplatform/infraweave/internal/platform/sql/notify"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// Settings are keyed below events.deliveries.
type Settings struct {
	Retention time.Duration `mapstructure:"retention"`
}

// Defaults retains delivery idempotency longer than the outbox's events.
func Defaults() Settings { return Settings{Retention: 7 * 24 * time.Hour} }

// ErrConfig reports invalid delivery retention.
var ErrConfig = errors.New("invalid event deliveries configuration")

// Validate checks the domain's retention; app also checks it against the
// separately owned outbox retention.
func (s Settings) Validate() error {
	if s.Retention <= 0 {
		return fmt.Errorf("%w: events.deliveries.retention must be positive", ErrConfig)
	}
	return nil
}

// Prune is the hourly delivery-record retention task.
var Prune = queue.Kind{Name: "events.deliveries.prune", Queue: queue.Maintenance, Policy: queue.Ignore}

// UsageSettings are keyed below events.worker_usage. Limit is how many
// workers an account may keep busy, 0 for no limit, and Percentile the
// percentile of the month's minutes that is compared with it.
//
// ref: decision 0015 § "One event model"
type UsageSettings struct {
	Limit      int64 `mapstructure:"limit"`
	Percentile int   `mapstructure:"percentile"`
}

// DefaultUsage sets no limit.
func DefaultUsage() UsageSettings { return UsageSettings{Percentile: 95} }

// Validate refuses what no assessment can use.
func (s UsageSettings) Validate() error {
	if s.Limit < 0 {
		return fmt.Errorf("%w: events.worker_usage.limit must not be negative", ErrConfig)
	}
	if s.Percentile < 1 || s.Percentile > 100 {
		return fmt.Errorf("%w: events.worker_usage.percentile must be from 1 to 100", ErrConfig)
	}
	return nil
}

// InboxSettings are keyed below events.notifications. Retention is how long
// an entry of the notification inbox stays after its last occurrence.
type InboxSettings struct {
	Retention time.Duration `mapstructure:"retention"`
}

// DefaultInbox keeps an entry for two weeks.
//
// ref: decision 0015 § "Inbox"
func DefaultInbox() InboxSettings { return InboxSettings{Retention: 14 * 24 * time.Hour} }

// Validate refuses a retention that would keep no entry.
func (s InboxSettings) Validate() error {
	if s.Retention <= 0 {
		return fmt.Errorf("%w: events.notifications.retention must be positive", ErrConfig)
	}
	return nil
}

// WebhookSettings are keyed below events.webhooks. FIPS leaves the SHA-1
// signature out. Timeout bounds one request, MaxBody its body in bytes, and
// BlockedCIDRs are the ranges no webhook is sent to besides those that are
// always blocked.
//
// ref: decision 0015 § "HTTP delivery"
type WebhookSettings struct {
	FIPS         bool          `mapstructure:"fips"`
	Timeout      time.Duration `mapstructure:"timeout"`
	BlockedCIDRs []string      `mapstructure:"blocked_cidrs"`
	MaxBody      int64         `mapstructure:"max_body"`
}

// DefaultWebhooks sends bodies of up to 5 MiB to every address that is not
// always blocked.
func DefaultWebhooks() WebhookSettings {
	return WebhookSettings{Timeout: 10 * time.Second, BlockedCIDRs: []string{}, MaxBody: 5 << 20}
}

// longest keeps a request shorter than a stopping replica waits for its jobs.
const longest = 20 * time.Second

// Validate refuses what no request can be sent with.
func (s WebhookSettings) Validate() error {
	_, err := egress.New(s.BlockedCIDRs)
	if err != nil {
		err = fmt.Errorf("%w: events.webhooks.blocked_cidrs: %w", ErrConfig, err)
	}
	if s.Timeout <= 0 || s.Timeout > longest {
		err = errors.Join(err, fmt.Errorf("%w: events.webhooks.timeout must be positive and at most %s", ErrConfig, longest))
	}
	if s.MaxBody <= 0 {
		err = errors.Join(err, fmt.Errorf("%w: events.webhooks.max_body must be positive", ErrConfig))
	}
	return err
}

// StreamSettings are keyed below events.streams: the streams one caller and
// one server may have open, and the bytes a stream holds for a client that
// reads slowly.
//
// ref: decision 0015 § "Event streams"
type StreamSettings struct {
	MaxPerIdentity int `mapstructure:"max_per_identity"`
	MaxPerReplica  int `mapstructure:"max_per_replica"`
	Buffer         int `mapstructure:"buffer"`
}

// DefaultStreams allows a caller 20 streams and a server 10,000, each with a
// buffer of 1 MiB.
func DefaultStreams() StreamSettings {
	return StreamSettings{MaxPerIdentity: 20, MaxPerReplica: 10_000, Buffer: 1 << 20}
}

// Validate refuses what would allow no stream.
func (s StreamSettings) Validate() error {
	var errs []error
	for _, one := range []struct {
		name  string
		value int
	}{{"max_per_identity", s.MaxPerIdentity}, {"max_per_replica", s.MaxPerReplica}, {"buffer", s.Buffer}} {
		if one.value <= 0 {
			errs = append(errs, fmt.Errorf("%w: events.streams.%s must be positive", ErrConfig, one.name))
		}
	}
	return errors.Join(errs...)
}

// AuditSettings are keyed below audit. Retention is how long an entry of the
// audit trail is kept, in whole days as auditTrailRetentionDays answers it.
type AuditSettings struct {
	Retention   time.Duration            `mapstructure:"retention"`
	Webhook     AuditWebhookSettings     `mapstructure:"webhook"`
	Destination AuditDestinationSettings `mapstructure:"destination"`
}

// AuditWebhookSettings are keyed below audit.webhook. MaxAttempts is how
// often an entry is sent before the webhook goes on to the next.
type AuditWebhookSettings struct {
	MaxAttempts int `mapstructure:"max_attempts"`
}

// AuditDestinationSettings are keyed below audit.destination. MaxAttempts is
// how often a batch is sent before the destination is paused.
type AuditDestinationSettings struct {
	MaxAttempts int `mapstructure:"max_attempts"`
}

// DefaultAudit keeps an entry for 30 days and sends it up to 20 times.
//
// ref: decision 0015 § "Audit trail"
func DefaultAudit() AuditSettings {
	return AuditSettings{Retention: 30 * trail.Day, Webhook: AuditWebhookSettings{MaxAttempts: 20}, Destination: AuditDestinationSettings{MaxAttempts: 20}}
}

// Validate refuses a retention under a day or with part of one, and a receiver
// that would be sent nothing.
func (s AuditSettings) Validate() error {
	var errs []error
	if err := trail.CheckRetention(s.Retention); err != nil {
		errs = append(errs, fmt.Errorf("%w: %w", ErrConfig, err))
	}
	if s.Webhook.MaxAttempts <= 0 {
		errs = append(errs, fmt.Errorf("%w: audit.webhook.max_attempts must be positive", ErrConfig))
	}
	if s.Destination.MaxAttempts <= 0 {
		errs = append(errs, fmt.Errorf("%w: audit.destination.max_attempts must be positive", ErrConfig))
	}
	return errors.Join(errs...)
}

// PruneAudit is the daily retention task of the audit trail.
var PruneAudit = queue.Kind{Name: "audit.retention", Queue: queue.Maintenance, Policy: queue.Ignore}

// PruneInbox is the hourly retention task of the notification inbox.
var PruneInbox = queue.Kind{Name: "events.notifications.prune", Queue: queue.Maintenance, Policy: queue.Ignore}

// AssessUsage is the daily worker usage assessment.
var AssessUsage = queue.Kind{Name: "events.worker_usage", Queue: queue.Maintenance, Policy: queue.Ignore}

// Deps binds the platform and the other domains to the events domain.
// NotificationsAllowed reports whether an account has notification
// policies, WebhooksAllowed whether it has webhooks, AuditAllowed whether its
// audit trail is shipped, and SlackAllowed and TeamsAllowed whether it has
// those chat systems. Public is the address the links in notifications start with.
type Deps struct {
	DB       queue.DB
	Keys     Keys
	Events   *outbox.Outbox
	Feedback vcsapi.Feedback
	Comments vcsapi.Comments
	Settings Settings
	Usage    UsageSettings
	Inbox    InboxSettings
	Audit    AuditSettings
	Webhooks WebhookSettings
	Streams  StreamSettings
	Slack    SlackSettings
	Health   *health.Store
	Teams    TeamsSettings
	// Retention is how long the outbox keeps an event, and so how far back a
	// stream goes on.
	Retention time.Duration
	Objects   Objects
	Meter     metric.Meter
	Now       func() time.Time
	Log       *slog.Logger

	Policies             policyapi.Evaluator
	Identities           policyapi.PolicyIdentities
	PolicyInputs         policyapi.NotificationInputBuilder
	Runs                 policyapi.EventRuns
	RunFacts             runsapi.CheckFacts
	RunCards             runsapi.RunCards
	RunActions           runsapi.Actions
	Logs                 runsapi.PhaseLogs
	RunLogs              runsapi.LogFollower
	Expressions          rendering.Expressions
	Accounts             accessapi.Accounts
	Authz                accessapi.Authorizer
	Bindings             accessapi.Bindings
	ChatAccess           accessapi.ChatAuthorizer
	Spaces               accessapi.Spaces
	Stacks               stacksapi.Stacks
	Modules              registryapi.Modules
	Samples              workersapi.AccountSamples
	NotificationsAllowed func(context.Context, kernel.AccountID) (bool, error)
	WebhooksAllowed      func(context.Context, kernel.AccountID) (bool, error)
	AuditAllowed         func(context.Context, kernel.AccountID) (bool, error)
	SlackAllowed         func(context.Context, kernel.AccountID) (bool, error)
	TeamsAllowed         func(context.Context, kernel.AccountID) (bool, error)
	Public               string
}

// Keys seal what the domain stores and derive the key of what it signs;
// crypt.Keyring is one.
type Keys interface {
	pg.Sealer
	teams.Keys
}

// Objects keeps the bodies of webhooks' requests and answers; blobs.Objects
// is one.
type Objects = calling.Bodies

// Domain is the events hexagon.
type Domain struct {
	health     *health.Store
	sinks      *delivery.Service
	router     *routing.Service
	sender     *sending.Service
	usage      *usage.Service
	inbox      *inbox.Service
	trail      *trail.Service
	shipper    *shipping.Service
	auditHook  *shipping.Webhook
	collectors *destinations.Service
	webhooks   *webhooks.Service
	attempts   *calling.Log
	streams    *streaming.Service
	stacks     stacksapi.Stacks
	slack      *connecting.Service
	slackChat  *posting.Service
	slackActs  *chatting.Service
	fromSlack  *slack.Receiver
	teams      *joining.Service
	teamsChat  *posting.Service
	teamsActs  *chatting.Service
	fromTeams  *teams.Receiver
	log        *slog.Logger
	spaces     accessapi.Spaces
	feedback   vcsapi.Feedback
	retention  time.Duration
}

// New constructs the domain on d.
func New(d Deps) (*Domain, error) {
	return build(d, func(sinks ...port.Sink) []port.Sink { return sinks })
}

// build constructs the domain with the sinks a notification policy's rules
// may name, which running picks given the domain's own.
func build(d Deps, running func(...port.Sink) []port.Sink) (*Domain, error) {
	if err := errors.Join(
		d.Settings.Validate(),
		d.Usage.Validate(),
		d.Inbox.Validate(),
		d.Audit.Validate(),
		d.Webhooks.Validate(),
		d.Streams.Validate(),
		d.Slack.Validate(),
		d.Teams.Validate(),
	); err != nil {
		return nil, err
	}
	guard, err := egress.New(d.Webhooks.BlockedCIDRs)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the range
	}
	meter := d.Meter
	if meter == nil {
		meter = noop.Meter{}
	}
	observed, err := metrics.New(meter)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the instrument
	}
	q, store := queue.New(d.DB), pg.New(d.DB, d.Keys)
	atomic := func(ctx context.Context, run func(context.Context) error) error {
		return tx.Do(ctx, d.DB, tx.Options{}, run) //nolint:wrapcheck // each step names itself
	}
	entries := inbox.New(inbox.Deps{
		Store: store, Events: d.Events, Accounts: d.Accounts, Stacks: d.Stacks, Modules: d.Modules, Atomic: atomic,
		Admin: func(ctx context.Context, p kernel.Principal) (bool, error) {
			return d.Authz.Authorize(ctx, p, accessapi.ActionAccountAdmin, p.AccountID.ULID) //nolint:wrapcheck // the authorizer marks an unreachable database
		},
		Retention: d.Inbox.Retention, Now: d.Now,
	})
	calls := calling.New(calling.Deps{
		Store:     store,
		Bodies:    d.Objects,
		Transport: outbound.Transport(outbound.Webhook, guard.Transport(net.DefaultResolver)),
		Policies:  d.Identities,
		Spaces:    d.Spaces,
		Accounts:  d.Accounts,
		Stacks:    d.Stacks,
		Modules:   d.Modules,
		Runs:      d.RunFacts,
		Events:    d.Events,
		Allowed:   d.WebhooksAllowed,
		Atomic:    atomic,
		SHA1:      !d.Webhooks.FIPS && !fips140.Enforced(),
		Timeout:   d.Webhooks.Timeout,
		MaxBody:   d.Webhooks.MaxBody,
		Version:   buildinfo.Version(),
		Now:       d.Now,
		Log:       d.Log,
	})
	payloads := shipping.Payloads{
		Slug: func(ctx context.Context, account kernel.AccountID) (string, error) {
			return d.Accounts.Slug(ctx, account) //nolint:wrapcheck // the access domain names the read
		},
		Roles: rolesOf(d.Bindings),
	}
	collectors := destinations.New(destinations.Deps{
		Store: store, Posts: calls, Payloads: payloads, Events: d.Events, Atomic: atomic,
		MaxAttempts: d.Audit.Destination.MaxAttempts, Version: buildinfo.Version(), Now: d.Now, Log: d.Log,
	})
	auditHook := shipping.NewWebhook(shipping.WebhookDeps{
		Calls: calls, Store: store, Payloads: payloads,
		Events: d.Events, Atomic: atomic, MaxAttempts: d.Audit.Webhook.MaxAttempts, Log: d.Log,
	})
	hooks := webhooks.New(webhooks.Deps{
		Store: store, Audit: store, Shipping: auditHook, Spaces: d.Spaces, Authz: d.Authz, Stacks: d.Stacks, Modules: d.Modules, Atomic: atomic, Now: d.Now,
	})
	streams := streaming.New(streaming.Deps{
		Events: d.Events, Logs: d.RunLogs, Authz: d.Authz, Recheck: accessapi.Recheck, Metrics: observed, Now: d.Now,
		Settings: streaming.Settings{PerIdentity: d.Streams.MaxPerIdentity, PerReplica: d.Streams.MaxPerReplica, Buffer: d.Streams.Buffer, Retention: d.Retention},
	})
	slackClient := slack.New(d.Slack.hosts())
	slackApps := connecting.New(connecting.Deps{
		Store: store, Slack: slackClient, Installation: connecting.Installation{Commercial: d.Slack.credentials(), Gov: d.Slack.GovSlack.credentials()},
		Public: d.Public, Atomic: atomic, Now: d.Now,
	})
	slackCalls := slack.NewChat(slackClient, store)
	// A replay would post the message again.
	once := func(ctx context.Context, run func(context.Context) error) error {
		return tx.Do(ctx, d.DB, tx.Options{NoRetry: true}, run) //nolint:wrapcheck // each step names itself
	}
	slackChat := posting.New(posting.Deps{
		Name: routing.Slack, System: "Slack", Store: store.SlackChat(), Chat: slackCalls, Runs: d.RunCards, Stacks: d.Stacks, Modules: d.Modules,
		Allowed: d.SlackAllowed, Public: d.Public, Now: d.Now, Atomic: once,
	})
	asks := func(kind queue.Kind) func(context.Context, chatting.Key) error {
		return func(ctx context.Context, key chatting.Key) error {
			_, err := q.EnqueueTx(ctx, kind, key, queue.Account(key.Account.ULID), queue.UniqueKey(key.Digest))
			return err //nolint:wrapcheck // the queue names the kind
		}
	}
	slackActs := chatting.New(chatting.Deps{
		Name: "Slack", Docs: slackDocs, Store: store.SlackChat(), System: slackCalls, Messages: slackChat, Access: d.ChatAccess, Runs: d.RunActions, Cards: d.RunCards,
		Stacks: d.Stacks, Modules: d.Modules, Allowed: d.SlackAllowed, Atomic: atomic, Now: d.Now, Log: d.Log,
		Enqueue: asks(chatting.Kind),
	})
	teamsClient := teams.New(d.Teams.hosts(), d.Now)
	teamsApps := joining.New(joining.Deps{
		Store: store.Teams(), Microsoft: teamsClient, Installation: d.Teams.credentials(), Public: d.Public, Version: buildinfo.Version(), Atomic: atomic, Now: d.Now,
		Enqueue: func(ctx context.Context, key joining.Key) error {
			_, err := q.EnqueueTx(ctx, joining.Reading, key, queue.Account(key.Account.ULID))
			return err //nolint:wrapcheck // the queue names the kind
		},
	})
	teamsCalls := teams.NewChat(teamsClient, teamsApps, d.Keys)
	teamsChat := posting.New(posting.Deps{
		Name: routing.Teams, System: "Microsoft Teams", Store: store.TeamsChat(), Chat: teamsCalls, Runs: d.RunCards,
		Stacks: d.Stacks, Modules: d.Modules, Allowed: d.TeamsAllowed, Public: d.Public, Now: d.Now, Atomic: once,
	})
	teamsActs := chatting.New(chatting.Deps{
		Name: "Teams", Docs: teamsDocs, Store: store.TeamsChat(), System: teamsCalls, Messages: teamsChat, Access: d.ChatAccess, Runs: d.RunActions, Cards: d.RunCards,
		Stacks: d.Stacks, Modules: d.Modules, Genuine: teamsCalls.Genuine, Allowed: d.TeamsAllowed, Atomic: atomic, Now: d.Now, Log: d.Log,
		Enqueue: asks(chatting.TeamsKind),
	})
	comments := commenting.New(commenting.Deps{Comments: d.Comments, Atomic: atomic})
	sinks := running(entries, calls, comments, slackChat, teamsChat)
	names := make([]string, 0, len(sinks))
	for _, sink := range sinks {
		names = append(names, sink.Name())
	}
	return &Domain{
		health: d.Health,
		sinks: delivery.New(delivery.Deps{
			Store: store, Feedback: d.Feedback, Complete: q.CompleteTx, Metrics: observed, Now: d.Now, Atomic: atomic,
		}),
		router: routing.New(routing.Deps{
			Store:     store,
			Evaluator: d.Policies,
			Inputs:    d.PolicyInputs,
			Runs:      d.Runs,
			Accounts:  d.Accounts,
			Webhooks:  hooks.ReachableFrom,
			Allowed:   d.NotificationsAllowed,
			Hooked:    d.WebhooksAllowed,
			Owned:     hooks.Called,
			Chats:     map[string]routing.Follow{routing.Slack: slackChat.Follow, routing.Teams: teamsChat.Follow},
			Modules:   d.Modules,
			Sinks:     names,
			Metrics:   observed,
			Public:    d.Public,
			Now:       d.Now,
			Atomic:    atomic,
			Complete:  q.CompleteTx,
			PullRequests: func(ctx context.Context, account kernel.AccountID, match vcsapi.PullRequestMatch) ([]kernel.ULID, error) {
				return d.Comments.Find(ctx, account, match) //nolint:wrapcheck // the VCS domain names the read
			},
			Enqueue: func(ctx context.Context, key port.Key) error {
				_, err := q.EnqueueTx(ctx, sending.Kind, key, queue.Account(key.Account), queue.UniqueKey(sending.UniqueKey(key)))
				return err //nolint:wrapcheck // the queue names the kind
			},
		}),
		sender: sending.New(sending.Deps{
			Store: store, Render: rendering.New(d.Expressions, d.Logs).Message, Sinks: sinks, Inbox: routing.Inbox, Events: d.Events, Atomic: atomic, Complete: q.CompleteTx,
			Metrics: observed, Now: d.Now, Log: d.Log,
		}),
		usage: usage.New(usage.Deps{
			Samples: d.Samples, Store: store, Events: d.Events, Atomic: atomic,
			Limit: d.Usage.Limit, Percentile: d.Usage.Percentile, Now: d.Now,
		}),
		inbox:      entries,
		trail:      trail.New(trail.Deps{Store: store, Accounts: d.Accounts, Stacks: d.Stacks, Retention: d.Audit.Retention, Now: d.Now}),
		webhooks:   hooks,
		auditHook:  auditHook,
		collectors: collectors,
		shipper: shipping.New(shipping.Deps{
			Store: store, Receivers: map[string]shipping.Receiver{shipping.ToWebhook: auditHook, shipping.ToDestination: collectors}, Allowed: d.AuditAllowed,
			Atomic: atomic, Metrics: observed, Now: d.Now, Log: d.Log,
			Enqueue: func(ctx context.Context, l shipping.Line) error {
				_, err := q.EnqueueTx(ctx, shipping.Job, l, queue.Account(l.Account.ULID), queue.UniqueKey(l.Receiver.String()))
				return err //nolint:wrapcheck // the queue names the kind
			},
		}),
		attempts:  calling.NewLog(store, d.Objects, atomic, d.Now),
		spaces:    d.Spaces,
		streams:   streams,
		stacks:    d.Stacks,
		slack:     slackApps,
		slackChat: slackChat,
		slackActs: slackActs,
		fromSlack: slack.NewReceiver(slack.ReceiverDeps{Apps: slackApps, Requests: slackActs, Hosts: d.Slack.hosts(), Now: d.Now, Log: d.Log}),
		teams:     teamsApps,
		teamsChat: teamsChat,
		teamsActs: teamsActs,
		fromTeams: teams.NewReceiver(teams.ReceiverDeps{Apps: teamsApps, Requests: teamsActs, Runs: teamsChat, Chat: teamsCalls, Hosts: d.Teams.hosts(), Now: d.Now, Log: d.Log}),
		log:       d.Log,
		feedback:  d.Feedback,
		retention: d.Settings.Retention,
	}, nil
}

// rolesOf reads the slugs of the roles a stack holds, each once.
func rolesOf(bindings accessapi.Bindings) func(context.Context, kernel.AccountID, kernel.ULID) ([]string, error) {
	return func(ctx context.Context, account kernel.AccountID, stack kernel.ULID) ([]string, error) {
		held, err := bindings.ByActor(ctx, account, accessapi.ActorStack, stack)
		if err != nil {
			return nil, err //nolint:wrapcheck // the access domain names the read
		}
		var out []string
		for _, b := range held {
			if !slices.Contains(out, b.Role) {
				out = append(out, b.Role)
			}
		}
		return out, nil
	}
}

// Stream is the events domain's migration stream.
func Stream() migrate.Stream { return pg.Stream() }

// Held are the account references removed by the account purge.
func Held() []integrity.Held { return pg.Held() }

// SealedColumns are the events stream's sealed columns.
func SealedColumns() []crypt.Column { return pg.SealedColumns() }

// RegisterEvents registers the kinds the domain raises.
func RegisterEvents(kinds *outbox.Kinds) error {
	return errors.Join(
		kinds.Register(eventsapi.WorkerUsageKind, eventsapi.WorkerUsageVersion, eventsapi.WorkerUsageSchema),
		kinds.Register(eventsapi.NotificationCreatedKind, eventsapi.NotificationCreatedVersion, eventsapi.NotificationCreatedSchema),
	)
}

// Surfaces declares notification text to the expression registry.
func Surfaces() []expr.Surface { return []expr.Surface{rendering.Surface()} }

// Jobs are the domain's job handlers, which the scheduler registers.
func (d *Domain) Jobs() []queue.Registration {
	return []queue.Registration{
		{Kind: sending.Kind, Handler: d.sender.Deliver},
		{Kind: shipping.Job, Handler: d.shipper.Ship},
		{Kind: chatting.Kind, Handler: d.slackActs.Act},
		{Kind: joining.Reading, Handler: d.teams.Refresh},
		{Kind: chatting.TeamsKind, Handler: d.teamsActs.Act},
	}
}

// EventsAPI is the domain's partial of the API's strict server, which
// internal/app embeds under this alias.
type EventsAPI = http.Server

// API is the domain's partial of the API's strict server; a nil domain's
// is the zero partial, for tests that construct none.
func (d *Domain) API() EventsAPI {
	if d == nil {
		return EventsAPI{}
	}
	return http.New(
		http.Deps{
			Inbox:        d.inbox,
			Trail:        d.trail,
			Webhooks:     d.webhooks,
			Attempts:     d.attempts,
			Destinations: d.collectors,
			Spaces:       d.spaces,
			Streams:      d.streams,
			Stacks:       d.stacks,
			Slack:        d.slack,
			Teams:        d.teams,
			Log:          d.log,
			Health:       d.health,
		},
	)
}

// WatchStreams wakes the open streams that a message on notify.Events or
// notify.Logs concerns, until ctx ends.
func (d *Domain) WatchStreams(ctx context.Context, events, logs *notify.Subscription) {
	d.streams.Watch(ctx, events, logs)
}

// StopStreams tells every stream's client to go on with another server.
func (d *Domain) StopStreams() { d.streams.Stop() }

// NotificationCounts counts the open notifications of other domains'
// entities, back edges internal/app binds after it constructs this domain.
func (d *Domain) NotificationCounts() kernel.NotificationCounts { return d.inbox.Counts }

// WebhookEntity names a webhook, as the subject of its operations, by the ID
// the API gives it.
const WebhookEntity = "named_webhook"

// WebhookSpaceOf finds a named webhook's space, which internal/app registers
// with the access domain for WebhookEntity.
func (d *Domain) WebhookSpaceOf() accessapi.SpaceOf { return d.webhooks.SpaceOf }

// SpaceGuard refuses deleting a space a webhook lives in.
func (d *Domain) SpaceGuard() accessapi.SpaceGuard { return d.webhooks.SpaceGuard() }

// EventIntegrations reads the webhooks and chat channels of stacks and modules
// for their views, back edges internal/app binds after it constructs this
// domain.
func (d *Domain) EventIntegrations() stacksapi.EventIntegrations {
	return integrations{Reader: d.webhooks.Reader(), slack: d.slackChat, teams: d.teamsChat}
}

type integrations struct {
	webhooks.Reader

	slack, teams *posting.Service
}

func (i integrations) ChatChannels(ctx context.Context, account kernel.AccountID, owners []kernel.ULID) (map[kernel.ULID]stacksapi.ChatChannels, error) {
	slack, err := i.slack.Subscribed(ctx, account, owners)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	teams, err := i.teams.Subscribed(ctx, account, owners)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	out := make(map[kernel.ULID]stacksapi.ChatChannels, len(owners))
	for _, id := range owners {
		out[id] = stacksapi.ChatChannels{Slack: slack[id], Teams: teams[id]}
	}
	return out, nil
}

// WebhookOwner deletes the webhooks of a stack or module with it.
type WebhookOwner interface {
	stacksapi.StackGuard
	registryapi.ModuleDeletes
}

// WebhookOwner is the domain's part in deletes of stacks and modules.
func (d *Domain) WebhookOwner() WebhookOwner { return d.webhooks.OwnerGuard() }

// Count sets the counts of account's named webhooks and of its Slack
// workspace on into.
func (d *Domain) Count(ctx context.Context, account kernel.AccountID, into *api.IntegrationsCount) error {
	n, err := d.webhooks.Count(ctx, account)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	into.Webhooks = n
	into.Slack, err = d.slack.Count(ctx, account)
	return err //nolint:wrapcheck // as above
}

// Subscribe binds the commit checks' consumer to VCS feedback's event
// kinds, the router to those a notification policy reads, and the audit
// webhook to the runs' changes of state.
func (d *Domain) Subscribe(events *outbox.Outbox) error {
	for _, kind := range d.feedback.Kinds() {
		if err := events.Subscribe(kind, delivery.Consumer, d.Consume); err != nil {
			return err //nolint:wrapcheck // names the subscription
		}
	}
	for _, kind := range routing.Kinds() {
		if err := events.Subscribe(kind, routing.Consumer, d.router.Consume); err != nil {
			return err //nolint:wrapcheck // names the subscription
		}
	}
	return events.Subscribe( //nolint:wrapcheck // as above
		runsapi.UpdatedKind,
		shipping.Consumer,
		func(ctx context.Context, event outbox.Event, _ queue.Job) error {
			return d.auditHook.Changed(ctx, event)
		},
	)
}

// Consume handles one claimed sinks event; Subscribe binds this handler
// to the kinds VCS feedback names.
func (d *Domain) Consume(ctx context.Context, event outbox.Event, job queue.Job) error {
	return d.sinks.Consume(ctx, event, job) //nolint:wrapcheck // the consumer names each failure
}

// Cron is the hourly retention of the delivery records, with the webhooks'
// requests and the chat messages, and of the inbox, and the daily worker usage
// assessment and retention of the audit trail, which ships every few seconds.
func (d *Domain) Cron() []cron.Task {
	return []cron.Task{{
		Kind: Prune, Every: time.Hour,
		Handler: func(ctx context.Context, _ queue.Job) error {
			return errors.Join(
				d.sinks.Prune(ctx, d.retention), d.attempts.Prune(ctx, d.retention),
				d.slackChat.Prune(ctx), d.teamsChat.Prune(ctx), d.slackActs.Prune(ctx), d.teamsActs.Prune(ctx),
			)
		},
	}, {
		Kind: AssessUsage, Every: 24 * time.Hour,
		Handler: func(ctx context.Context, _ queue.Job) error { return d.usage.Assess(ctx) },
	}, {
		Kind: PruneInbox, Every: time.Hour,
		Handler: func(ctx context.Context, _ queue.Job) error { return d.inbox.Prune(ctx) },
	}, {
		Kind: PruneAudit, Every: 24 * time.Hour,
		Handler: func(ctx context.Context, _ queue.Job) error { return d.trail.Prune(ctx) },
	}, {
		Kind: shipping.SweepJob, Every: shipping.SweepEvery,
		Handler: func(ctx context.Context, _ queue.Job) error { return d.shipper.Sweep(ctx) },
	}}
}

// Purge deletes a removed account's deliveries, webhooks and notifications.
func (d *Domain) Purge(ctx context.Context, account kernel.AccountID) error {
	if err := d.attempts.Purge(ctx, account); err != nil {
		return err //nolint:wrapcheck // names the body or the store's removal
	}
	return d.sinks.Purge(ctx, account.ULID) //nolint:wrapcheck // the store names the purge
}
