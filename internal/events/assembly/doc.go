// Package assembly constructs the events hexagon after every domain whose
// events it reads. It subscribes the commit checks' consumer to the kinds
// VCS feedback names and the notification router to the kinds a
// notification policy reads.
//
// # Input and output
//
// New takes the primary database, the keyring, the outbox, VCS Feedback and Comments,
// the notification policies' evaluator and input builder, the readers of
// runs, their cards and logs, the actions on them, accounts, stacks, modules, policies and worker samples, the
// authorizers of requests and of chat, the spaces, the expression registry, the object store that
// keeps what was sent to webhooks, the settings, and an optional OpenTelemetry meter, clock and log. Surfaces
// is what that registry must declare for notification text. API is the
// domain's partial of the API, and NotificationCounts what other domains'
// entities read their open notifications through. WebhookSpaceOf and
// SpaceGuard are what the access domain decides named webhooks and space
// deletes with, and Count the numbers of named webhooks and of Slack workspaces. Routes mounts the
// addresses Slack and Teams call and the page Slack sends a browser back to. EventIntegrations and
// WebhookOwner are what the stacks and registry domains show a stack's or
// module's webhooks and Slack channels with and delete them with. Jobs, Cron and Subscribe
// hand the process what it runs. Stream, Held and SealedColumns describe the owned
// tables, and RegisterEvents the kinds the domain raises.
//
// # Dependencies
//
// It imports its cores and adapters, the access, policies, registry, runs,
// stacks, vcs and workers APIs, kernel and the platform packages those need, egress for the transport webhooks are
// called through among them. Only
// internal/app and cmd construct it.
package assembly
