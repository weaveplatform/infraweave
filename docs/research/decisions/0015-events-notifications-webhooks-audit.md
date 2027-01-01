# 0015: Events: one model for Deploy and Flows, streams, notifications, webhooks and audit

Status: Accepted

## Context

Spacelift sends what happens inside it out through several surfaces
([19 section 1](../reference/19-events-notifications-audit.md#1-the-outbound-surfaces)):
- the notification inbox;
- the notification policy, whose rules route to the inbox, Slack, named
  webhooks and pull request comments;
- per-stack and per-module webhooks;
- the audit trail and its account webhook.

Datadog is packaged as a named webhook plus a policy and needs nothing
beyond those surfaces
([19 section 9](../reference/19-events-notifications-audit.md#9-datadog)).
Spacelift packages Microsoft Teams the same way, as a one-way card that
cannot be updated or carry a working button
([19 section 5](../reference/19-events-notifications-audit.md#5-microsoft-teams)).
Companies that work in Teams need what Slack offers, so infraweave treats
the two as equals.

Spacelift Flows reacts to Deploy through blocks that subscribe to run
events ([23 section 15](../reference/23-flows.md#15-spacelift-deploy-integration)),
a link between two products with separate event systems. infraweave builds
Flows on the same events as Deploy ([0018](0018-flows-runtime.md)), so the
event model has to serve both.

Spacelift's clients learn about change by polling: `spacectl` pages run
logs per state and polls the run history with a back-off, and there is no
push ([06 section 5.1](../reference/06-spacectl-and-clients.md#51-log-streaming)).
infraweave's console, `infraweavectl` and integrators need live run logs,
run state, worker pool queues and Flows activity without each building
its own polling loop.

The research leaves the delivery contract largely undocumented: the retry
back-off, timeouts, retryable conditions, failure counting, header
precedence, default payloads for module and worker-usage events, and the
audit stream's retries (captures C170 to C184,
[30](../reference/30-open-questions.md#captures-needed)). Spacelift's Free
plan saves webhooks and notification policies and never runs them, so the
deliveries among these cannot be observed there; Slack, the inbox and
webhook settings can, and were on 2026-12-27.
infraweave has to fix each one, and say where it is choosing rather than
copying.

The sources share one shape. Run state changes, module version changes,
internal errors and worker usage feed a policy-driven router with
sinks for the inbox, chat, HTTP and pull requests, beside the per-stack webhooks and the audit stream
([19, "What this means for infraweave"](../reference/19-events-notifications-audit.md#what-this-means-for-infraweave)).

## Decision

### One event model

Every outbound effect, every Flows trigger on Deploy and every stream
starts as an **event**, written by the service that makes the change,
never by an HTTP handler, so every entry point produces the same stream.
Deploy and Flows share the envelope, the emit path and the kind registry
in `internal/platform/outbox`, which sits below every domain that emits.
The `events` domain holds only the sinks: the inbox, HTTP deliveries,
Slack, Teams, pull request comments and the streams. Flows triggers are a
fan-out consumer inside `flows`, so `events` never imports `flows`. Each
domain writes audit entries through `internal/platform/audit` in the
change's own transaction, and `events` holds the trail's search and its
shipper. Decision 0004 owns their placement.

| Kind | Raised when | Subject | Notification policy |
|---|---|---|---|
| `run_updated` | A run changes state (decision 0008's state machine), drift detection runs included | run | yes |
| `drift_detected` | A drift detection run finishes with changes ([18 section 3](../reference/18-scheduling-drift-dependencies.md#3-drift-detection)) | stack | no |
| `policy_evaluated` | A policy evaluation records its receipt (decision [0009](0009-policy-engine-opa.md)) | the evaluation, whose document names the run, stack or module | no |
| `notification_created` | An inbox entry opens, or a repeat increments it (below) | notification | no |
| `module_version` | A module version leaves `PENDING` for `ACTIVE` or `FAILED` ([0014](0014-module-and-provider-registry.md)) | version | yes |
| `internal_error` | infraweave fails while talking to another system (VCS, cloud, Slack, Teams, a webhook), or a policy evaluation fails | the component | yes, except one a delivery or a notification policy caused |
| `worker_usage` | The daily worker usage assessment crosses 60% of the configured limit (below) | account | yes |
| `worker_updated` | A private pool's worker registers, goes offline or comes back, is drained or undrained, or leaves its pool (decision 0008) | worker | no |
| `flows.event` | A Flows block emits an event ([0018](0018-flows-runtime.md)) | flow | no |

- **Kinds are typed.** Each kind's document has a JSON Schema, served as a
  component of the OpenAPI document (`EventRunUpdated` and so on) and
  carried by the envelope's `schema_version`. Within a version a schema
  only gains optional fields. The same schemas type webhook default
  payloads, stream messages, Flows trigger outputs and the expressions
  that read them ([0024](0024-expression-language.md)).
- **Outbox.** `outbox.Append(ctx, ev)` inserts a row into `events` in the
  transaction on `ctx`, the change's, and refuses to run outside one. In the
  same transaction it enqueues an `events.fanout` job on decision 0011's
  `events` queue, keyed by the event's ULID with policy `Ignore`. An event
  therefore exists exactly when its change commits. Flows events use the same call and land in `flow_events`
  with their lineage ([0018](0018-flows-runtime.md)).
- **The event row** holds `account`, `id` (ULID), `kind`,
  `schema_version`, `space`, `subject_kind`, `subject_id`, `sequence` (the
  run's `stateVersion`, or a per-subject counter), `occurred_at`
  (nanoseconds) and `document` (JSONB). For the four kinds the
  notification policy reads, the document holds the event's own facts in
  the policy input's shape, snake_case with nanosecond timestamps, written
  at emit time
  ([19 section 3](../reference/19-events-notifications-audit.md#3-the-notification-policy)).
  Consuming the event adds what other domains own: the account's name, the
  webhooks a policy may name, and a run's stack or module, timing and
  links. A slow or failing read there delays a notification, never a run.
  Where the docs page and the policy contract differ, the contract wins, as
  report 19 rules: `policy_receipts` sits at `run_updated`, and the run type
  and change action enums are the contract's. The other kinds' documents
  are infraweave's own schemas.
- **Fan-out.** Consumers subscribe to kinds in code
  (`outbox.Subscribe(kind, consumer, handler)`): the `events` domain's sinks
  and the Flows trigger consumer. The `events.fanout` job enqueues one
  `events.consume` job per consumer of the event's kind, keyed
  `<event>:<consumer>` and recorded in `event_consumptions`, then marks the
  event fanned out and gives it its `position`, the next among its
  account's events, and issues `pg_notify('infraweave_events',
  '<account>:<id>')`, all in one transaction, so a fan-out that runs twice
  reaches no consumer twice and a failing consumer retries alone. The
  sinks' consumer computes every delivery the event causes and enqueues one
  `events.deliver` job per target. Each delivery job carries the idempotency key
  `(event, sink, target, rule index)`, unique in `event_deliveries`, so a
  fan-out that runs twice creates no second delivery. One slow endpoint
  never holds up another.

| Sink | Targets for one event |
|---|---|
| Inbox | `internal_error` always, as one entry that the first `inbox` rule changes; any other `inbox` rule result |
| Notification policy | Each `NOTIFICATION` policy selected by the event's space, evaluated with decision 0009's engine, for the four kinds it reads; each `inbox`, `slack`, `teams`, `webhook` and `pull_request` result becomes a target |
| Per-stack webhooks | `run_updated` on a stack or module: every enabled `WebhooksIntegration` on it |
| Per-stack chat subscriptions | `run_updated`: every Slack and Teams channel subscribed to the stack or module |
| Audit webhook | Audit entries, and `run_updated` when `includeRuns` is set |
| Commit checks | `run_updated` on a stack or module with a VCS integration: one `vcs.report_check` job per check ([0012](0012-vcs-integration-model.md)) |
| Flows triggers | Every enabled Deploy trigger block whose kind and filter match: the fan-out inserts the root Flows event and its deliveries in its own transaction ([0018](0018-flows-runtime.md)) |

- **Delivery states.** A target's row is `enqueued` until its last attempt,
  then `delivered`, `failed` or `skipped`, the last two with a reason. A
  rule whose sink the installation does not run is `skipped`, so what a
  policy asked for is always on record.
- **No loops.** A `notification_created` event never targets the inbox, and
  an event a Flows block emits reaches Deploy sinks only through Deploy
  operations the block calls. An `internal_error` that a delivery or a
  notification policy caused carries that cause and goes to the inbox
  only: a policy that routes every internal error to an endpoint that
  always fails yields one inbox entry per failure, not a chain.
- **Worker usage.** The `events.worker_usage` periodic task assesses each
  account once a day, over the calendar month to date in UTC: the
  configured percentile (`events.worker_usage.percentile`, default 95) of
  the workers all the account's private pools had busy together in each
  sampled minute, against
  `events.worker_usage.limit`. The event is raised when usage is at least
  60% of the limit and was below it at the previous day's assessment, so a
  month above it raises one event and a new month starts again.
  `cycle_start` and `cycle_end` are the month's bounds. infraweave has no
  burst budget, so the policy input's burst fields are always 0.
- **Policy selection** follows report 19 section 3. A run uses its space
  and the spaces it inherits from. An internal error uses the component's
  space, or the account's top space, checking stack, worker pool, AWS
  integration and policy in that order. A module version uses the module's
  space, and worker usage uses the account's top space, where Spacelift
  uses its root space. The last two are inferences: which spaces' policies
  Spacelift runs for them cannot be observed (C171). `webhook_endpoints`
  lists the named webhooks of the event's space and of the spaces it
  inherits from, and a rule may name only one its own policy's space
  reaches.
- **A failing policy silences only itself.** None of its rules is routed,
  and the other policies' rules are. Its evaluation is sampled, so the error
  can be read on the policy, and raised as one `internal_error` for the
  inbox alone.

### Event streams

Server-sent-event streams are part of the public REST API, for the console,
`infraweavectl` and integrators. Every stream has a polling equivalent, and
no capability needs a stream.

| Stream | Path | Message types | Same data by polling |
|---|---|---|---|
| Run logs | `GET /runs/{runId}/logs/stream` | `log` (lines for one state and state version, with the continuation token), `state` (the run entered a state), `end` | `runLogs` with `state`, `stateVersion` and `token` |
| Run state | `GET /runs/{runId}/stream` and `GET /stacks/{stackId}/runs/stream` | `run_updated`, `drift_detected`, `policy_evaluated` | The run, its history and the stack's runs |
| Worker pool queue | `GET /worker-pools/{workerPoolId}/stream` and `GET /public-worker-pool/stream` | `run_updated` for runs scheduled on the pool, `worker_updated` | The pool's schedulable-run and worker searches |
| Flows events | `GET /api/v1/flows/flows/{flowId}/events/stream` | `flows.event`, `invocation_updated`, `counters` | The flow's event and invocation lists |

- **Format.** `Content-Type: text/event-stream`, `Cache-Control: no-store`
  and `X-Accel-Buffering: no`. Each message has `id:` (the event's ID, or
  for logs the continuation token), `event:` (the message type) and one
  `data:` line holding a JSON object of the kind's schema. The first
  message is preceded by `retry: 3000`, and a comment line every 15 s keeps
  idle connections open.
- **Wake-up.** Each `serve` replica holds one `LISTEN` connection for
  `infraweave_events` and `infraweave_logs`, and routes notifications to its
  local subscribers. Recording log chunks in `run_log_chunks` (decision
  0008) notifies `infraweave_logs` with the run, state and state version.
  Notifications carry identifiers only; a replica reads the row before it
  sends.
- **Resume.** A client reconnects with `Last-Event-ID`, and the stream
  replays from the row after it, in the order of `position`. IDs are made
  before their transactions commit, so their order would skip an event that
  commits late. When that ID is older than `events.retention`, the stream
  sends `reset` and the client refetches by polling before it continues. A
  comment carries the `id:` of the last event read when the stream left it
  out, so a quiet stream's client does not fall behind the retention. A log's
  position is its continuation token, which never expires; one that is not
  of the run's log is refused with `invalid-cursor`.
- **Authorization.** A stream authorizes as its polling equivalent when it
  opens, and checks each message's subject against the caller's
  permissions when it sends, so a revoked permission stops messages: they
  wait, and go on if the permission returns. When the caller's token expires
  or is revoked the stream sends `end` with reason `unauthenticated` and
  closes. A run's own API token opens no stream.
- **Limits.** `events.streams.max_per_identity` (default 20) and
  `events.streams.max_per_replica` (default 10,000) bound the open streams
  of one replica; over either, the open answers `429 rate-limited`
  (decision 0003). A client that falls behind by more than
  `events.streams.buffer` (default 1 MiB) for 10 s is sent `end` with reason
  `slow-consumer` and resumes from its last ID. A complete run log ends with
  reason `finished`.
- **Shutdown.** A `serve` replica that is shutting down sends `end` with
  reason `shutdown` to every stream within `server.shutdown.timeout`
  ([0017](0017-observability-and-health.md)), and clients reconnect to
  another replica.
- **Described in the API.** Each stream is an operation of the served
  OpenAPI document with a `text/event-stream` response and
  `x-infraweave-stream-messages`, which lists its message types and their
  schemas, so the SDK offers typed stream iterators
  ([0001](0001-rest-first-spacelift-surface.md)).

### Delivery guarantees

- **At least once** per target. A delivery job that crashes after sending
  sends again. Every HTTP delivery carries `X-Infraweave-Delivery: <ULID>`,
  stable across retries of the same target, so receivers can deduplicate,
  and `X-Infraweave-Event: <kind>`.
- **No order across deliveries**, as on Spacelift. Run payloads carry
  `stateVersion` and `timestamp` so that a receiver can order them. Two
  sinks need order and enforce it themselves. The Slack and Teams sinks keep
  `last_state_version` per `(channel, run)` and drop an update older than
  the message they would edit. The audit stream is ordered (below).
- **Retention.** The `events.prune` periodic task, every 10 minutes,
  deletes an `events` row and its `event_consumptions` `events.retention`
  (default 72h) after the row is fanned out. A row not fanned out is never deleted, and
  `infraweave.events.oldest_unfanned` reports its age
  ([0017](0017-observability-and-health.md)).

### HTTP delivery

This contract serves named webhooks, per-stack webhooks and the audit
webhook ([19 section 6](../reference/19-events-notifications-audit.md#6-named-webhooks)).

| Aspect | Behaviour |
|---|---|
| Method | `POST`, or a policy rule's `method` |
| Body | The event's default payload, or a rule's `payload`, with its strings rendered as text templates |
| Headers, in order of precedence | signature and `X-Infraweave-*` headers; then secret headers; then rule `headers`; then `Content-Type: application/json` and `User-Agent: infraweave-webhooks/<version>` |
| Signature | With a secret: `X-Signature-256: sha256=<hex HMAC-SHA256 of the exact body bytes>` and `X-Signature: sha1=<hex HMAC-SHA1>`. With `events.webhooks.fips: true`, or when the process runs with `GODEBUG=fips140=only`, which refuses SHA-1 ([0013](0013-secrets-at-rest.md#fips-140-3)), only the SHA-256 header, as on FedRAMP. Without a secret, neither |
| Timeout | `events.webhooks.timeout`, default 10s, for connect plus response |
| Redirects | Not followed; a 3xx is a failure |
| Success | Any 2xx |
| Retryable | 5xx, 429, timeouts and network errors |
| Retries | Only with `retryOnFailure`: up to 3, after 10s, 60s and 300s with ±20% jitter. A `Retry-After` on 429 or 503 is honoured up to 300s |
| Failure | A delivery whose last attempt fails |
| Auto-disable | 10 consecutive failed deliveries set `enabled = false` and raise an `internal_error` with severity `ERROR` |
| Egress guard | Loopback, link-local and unspecified addresses are always refused, cloud metadata among them (`169.254.169.254`, `fd00:ec2::254`, Azure's `168.63.129.16`), IPv4-mapped forms included, and no setting allows them. `events.webhooks.blocked_cidrs`, default empty, refuses further ranges. The check is on the address the connection is made to, so a name that resolves differently the second time gains nothing, and `HTTP_PROXY` is ignored |

- **What is infraweave's.** Spacelift documents the signature headers, up
  to 3 retries on a 5xx with `retryOnFailure`, and auto-disable after 10
  consecutive failures. The timeout, back-off, the other retryable
  conditions, what counts as a failure, `Content-Type`, `User-Agent` and
  the `sha1=` prefix of `X-Signature` are infraweave's (C178).
- **Header precedence** is infraweave's (C177): a credential the operator
  set as a secret header cannot be overridden by policy code.
- **Validation** follows what Spacelift answers (C399, C400), as decision
  [0022](0022-api-errors-and-update-semantics.md)'s problems:

  | Input | Answer |
  |---|---|
  | An endpoint that is no `http` or `https` URL | `endpoint must be a valid URL`; `http` is accepted |
  | An endpoint with a user name or a password | `endpoint must not hold a user name or a password; set a secret header named Authorization instead` |
  | An empty endpoint | `endpoint must not be empty` |
  | A named webhook's name in use | `webhook integration with this name already exists for this account` |
  | A stack or module webhook's endpoint in use | `webhook integration with this endpoint already exists for this stack/module` |
  | A secret header's name with a space | `invalid key "<name>": whitespace is not allowed` |

  A named webhook's ID is the slug of its name and stays when it is
  renamed. Secret header names keep their case and are distinct by it, and
  deleting a header that is not there succeeds. An empty name is refused by
  name, where Spacelift answers `internal error`, and `ftp`, which Spacelift
  accepts, is refused, because no delivery to it can succeed. An endpoint's
  user name and password are refused because the endpoint is answered and
  audited, while a secret header never is; what Spacelift does with them has
  not been observed.
- **Message text.** Every string a notification policy returns (a Slack or
  Teams `message`, an inbox `title` or `body`, a webhook `payload` string, a pull
  request `body`) is a text template of
  [0024](0024-expression-language.md), rendered in the delivery job against
  the event document. Its `logs(phase)` function, for `initializing`,
  `preparing`, `planning` and `applying`, returns the last 65,536 bytes of
  that phase's log without its terminal escape sequences, as the log page's
  `sanitize` leaves them out; a cut log starts with a line `[truncated]`. A phase the
  run had not entered by the event has an empty log, and so has an event
  without a run. The cap is infraweave's (C172). What a value holds is never
  a template itself, whether a template reads it or the policy copies it
  into its text: the next item says how. A template that cannot be rendered
  fails its own delivery at once and names the string it is in; the other
  deliveries of the event are sent. A body over
  `events.webhooks.max_body` (default 5 MiB) fails the delivery without
  sending.
- **Event text in a policy's text.** A notification policy sees the event's
  strings with a private-use character in place of each `$` and `{` that
  could take part in a template's opening, however the strings are joined,
  trimmed or split by line: a `$` that ends a string or a line, and a `{`
  that starts or ends a string or is next to another. The characters are the
  first two of U+100000 to U+10FFFD that occur nowhere in the event, so an
  event cannot hold one, and rendering turns them back once the policy's own
  templates are evaluated. Every other string is seen unchanged, `${HOME}`
  and a string that is a JSON object among them. A policy that compares with
  such text, as `contains(message, "${{")` does, does not match; one that
  hashes or encodes it does so with the characters it saw; and one that puts
  a value inside its own `${{ … }}` makes it part of that expression, so an
  expression reads a value as `event.…`. The policy's sample, its decision
  and print output, and the default payloads hold the event's own text.
- **Delivery records.** Every attempt is a `WebhookDelivery`: `status` (`0`
  on a transport failure), `timestamp`, and details with request and
  response headers and bodies, plus `responseError`. Secret header values
  are stored as `[redacted]`. Bodies up to 64 KiB each live in decision
  0005's `deliveries` store under `<account>/<webhook>/<delivery>/request`
  and `.../response`, and the rows in `webhook_deliveries`. Both are kept
  `events.deliveries.retention`, default 7 days. `deliveries(token)` pages with 0003's cursors.
- **Secrets.** A webhook's `secret` and every secret header value are
  sealed (decision 0013) and write-only. The deprecated `secret` output
  field answers an empty string. An update with a new `secret` rotates it in
  place, and an update without one keeps the stored value. That follows the
  schema and the provider, not the docs (C176).

### Default payloads

| Event | Default body |
|---|---|
| `run_updated` | Spacelift's documented run payload: `account`, `state`, `stateVersion`, `timestamp` (Unix seconds), `run`, `stack`, camelCase ([19 section 6](../reference/19-events-notifications-audit.md#default-payloads-per-event)) |
| `internal_error` | `title`, `body`, `error`, `severity`, `account` |
| `module_version` | infraweave's (C179): `account`, `timestamp`, `module` (`id`, `name`, `terraformProvider`, `space`), `version` (`id`, `number`, `state`, `yanked`) |
| `worker_usage` | infraweave's (C179): the `worker_usage` input object as is |

### Inbox

- **Rows.** `notifications` holds `type`, `target`, the component it names,
  `severity`, `title`, `body`, a hash of the two, `grouping_key`,
  `occurrences_count`, `last_occurrence_at` and `dismissed`. A repeat with
  the same target, grouping key, title and text increments the open row; the
  same problem with another text is an entry of its own in the same group, as
  Spacelift keeps them (C398). A unique partial index over the target, the
  grouping key and the text's hash `WHERE NOT dismissed` holds that when two
  servers record it at once; a text itself is too long for an index. A repeat after dismissal opens a new row.
  Opening or incrementing a row emits `notification_created` in the same
  transaction.
- **Grouping key.** For an internal error, a SHA-256 of kind, target and
  error code, also when a rule changes the entry. For an entry that a policy
  `inbox` rule adds, a SHA-256 of policy, event subject and the rendered
  title.
- **Target** names the component as Spacelift's does: `stack/<slug>`, and
  likewise `module/<slug>`, `account/<slug>`, `policy/<id>`,
  `worker_pool/<id>`, `aws_integration/<id>` and `azure_integration/<id>`. An
  Azure integration's entry has the type `ACCOUNT`, since `NotificationType`
  names no Azure integration.
- **A failing integration** raises one `internal_error` of severity `ERROR`
  when its status changes to `FAILING`, and none when it recovers
  ([0017](0017-observability-and-health.md#integration-status)). It is grouped
  by the integration. Its component is an `aws_integration`,
  `azure_integration`, `vcs_integration`, `slack_integration` or
  `teams_integration`; the last two have the account's ID, because an
  account has one of each. Entries for kinds that `NotificationType` doesn't
  name have the type `ACCOUNT`.
- **Text.** An `inbox` rule's `title`, `body` and `severity` each replace the
  event's own: an internal error's `error`, `message` and `severity`; a run's
  state and the link to it; a module version's number and state; a worker
  usage warning's message. What an event gives no severity is `INFO`.
- **An internal error's own entry.** An `inbox` rule for an internal error
  changes that error's entry instead of adding a second one
  ([19 section 2](../reference/19-events-notifications-audit.md#2-the-notification-inbox)).
  With several rules, the first changes it and each other one adds an entry:
  policies count in the order of their IDs, and a policy's rules in the order
  of its result. A policy that fails changes nothing. When a template, the
  severity or the delivery of the rule fails, the entry is recorded with the
  error's own words and the delivery is `failed` with the reason.
- **Dismissal** is of entries by ID, of a group by its key, or of all, and
  answers the entries it dismissed, or for all their number. It is a change
  on the audit trail, with the resource type `NOTIFICATION`. An ID or key
  that names no open entry is no error; it dismisses nothing.
- **Worker usage** entries carry type `ACCOUNT`, since `NotificationType`
  has no `WORKER_USAGE` value (C170).
- **Visibility.** Admins only, as decision 0007 enforces: the
  `notificationCount` of a stack, policy, worker pool or AWS integration is 0
  for anyone else. Rows expire
  `events.notifications.retention` (default 336h, Spacelift's 14 days)
  after their last occurrence.

### Slack, Teams and pull requests

- **Each account may bring its own app.** An account enters its own Slack
  app (`slackAppConfigSet`) and its own Teams bot (`teamsAppConfigSet`), and
  the installation may set a default for accounts that have none
  (`slack.client_id`, `slack.client_secret`, `slack.signing_secret`,
  `slack.govslack.*`; `teams.tenant_id`, `teams.app_id`,
  `teams.client_secret`, `teams.cloud`). The account's own wins. A
  configuration from the installation makes `canUpdate` false. Client
  secrets, signing secrets and bot tokens are sealed.
- **The inbound address names the app**: `/webhooks/slack/{appConfigId}` for
  commands, buttons and events, `/webhooks/teams/{appConfigId}` for the bot,
  and `/slack_oauth` for Slack's redirect. The secret or audience to check
  is then known before the body is read. The installation's apps have the
  fixed IDs `default` and, for GovSlack, `default-gov`. An account's ID
  exists before its credentials do: `slackAppManifest` puts it in the
  manifest and `slackAppConfigSet` keeps it.
- **Connecting a Slack workspace.** `slackOauthRedirect` starts it and
  `/slack_oauth` finishes it, for the same member of the same account, once
  and within 10 minutes; the state is stored as a hash. The hosts called are
  settings (`slack.url`, `slack.answers_url`), never a value a request holds.
  Another client ID, or deleting the account's app, ends the connection made
  with it, since the new app's secret cannot check what the old one sends.
  Slack checks an address's `url_verification` when the app's credentials are
  in infraweave, so an admin enters them first and then lets Slack check it.
- **One account per workspace or team on the default app.** A request to the
  installation's app says which workspace or team it comes from and nothing
  about an account, so with that app a Slack workspace or a Teams team
  belongs to one account. Accounts that share one enter their own apps,
  whose address tells them apart.
- **Slack requests** are verified with Slack's `v0` signature over the
  timestamp and body, and refused when the timestamp is more than five
  minutes old. `app_uninstalled` and `tokens_revoked` disconnect the
  workspace; nothing in infraweave does, as on Spacelift.
- **Teams is a bot in the company's own tenant**, called through Microsoft's
  REST API; no maintained Go SDK exists. `teamsAppPackage` answers the ZIP
  file an admin uploads to Teams. A request is accepted only with a token
  from `https://api.botframework.com` for the bot's app ID, signed with a key
  endorsed for `msteams`, unexpired within five minutes, whose `serviceurl`
  claim equals the request's, from the configured tenant. Only an address
  checked this way is stored and called, and only over TLS. The algorithm is
  RS256 whatever the token says. The keys come from the host that names them
  (`teams.metadata_url`) and are read again after 12 hours; for a key that is
  not known they are read once a minute at most, so that made-up key IDs cause
  no traffic. The bot's address (`teamsAppConfig.messagingEndpoint`) exists
  before the bot does. Teams works in Microsoft's commercial cloud and GCC,
  which have the same login and keys; GCC High and DoD do not let a customer
  upload an app.
- **The app package** is manifest 1.25 with `supportsChannelFeatures`, so a
  team's owner can also add the bot to a shared or private channel. It holds
  the bot's ID, the server's name and version, four commands and no secret.
- **A team's channels** are read from Microsoft in a job after the team is
  connected or the bot is added to a channel, because an event names one
  channel at most. Events then change the list, each only when it is newer than
  what is kept.
- **Connecting a team on the default bot** takes a one-time code: an admin
  gets it from `teamsConnectCodeCreate` (10 minutes, stored as a hash) and
  sends `@infraweave connect <code>` in the team. Until then the bot answers
  only how to connect.
  A code that connects nothing, because the team is taken or the account has a
  bot of its own, stays unused.

**The run message.** A run has one message per channel, posted once and
edited at every state (Slack's `chat.update`, a Teams activity update), the
same in both apps and as Spacelift's reads (C175):

| Part | Content |
|---|---|
| Title | `Tracked change triggered by <who>`, and the other run types' names in its place |
| Link | the commit's message, linking to the run |
| Current state | the run's state |
| Delta | `3 to add, 0 to change, 0 to destroy` |
| Stack | its name, linking to it |
| Buttons | Confirm and Discard only while the run waits for them; Show or Hide planned changes |
| Planned changes | `Resources +3`, then one line per resource, `+ address`; a long list is cut with a count of the rest |
| Colour | yellow while waiting, blue while applying, red when failed or discarded |

With `thread_key`, the first message starts a thread and later ones reply in
it. A custom `message` without `thread_key` posts anew each time, and
`mention_users` and `mention_groups` apply only to the default message.
A custom Slack `message` is the policy's own markup. A value that a `${{ … }}`
placeholder inserts, from the event or from `logs()`, is escaped for Slack
(`&`, `<` and `>`), so it makes no mention and no labelled link; markup that
an expression builds is escaped with it. Text the policy joins into the
message in Rego cannot be told from its own words and is sent as it is. The
message is sent without `link_names`, so a bare `@channel` or `#general` stays
text, and without `parse`, so a bare address becomes a link to itself. The
other members of a rule, and every other sink, take values unescaped.
Slack's and Microsoft's 429 `Retry-After` is honoured. Microsoft's 412, 502,
503 and 504 are tried again too, and any other refusal ends the delivery with
Microsoft's code.

In Teams the message is an Adaptive Card, sent by itself, since Teams splits a
message that has a text and a card. What people wrote is in text runs, which
show Markdown and mentions as they are written. A mention names the person as
the channel's member list does; somebody who is not in the channel is named by
the ID in the rule and called by nobody. A list of resources is cut to what
fits in the 80 KB that Teams is sure to take. A custom Teams `message` is
[extended Markdown](https://learn.microsoft.com/en-us/microsoftteams/platform/bots/how-to/format-your-bot-messages),
which takes no HTML. A placeholder's value has its Markdown characters written
as character references there. Such a message can't mention anybody, since a
mention in Teams needs more than text; Slack's markup can.

Once a run has a message, every later change of the run edits it, also one that
no policy routes, so the message ends in the run's final state. An edit shows
the run as it is when the edit is made. One delivery at a time holds a
message's row while Slack is called; a server that dies between posting and
recording posts a second message (at least once, below). A message a person
deleted is not posted again. A disconnected workspace keeps its rows, which
count again when the same workspace is connected.

**Commands.** `/infraweave` in Slack and `@infraweave` in Teams take `help`,
and `subscribe`, `unsubscribe` and `trigger` with a stack's slug. The answers
are Spacelift's (C396):

| Case | Answer | Seen by |
|---|---|---|
| Subscribed, unsubscribed | `Subscribed to <stack>`, `Unsubscribed from <stack>` | the channel |
| Help | the commands and a link to the documentation | the person |
| No read access | `You are not allowed to read this Stack, please adjust Slack permissions in your login policy or user management` | the person |
| No write access | the same with `write to` | the person |
| Unknown stack | `Sorry, we could not find the stack or Slack integration` | the person |
| The app is not in a private channel | `Could not find channel ID "<id>". Have you forgotten to add the infraweave app to a private channel?` | the person |
| Triggered | nothing; the run's message follows where the channel is subscribed | |

Teams answers the same with its own name. An answer for one person is a
private reply where Teams supports it and otherwise a reply in the thread.
A private reply lasts 24 hours. The command is what is left of the message
without the bot's mention and without formatting.

A button in Teams is answered in the response to its request: with the card as
the run is now, or with the text of the table for the person. Teams waits a few
seconds only, so what takes longer than five continues in the queue and the
person is told so.

- **Access** from chat is refused until an admin grants it (C397): through a
  channel grant (`ManagedUserGroupIntegration`), the managed user holding
  that chat ID, or the login policy's `slack` or `teams` input (decisions
  0007 and 0009). A grant is for members of the connected workspace or team
  only. A person is one when `users.info` names the workspace of the stored
  connection in `team_id` or in `enterprise_user.teams`, whatever
  `is_stranger` says: Slack answers `false` there for a person of another
  company in a channel shared with the app. Read allows `subscribe`, `unsubscribe` and showing planned
  changes; write allows `trigger`, Confirm and Discard. The person is the
  verified request's, never a value a button carries, and the stack or run is
  looked up in the account the workspace is connected to. Such a change runs
  through the runs domain's own operation, so locks and approvals are the
  same. The run's history names the chat user, `Slack user <ID> (<name>)`,
  after the managed user who holds that chat ID (C401). The ID comes first
  because people choose the name. The audit entry committed with the change
  has the actor `slack::<user ID>` or `teams::<user ID>`, and its body holds
  the display name and that managed user.
- **Who belongs to a Teams team** is what Microsoft's member list of the
  channel says when the request is made: the person's tenant is the bot's, their
  principal name has no `#EXT#`, and their role, where one is stated, is `user`.
  A guest and a person of another tenant in a shared channel are outsiders, and
  so is anybody of whom this isn't stated. The login input's `teams.team.id` is
  the person's own tenant. Microsoft states none for a guest, so a login policy
  is not asked about one and the guest is refused.
- **A Teams card's buttons hold a proof.** Anybody can post a card that names
  the bot, with any data in its buttons. So each button holds the run and an
  HMAC of the account and the run, under a key derived for `teams-button`
  ([0013](0013-secrets-at-rest.md)). A press for another run or account is
  answered like an unknown stack. The proof only ties a button to its run: a
  card copied to another channel works there with that channel's grant and the
  person's own permissions.
- **One request acts once.** A request is kept under the SHA-256 of its body
  and Slack is answered at once, well within its three seconds; a job on the
  deliveries queue acts on it. In Teams it is kept under the SHA-256 of the bot,
  the conversation and Microsoft's ID of the message or press. The change, its
  audit entry and the answer
  commit together, so a repeated job only answers again. Slack describes the
  person (`users.info`) for the login policy at every request, and a person it
  does not describe is refused: a missing fact could keep a deny rule from
  firing. Slack takes answers for 30 minutes, and an older request is not
  acted on.
- **Subscriptions.** In scope: they are not superseded
  ([0021](0021-capability-scope-and-supersession.md)). `subscribe` and
  `unsubscribe` maintain `stack_slack_subscriptions` and
  `stack_teams_subscriptions`, and a subscribed channel receives the run
  message.
- **Datadog** needs no code: it is a named webhook plus a policy.
- **Pull request comments** go through decision 0012's provider
  abstraction. `deduplication_key` maps to a stored comment ID per pull
  request, so the comment is edited rather than duplicated. A body over the
  provider's limit is cut with a marker when `truncate_body` is true, and
  otherwise fails the delivery. Every provider with comments, so every one
  but raw Git, takes the route. Both are infraweave's (C173, C174).

### Audit trail

- **Recording.** Every mutating operation a caller makes records an
  `AuditTrailEntry` through `audit.Record(ctx, entry)`, in the transaction
  that `tx.Do` put on `ctx`, so an entry exists exactly when the change
  does; an operation that fails records nothing. Failed logins are recorded
  by the authentication path (decision 0006). An operation that changes
  several resources, such as a batch of triggers, records one entry for each
  resource it changed, and one that finds nothing to change, such as the
  unlock of an unlocked stack, records none.
- **Only callers' changes.** Work infraweave does on its own records no
  entry: runs that a push, a stack dependency, a trigger policy or a
  schedule creates, run state changes, policy evaluations, module versions
  a push creates, and attachments removed with the stack or module they
  belong to. A run's `runTrigger`, `runConfirm`, `runReview`, `runDiscard`,
  `runRetry` and `runTargetedReplan` are entries, because a caller made
  them. This is the trail Spacelift's console shows
  ([32 section 16.9](../reference/32-spacelift-console-survey.md#169-the-audit-trail)).
- **Actions.** Each mutating operation in the served spec names its action
  in `x-infraweave-audit-action` (`<resource>.<verb>`, snake case, for
  example `stack.create`), with its `AuditTrailResourceType` and event type.
  The actions Spacelift's console shows are infraweave's names for the same
  operations: `policy.attach` and `policy.detach` on the stack with the
  policy as the related resource, `run.review` with the decision and note in
  the body, `stack_dependency.update` for a reference change, and
  `version.create` with the module as the related resource. The full
  Spacelift vocabulary is unknown (capture C180), so the rest of infraweave's
  list is derived from the operations and kept as code constants. The
  extension's value is `none` for a request that changes nothing, such as a
  search or a policy check, and for the sign-in and token exchanges of the
  `Auth` tag. Operations on audit trail destinations use the resource type
  `AUDIT_TRAIL_DESTINATION`, which Spacelift's schema listed on 2027-01-01.
- **Fields.** `actor` (`username`, and `run` when an administrative run
  acted, with username `infraweave`), `action`, `eventType`,
  `affectedResource` and `relatedResource` with typed metadata, `body`,
  `remoteIP`, `identityUlid`, `ownerLogin` and `createdAt`. `body` is the
  operation's arguments as the caller sent them, sanitized below.
- **Actors.** `actor.username` is `<source>::<identity>`. Spacelift documents
  that form and shows only `github::<login>`, so every other source is
  infraweave's (C180):

  | Who acts | `actor.username` |
  |---|---|
  | A member | `<identity provider's kind>::<login it asserted>` |
  | An API key | `api::<key ID>` |
  | An organization's SCIM client | `scim::<token ID>` |
  | The operator | `operator::<login>` |
  | A break-glass sign-in | `break-glass::<login>` |
  | An organization key | `organization::<login>` |
  | A person in Slack | `slack::<user ID>` |
  | A person in Teams | `teams::<user ID>` |
  | An administrative run | `infraweave` |

  A worker, a runner and an anonymous caller record no account entry. The
  organization's trail keeps its actor's kind and ID instead.
- **Sanitizing.** Every field that the spec marks `writeOnly` is replaced in
  `body` and in webhook `data` by `{"SecretSHA": "<hex HMAC-SHA256>"}`,
  keyed by `crypt.DeriveKey("audit-secret-sha")` (decision 0013).
- **The organization's trail.** Operations of the `Organization` and `SSO`
  tags, break-glass sign-ins ([0006](0006-authentication-and-tokens.md)) and
  the operator API's changes to an organization record entries with the
  organization's ID and no account, in `organization_audit_trail_entries`,
  keyed by organization, so `audit_trail_entries` stays account-scoped.
  Organization admins list them with `organizationAuditTrailEntries`,
  `GET /organization/audit-trail-entries`, under the `Organization` tag: 50 a
  page by cursor, newest first, gated by `audit-trail` and served by the
  access domain; no account's listing or audit webhook shows them, and no
  destination gets them, because they are not that account's data.
- **Retention.** `audit.retention`, a duration of whole days, default `720h`
  and at least `24h`. The default is the 30 days Spacelift's
  `auditTrailRetentionDays` answers (C279); `auditTrailRetentionDays`
  answers infraweave's setting in days, and a daily job deletes older rows. The 14 days on
  Spacelift's log tab is its default time range, beside presets from an
  hour to 14 days and a custom range.
- **Search.** `searchAuditTrailEntries` pages 50 entries at a time by
  cursor, newest first, unless `first` asks for another number. It filters
  on `createdAt`, `action`, `event_type`, `username`,
  `affected_resource_type`, `affected_resource_id`, `related_resource_type`
  and `related_resource_id`, the names Spacelift's console sent on
  2027-01-01, and the full-text search reads the action, the username and
  the two IDs. A resource's ID is the one the API gives it, such as a
  stack's slug. `metadata` is absent for a resource type the schema has no
  metadata for, which infraweave's own `AUDIT_TRAIL_DESTINATION` is.
- **Audit webhook.** One per account. `auditTrailSetWebhook` on an enabled
  webhook first sends an `audit_trail_webhook.set` delivery and refuses the
  change with 422 unless the endpoint answers 2xx. The problem slug
  `webhook-verification-failed` is listed in decision 0022. That delivery
  has an ID of its own and isn't recorded. Setting and deleting the webhook
  are themselves audited and sent: the entry of a change that deletes the
  webhook or switches it off is sent once to the endpoint it had. Headers
  given in `auditTrailSetWebhook` are added to those stored, and no secret
  means the one stored. A webhook that is created or switched on is sent the
  entry of that change and those after it. These last rules are infraweave's
  own.
- **Ordered shipping.** A sweep every 5 seconds enqueues an `audit.ship` job
  for each account's webhook that has something to send. The job gives every
  entry without one its position, under a lock of the account and in
  `(created_at, id)` order, so an entry that commits after a later one
  shipped gets a later position instead of being passed over. It sends the
  entries after the webhook's stored cursor one at a time, and advances the
  cursor only after a 2xx. The cursor holds the failed attempts and the time
  of the next, so a restart loses neither. Failures are retried
  whatever `retryOnFailure` says, as the docs describe, although
  Spacelift's console offers the audit webhook a retry switch whose help
  promises up to three retries on a 5xx
  ([32 section 9](../reference/32-spacelift-console-survey.md#9-events-notifications-and-audit));
  `retryOnFailure` is stored and read back. The schedule is infraweave's
  while capture C181 is open: back-off from 10s doubling to
  1h, or what a 429's or 503's `Retry-After` asks, up to an hour. Every
  attempt is in the delivery log. After `audit.webhook.max_attempts` (default
  20) an `internal_error` is raised and the shipper moves on. A change of the
  webhook's settings or headers starts the attempts afresh, at once. Without
  the `audit-trail` feature nothing is sent and the entries wait.
- **Payload** as documented: `account`, `action`, `actor`
  (the entry's `actor.username`), `actor_roles`, `context` (`{"mutation":
  "<operationId>"}`, since operation IDs are the reference's root field
  names), `data`, `remoteIP` and `timestamp` (Unix milliseconds). With
  `includeRuns`, run state changes are sent with action `run.state_changed`
  and the run default payload as `data`, in one order with the entries and
  by the same attempts. That shape is infraweave's until
  capture C182. They are webhook deliveries only: the searchable trail
  never lists run state changes, as Spacelift's does not.

#### Destinations

An audit trail destination is an OpenTelemetry collector that gets the
account's entries as log records. An account can have several. Spacelift's
schema describes the operations, its documentation doesn't mention them, and
they can't be observed on its Free plan (C402).

These rules are the reference's:

- **Protocol.** `OTLP_HTTP`, OTLP logs over HTTP with a protobuf body, is the
  only one.
- **Saving.** A destination is created, and a change of its endpoint or
  headers is saved, only when the endpoint accepts a test event.
- **Headers.** Their names are kept in lower case and answered; their values
  never are. An update keeps the headers it doesn't name, and a name in both
  `setHeaders` and `removeHeaderNames` is set. Moving the endpoint to another
  scheme, host or port needs every kept header given again in `setHeaders`,
  so that no header reaches a server it wasn't meant for.
- **Listing** is oldest first.
- **States.** `ACTIVE` or `PAUSED`, with the time it changed. A paused
  destination has a reason: `REQUESTED` by an admin, `SETTINGS_REJECTED` when
  the endpoint kept refusing its settings, `DELIVERY_FAILING` when deliveries
  kept failing otherwise, or `OTHER`; and the last delivery error, with the
  HTTP status, if one came, and what the endpoint answered.
- **Pausing.** A batch already on its way can still arrive. A destination an
  admin paused never gets the entries it missed, also when infraweave had
  paused it before. Pausing one that an admin paused changes nothing.
- **Resuming.** A destination infraweave paused gets the entries it missed
  and then the later ones; one an admin paused starts at the next entry. The
  endpoint isn't tested first. Resuming an active destination changes
  nothing.
- **Testing** works in any state and changes nothing. The test event is no
  entry of the account. An endpoint that refuses it or doesn't answer is
  reported in the result's `error`, not as an error of the operation.

These are infraweave's own:

- **Endpoint.** It passes the egress guard and the endpoint checks of
  [HTTP delivery](#http-delivery).
- **Headers** are sealed ([0013](0013-secrets-at-rest.md)).
- **Endpoint path.** The endpoint is the whole URL of the collector's logs
  endpoint, usually ending in `/v1/logs`. Nothing is added to it.
- **Records.** One log record per entry. Its body has the fields of the
  webhook's payload, its event name is `infraweave.audit_trail.entry`, and
  its attribute `infraweave.audit.entry_id` is the entry's ID, by which a
  receiver tells a repeated batch. A test event is one record with the
  attribute `infraweave.audit.test`. A collector that takes a batch in part
  isn't sent it again, as OTLP asks, and the server's log says how many
  records it dropped.
- **Shipped entries.** A destination gets the entry of its own creation or
  resume and those after it, and run state changes are never sent to one.
- **Batches.** `batchSize` defaults to 100 and is between 1 and 1000.
- **Order.** Each destination ships from its own cursor, in the audit
  webhook's order and by its back-off, and the cursor advances after a 2xx.
- **Automatic pause.** Three answers of 400, 401 or 403 in a row pause the
  destination with `SETTINGS_REJECTED`. After
  `audit.destination.max_attempts` (default 20) failed attempts of any kind
  it pauses with `DELIVERY_FAILING`. It never skips a batch, as the webhook
  does, because a pause keeps the missed entries for the resume. The pause
  raises an `internal_error`. A change of its settings starts both counts
  afresh.
- **Retention still applies.** Entries past `audit.retention` are deleted
  even if a paused destination hasn't had them.

### Features

These features of the catalogue that
[0021](0021-capability-scope-and-supersession.md) defines gate this record's
operations and sinks; 0021's mapping table traces each to the reference
value it covers
([0021, mapping](0021-capability-scope-and-supersession.md#mapping-from-billingtierfeature)).
A caller whose entitlement lacks one sees `403 feature-disabled` or `403
feature-not-in-tier`, as decision
[0022](0022-api-errors-and-update-semantics.md) defines, and gated
background work pauses rather than failing (0021).

| Feature | Kind | Gates | While unavailable |
|---|---|---|---|
| `notification-policies` | option | The `NOTIFICATION` policy type: creating such policies, and their evaluation | Events skip policy evaluation; internal errors still reach the inbox |
| `notifications` | capability | The notification inbox operations | Inbox entries are still recorded |
| `slack` | capability | The Slack operations, messages and commands | Slack rules and subscriptions are skipped; commands are refused |
| `teams` | capability | The Teams operations, messages and commands | Teams rules and subscriptions are skipped; commands are refused |
| `webhooks` | capability | Named and per-stack webhook operations and deliveries | No HTTP deliveries are created |
| `audit-trail` | capability | The audit trail operations, the organization's listing, the audit webhook and the destinations | Entries are still recorded; shipping pauses |

Each event stream belongs to the capability of its polling equivalent, and
the Flows triggers sink requires `flows-engine`, with nothing delivered to
flows while the account's organization lacks it ([0018](0018-flows-runtime.md)).

### Storage

The tables that exist hold the outbox, its fan-out and the audit trails:

| Table | Key | Purpose |
|---|---|---|
| `events` | `(account, id)` | The outbox, and the replay source for streams |
| `event_consumptions` | `(account, event, consumer)` | The consumers an event was fanned out to, so a fan-out that runs twice enqueues none twice |
| `event_deliveries` | `(account, event, sink, target, rule_index)` | Fan-out idempotency, the rule to deliver, and its state and reason |
| `worker_usage_assessments` | `account` | The day last assessed and whether usage was over the threshold |
| `notifications` | `(account, id)` | The inbox |
| `webhooks` | `(account, id)` | The endpoints: kind `named`, `stack` or `audit`, with its sealed signing secret |
| `webhook_secret_headers` | `(account, webhook, name)` | A webhook's sealed header values |
| `webhook_deliveries` | `(account, id)` | One row per request to a webhook: status, and sealed headers and error. Its bodies are in the `deliveries` store |
| `webhook_failure_counts` | `(account, webhook)` | Consecutive failures for auto-disable |
| `audit_trail_entries` | `(account, id)` | The account's trail |
| `organization_audit_trail_entries` | `(organization, id)` | The organization's trail: entries with an organization and no account |
| `audit_ship_cursors` | `(account, receiver)` | The position the audit webhook or a destination has come to, the failed attempts at the next entry, and whether it is held by a pause |
| `audit_trail_destinations` | `(account, id)` | An OpenTelemetry destination: its endpoint, sealed headers, batch size, state, pause reason and last error |
| `audit_run_state_changes` | `(account, event)` | Run state changes still to be sent to an audit webhook with `includeRuns`; deleted once sent, or after `audit.retention` |
| `vcs_pr_comments` | `(integration, repository, pull request, deduplication key)` | Comment ID to edit; decision [0012](0012-vcs-integration-model.md) owns it |
| `slack_integrations` | `account` | The connected workspace, with its sealed bot token |
| `slack_app_config` | `account` | The account's own Slack app: its ID in the inbound address, client ID, and sealed client and signing secrets |
| `slack_oauth_states` | state hash | An attempt to connect a workspace: who started it, with which app, and its expiry |
| `slack_messages` | `(account, workspace, channel, run or thread key)` | `ts`, `last_state_version`, whether it shows the planned changes, and whom it mentions; pruned 90 days after its last change |
| `stack_slack_subscriptions` | `(owner, workspace, channel)` | The Slack channels subscribed to a stack or module, and their names |
| `slack_requests` | `(account, SHA-256 of the body)` | A command or button once however often Slack sends it: the sealed request, which holds the address of its answer, and the answer once given; pruned after 24 hours |
| `teams_app_config` | `account` | The account's own bot: its ID in the inbound address, tenant, app ID, sealed client secret and cloud |
| `teams_integrations` | `(account, team)` | A connected team, its name, the bot in it and the checked address its messages go to; unique per bot and team |
| `teams_channels` | `(account, team, channel)` | A team's channels, their names and when Microsoft says each last changed |
| `teams_connect_codes` | code hash | The account a code connects and its expiry; using it deletes it |
| `teams_messages` | `(account, channel, run or thread key)` | The message's ID, `last_state_version`, whether it shows the planned changes, and whom it mentions; pruned 90 days after its last change. Channel IDs are unique in all of Teams, so no team is named |
| `teams_requests` | `(account, SHA-256 of the message's or press's ID)` | A command or button once however often Teams sends it: the sealed request and the answer once it is done; pruned after a day |
| `stack_teams_subscriptions` | `(owner, channel)` | The Teams channels subscribed to a stack or module, whose names are those in `teams_channels` |

A per-stack webhook's endpoint is unique per owner. A duplicate answers 409
`already-exists` (decision 0022).

### Metrics

| Instrument | Attributes |
|---|---|
| `infraweave.events.emitted` | `kind` |
| `infraweave.events.oldest_unfanned` (seconds) | none |
| `infraweave.events.deliveries` | `sink`, `outcome` (`delivered`, `failed`, `skipped`) |
| `infraweave.events.delivery_duration` (seconds) | `sink` |
| `infraweave.events.streams` (open streams) | `stream` |
| `infraweave.events.streams_ended` | `stream`, `reason` |
| `infraweave.audit.entries` | `event_type` |
| `infraweave.audit.ship_lag` (seconds) | none |


### Policy producer and sink phases

P13 produces durable policy_evaluated/internal_error records in its caller's
transaction, with the existing run_updated Commit checks consumer. This does
not deliver notification policies, inbox messages or other sinks: P18 owns those
consumers and routing. Runs supplies committed receipts; policies never reads
runs' private tables or imports its callers to build an event. A no-run policy
failure remains an event/evaluation fact rather than creating a synthetic run.

## Rationale

- **One model for Deploy and Flows.** A run state change, a drift result, a
  policy outcome or a notification is a Flows trigger because it is an
  event like any other, fanned out in the same job. A bridge between two
  event systems would need its own delivery guarantees and its own schemas,
  and would drift from both.
- **The outbox in the change's transaction.** A delivery queued after commit
  is lost when the process dies in between. One queued before commit is
  sent for a change that rolls back. Writing the event and its fan-out job
  in the change's own transaction removes both windows. Atlantis and Digger
  show the failure this avoids
  ([27 sections 2.4](../reference/27-reference-materials.md#24-do-not-copy)
  and [5.4](../reference/27-reference-materials.md#54-do-not-copy)), and
  Terrakube the claim-and-fence intake it follows
  ([27 section 4.3](../reference/27-reference-materials.md#43-borrow)).
- **Policy input as the event document.** The notification policy contract
  is the richest description of each event it covers. Storing it once means
  policy evaluation, default payloads and Slack messages all read the same
  facts; typed schemas for the other kinds give Flows and expressions the
  same footing.
- **Server-sent events for observers.** A stream is one direction, which is
  all an observer needs; it is a plain `GET` that load balancers and
  proxies pass, browsers consume natively, and `Last-Event-ID` makes resume
  part of the protocol. A WebSocket adds an upgrade and a two-way protocol
  nobody uses here. Decision 0008 rejects server push for workers, whose
  control channel must fail over with plain polls; streams here are
  optional, and polling stays for every client that prefers it.
- **`LISTEN` and `NOTIFY` for wake-up.** Notifications arrive at commit,
  never for a rolled-back change, without a broker; the replay comes from
  the outbox the events already live in.
- **One delivery job per target.** A dead endpoint retrying for minutes
  delays only its own deliveries, and auto-disable is counted per webhook.
- **A cursor shipper for audit.** A SIEM needs entries in order and without
  gaps. A per-entry job would need per-key serial execution from the queue.
  A cursor over the table gives order and at-least-once delivery with one
  job per account.
- **Audit recorded even when `audit-trail` is unavailable.** Recording
  costs one insert, and an account whose organization gains the feature
  later gets the history.
- **Rejected: a message broker** (NATS, Kafka) for fan-out or streams. It
  adds a dependency that self-hosted Spacelift made optional in its v3
  reference architecture, where a built-in PostgreSQL queue replaces SQS
  ([24 section 9.1](../reference/24-self-hosted-reference.md#91-what-v3-changed)),
  and it cannot join the change's transaction.
- **Departure from Spacelift:** Deploy events are Flows triggers natively,
  and the event kinds include drift, policy outcomes, notifications and
  worker changes.
- **Departure from Spacelift:** run logs, run state, worker pool queues and
  Flows events are also served as server-sent-event streams.
- **Departure from Spacelift:** strings a notification policy returns are
  text templates, and `logs(phase)` replaces the `spacelift::logs::*`
  placeholders ([0024](0024-expression-language.md)).
- **Departure from Spacelift:** `X-Infraweave-Delivery` and
  `X-Infraweave-Event` are added to every HTTP delivery.
- **Departure from Spacelift:** with `retryOnFailure`, network errors,
  timeouts and 429 are retried as well as 5xx.
- **A destination pauses where the webhook moves on.** The reference gives a
  destination a state to stop in and promises the missed entries on resume.
  The webhook has neither, so stopping it would hold every later entry back
  with nobody told how to release it.
- **Departure from Spacelift:** audit retention, notification retention and
  delivery retention are operator settings, not fixed values.
- **Teams as a bot, not a webhook card.** A workflow's webhook cannot edit
  the card it posted or call back with a button's press, so a run would fill
  a channel with one card per state and nobody could act on it. A bot does
  both, and it lives in the company's own tenant, so no message passes
  through anyone else.
- **An app per account.** Accounts of one installation can belong to
  different companies, whose admins will not install each other's app. The
  installation's default stays, because one company running one installation
  should enter credentials once.
- **Departure from Spacelift:** Microsoft Teams is a bot with the functions
  Slack has: a `teams` rule, channel grants, a login policy input, stack
  subscriptions and `@infraweave` commands. The rule has no
  `mention_groups`, because a bot cannot mention a Teams group. It works in
  Microsoft's commercial cloud and GCC only.
- **Departure from Spacelift:** an account can enter its own Slack app;
  Spacelift's is the installation's, or its own on SaaS.
- **Departure from Spacelift:** webhooks never reach loopback, link-local or
  metadata addresses, `ftp` endpoints are refused, and an empty webhook name
  is refused by name.
- **Departure from Spacelift:** an `internal_error` that a delivery or a
  notification policy caused never reaches a policy.
- **Departure from Spacelift:** worker usage has no burst budget.
- **Departure from Spacelift:** worker usage events require an
  operator-set limit, `events.worker_usage.limit` with
  `events.worker_usage.percentile`. Spacelift raises them only for
  negotiated contracts, and infraweave has none. Without a limit the event
  is never raised.

## Constraints

- **Transactional enqueue.** The outbox relies on decision 0011 enqueuing
  inside the caller's transaction, which its own queue does.
- **One `LISTEN` connection per replica.** Each `serve` replica holds one
  database connection outside its pool for notifications; on reconnect it
  replays from the last event ID it routed.
- **Stream resume is bounded** by `events.retention`; a client away longer
  refetches by polling.
- **Worker usage samples.** The worker usage assessment reads the
  per-minute `worker_pool_samples` that decision
  [0008](0008-run-execution-and-worker-protocol.md#pool-samples) records,
  through the workers domain's `api/` package, never the table.
- **Captures may move choices.** C180 to C184 may change the choices marked
  as infraweave's above. Each change is an amendment to this record and a
  fixture under `test/acceptance/`. Of C170 to C179 only C175 could be
  observed; the others need a paid plan and stand as chosen here.
- **Chat needs a public address.** Slack and Microsoft call infraweave for
  commands and buttons, so an installation they cannot reach only posts and
  edits messages.
- **SaaS host names.** Spacelift's Datadog and Teams modules build run URLs
  from SaaS host names and its log placeholders, so they need their
  `policy.rego` edited before use with infraweave.
- **Out of scope.** The usage read models and CSV export
  ([19 section 11](../reference/19-events-notifications-audit.md#11-usage-data-and-usage-export))
  and the Prometheus exporter's metrics
  ([0017](0017-observability-and-health.md)) are not decided here.
  Sending usage data to Spacelift answers 403 `installation-unsupported`
  ([0021](0021-capability-scope-and-supersession.md)).

## Verification

- Unit tests in `internal/events`:
  - `TestUnitSignature` checks the HMAC-SHA256 header against GitHub's
    published vector: secret `It's a Secret to Everybody`, body
    `Hello, World!`, signature
    `sha256=757107ea0eb2509fc211221cce984b8a37570b6d7586c22c46f4379c8b043e17`.
    It also checks the FIPS mode.
  - `TestUnitHeaderPrecedence` and `TestUnitMessageTemplates` (`logs(phase)`
    truncation, escapes).
  - `TestUnitRetrySchedule` and `TestUnitAutoDisable`.
  - `TestUnitGroupingKey` and `TestUnitPolicySelection`, which covers the
    four kinds the notification policy reads.
  - `TestUnitEventSchemas` validates each kind's emitted document against
    its served schema and fails when a kind has no schema.
- `TestUnitNotificationInputConformsToContract` validates each event document
  the policy reads against the `NOTIFICATION` entry of the policy contract,
  pinned or held as a fixture as PD-14 decides.
- `TestUnitAuditActionsCoverMutations` fails when a mutating operation in
  `api/api.openapi.yaml` lacks `x-infraweave-audit-action`.
- `test/acceptance/features/events/webhooks.feature` (`@postgres`,
  `@objectstore`) runs against a chi receiver started by the test. It
  covers signed deliveries, secret headers, retries on 5xx, auto-disable
  after 10 failures with its inbox entry, the delivery log, a per-stack
  webhook on a run, and at-least-once delivery when a node is stopped
  mid-delivery.
- `test/acceptance/features/events/notifications.feature` (`@postgres`):
  inbox grouping, dismissal per item, group and all, retention, and a
  notification policy routing a run to the inbox and to a webhook with a
  message template.
- `test/acceptance/features/events/streams.feature` (`@postgres`,
  `@objectstore`): run logs and run state streamed from two `serve`
  replicas, resume with `Last-Event-ID` after a replica stops, `reset`
  past retention, a permission revoked mid-stream, the per-identity limit,
  and polling returning the same data.
- `test/acceptance/features/events/audit_search.feature` (`@postgres`): the
  search, its filters and paging, and retention. Each domain's own features
  assert the entries its operations record, with secrets sanitized; the
  `runs` features assert a run's.
- `test/acceptance/features/events/audit_webhook.feature` (`@postgres`):
  verification on `auditTrailSetWebhook`, and ordered shipping across a
  receiver that fails three times.
- `test/acceptance/features/events/audit_destinations.feature` (`@postgres`)
  runs against a collector started by the test: batches in order, the test
  event, each pause reason, and both kinds of resume.
- `test/acceptance/features/events/slack.feature` (`@postgres`) runs against a
  chi server modelling Slack's Web API. It covers inbound signature checks
  and connecting. `slack_messages.feature` (`@postgres @objectstore @vcs`)
  covers message editing per run, threading and stale-update suppression, and
  `slack_actions.feature`, with the same tags, every command and button with
  its answer and each way a channel or person gets access.
- `test/acceptance/features/events/teams.feature` (`@postgres`) covers the
  same against a chi server modelling Microsoft's login, signing keys and
  bot REST API, and each token check. `teams_messages.feature` covers what
  `slack_messages.feature` does, and `teams_actions.feature` what
  `slack_actions.feature` does, with copied and changed cards besides.
- `test/acceptance/features/events/chat_access.feature` (`@postgres`): channel
  grants for both apps, and one grant per channel.
- `flows/deploy.feature` of [0018](0018-flows-runtime.md) covers Deploy
  events reaching Flows triggers.

## References

- [19](../reference/19-events-notifications-audit.md): sections
  [2](../reference/19-events-notifications-audit.md#2-the-notification-inbox),
  [3](../reference/19-events-notifications-audit.md#3-the-notification-policy),
  [4](../reference/19-events-notifications-audit.md#4-slack),
  [6](../reference/19-events-notifications-audit.md#6-named-webhooks),
  [7](../reference/19-events-notifications-audit.md#7-stack-and-module-webhooks),
  [8](../reference/19-events-notifications-audit.md#8-the-audit-trail)
  and [12](../reference/19-events-notifications-audit.md#12-tier-gates).
- [06 section 5.1](../reference/06-spacectl-and-clients.md#51-log-streaming):
  how Spacelift's client follows logs by polling.
- [23 section 15](../reference/23-flows.md#15-spacelift-deploy-integration):
  Spacelift's Deploy blocks in Flows.
- [26 section 3](../reference/26-scope-and-tiers.md#3-billingtierfeature): gating values.
- [27 section 4.3](../reference/27-reference-materials.md#43-borrow): Terrakube's durable intake.
- [28 section 12.9](../reference/28-data-model.md#129-events): tables.
- [30](../reference/30-open-questions.md#captures-needed): captures C169 to C184.
- WHATWG HTML, [server-sent events](https://html.spec.whatwg.org/multipage/server-sent-events.html):
  the stream format and `Last-Event-ID`.
- PostgreSQL, [`NOTIFY`](https://www.postgresql.org/docs/current/sql-notify.html):
  delivery at commit.
- GitHub, [validating webhook deliveries](https://docs.github.com/en/webhooks/using-webhooks/validating-webhook-deliveries): the signature mechanism Spacelift cites.
- Slack, [verifying requests from Slack](https://api.slack.com/authentication/verifying-requests-from-slack).
- Microsoft, [authenticating bot requests](https://learn.microsoft.com/en-us/azure/bot-service/rest-api/bot-framework-rest-connector-authentication):
  the issuer, audience, signing keys and `serviceurl` claim.
- Microsoft, [updating a bot's message](https://learn.microsoft.com/en-us/microsoftteams/platform/bots/how-to/update-and-delete-bot-messages).
