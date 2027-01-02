# 0017: Observability and health

Status: Accepted

## Context

Operators of a self-hosted platform need logs they can search, traces
that follow a run from the API call to the worker, metrics they can alert
on, and probes an orchestrator can trust. Spacelift's self-hosted product
sets the expectations infraweave's users bring
([24 section 3.6](../reference/24-self-hosted-reference.md#36-observability)):

- every component logs JSON to stdout and stderr;
- traces and metrics go to one vendor chosen by `OBSERVABILITY_VENDOR`
  (Datadog, AWS, OpenTelemetry over OTLP gRPC, or disabled), honoured by
  server, drain and workers;
- probes live on a separate instrumentation port, `8080`, with
  `GET /readiness` on the server and `GET /startup` on the drain
  ([24 section 2.1](../reference/24-self-hosted-reference.md#21-process-inventory));
- workers upload traces, CPU profiles and JSON logs to a run observability
  bucket.

Account-level metrics come from a separate process, `spacelift-promex`,
which answers each Prometheus scrape by querying the GraphQL API and
publishes a fixed set of gauges with defined failure semantics
([19 section 10](../reference/19-events-notifications-audit.md#10-the-prometheus-exporter)).
That exporter cannot talk to infraweave, which serves no GraphQL (decision
[0001](0001-rest-first-spacelift-surface.md)), yet dashboards and alerts
built on its metric names exist.

infraweave's server binary runs as `infraweave serve`, `infraweave
scheduler`, or both in `infraweave all`, and worker hosts run `infraweave
launcher` ([0004](0004-repository-architecture.md)). Each process mode depends on
different things, so one probe cannot serve all of them.

## Decision

Telemetry lives in `internal/platform/observe` (decision 0004). It never
fails a request, a job or a run.

### Logging

- **Library and format.** `log/slog`, JSON to stdout, one object per line.
  `log.format: text` gives the human-readable handler for local work.
  `log.level` is `debug`, `info` (default), `warn` or `error`, and can be
  changed at runtime through `SIGHUP`, which re-reads only that key.
- **Standard fields** on every line, from a base handler and the request or
  job context:

| Field | Value |
|---|---|
| `time`, `level`, `msg` | slog's own, RFC 3339 with nanoseconds, UTC |
| `service` | `infraweave` |
| `mode` | the process mode: `serve`, `scheduler`, `launcher`, `vcs-agent` or `flows-agent`; `serve,scheduler` for `infraweave all` |
| `version` | the build version from `internal/platform/buildinfo` |
| `request_id` | on lines inside an HTTP request |
| `trace_id`, `span_id` | when a span is active |
| `principal` | the authenticated principal's ID, never a name or e-mail |
| `run_id`, `stack_id`, `module_id`, `worker_pool_id`, `job_kind` | when the context carries them |

- **Access log.** One `info` line per request after it completes: `method`,
  `route` (the chi route pattern, not the raw path), `status`, `bytes`,
  `duration_ms`, `remote_addr`, `user_agent`. Request and response bodies
  are never logged, at any level.
- **Request IDs.** The API accepts `X-Request-Id` when it is 1 to 128
  characters of `[A-Za-z0-9._-]`, and otherwise generates a random 128-bit
  ID in base32. The ID is echoed in the `X-Request-Id` response header,
  added to every log line of the request, and recorded as the span
  attribute `infraweave.request_id`. Problem bodies carry it in
  `instance` ([0022](0022-api-errors-and-update-semantics.md)).
- **Redaction.** A wrapping `slog.Handler` applies before any output:

| Rule | Effect |
|---|---|
| A value of a type that holds a secret (the sealed-value types of decision 0013, API key secrets, tokens, private keys) | its `LogValue` returns `[redacted]` (decision 0013); no code path can print the plaintext through slog |
| An attribute whose key, case-folded, is `authorization`, `cookie`, `set-cookie`, `password`, `secret`, `token`, `private_key`, `client_secret`, or ends in `_secret`, `_token` or `_password` | value replaced with `[redacted]`, decision 0013's marker |
| A string value that matches the masking set of decision 0013 for the current run (secret environment variables and mounted files) | the matched substrings replaced as run logs replace them |
| Header maps | only an allowlist of headers is logged (`Content-Type`, `User-Agent`, `X-Request-Id`, `Idempotency-Key`) |

  Run logs are product data, stored and masked under decisions 0008 and
  0013; this section covers the process logs only.
- **Rate limiting.** Repeated warnings from one source (an unreachable
  exporter, a failing webhook endpoint) log once per minute per source with
  a `suppressed` count.

### Traces

- **SDK and export.** The OpenTelemetry Go SDK with the OTLP exporter.
  `telemetry.traces.exporter` is `none` (default) or `otlp`;
  `telemetry.otlp.endpoint` and `telemetry.otlp.protocol` (`grpc`, the
  default, or `http/protobuf`) select the collector. When a key is unset,
  the standard `OTEL_EXPORTER_OTLP_*` variables apply, so a Datadog Agent,
  an ADOT collector or Grafana Alloy receives traces without infraweave
  knowing which vendor it is.
- **Resource.** `service.name` is `infraweave-<mode>` (or `infraweave` for
  `infraweave all`), plus `service.version`, `service.instance.id` (a
  random ID per process) and `deployment.environment.name` (the
  semantic-convention name that replaces the deprecated
  `deployment.environment`) from `telemetry.environment`.
- **Sampling.** Parent-based with a trace-ID ratio of
  `telemetry.traces.sample_ratio` (default `0.1`). An incoming
  `traceparent` from an API client is recorded as a span link, not used as
  the parent, unless `telemetry.traces.trust_incoming: true`: an
  unauthenticated caller must not decide what is sampled.
- **Spans.**

| Source | Spans |
|---|---|
| HTTP server | one per request, named by the chi route pattern, with the OpenTelemetry HTTP semantic conventions |
| HTTP clients | VCS providers, webhook deliveries, cloud token exchanges, AI providers, the registry's upstreams |
| PostgreSQL | a pgx tracer: one span per query, statement text without arguments |
| Object storage | one per operation, with bucket and key prefix, never the object |
| Work queue | one span per job run; the enqueuing transaction's trace context is stored with the job (decision 0011) and the job span links to it |
| Policy engine | one per evaluation, with policy type and decision outcome (decision 0009) |

- **Propagation into runs.** A run stores the trace context of the request
  or job that created it. The worker protocol (decision 0008) carries it
  as W3C `traceparent` and `tracestate` in the run's specification for its
  first execution on a worker. A later execution, which applies or plans
  again after a wait, and a run with no stored context start a trace of
  their own. The runner records a root span for each execution, below it one
  span per state and below that one per hook, and passes `TRACEPARENT` and
  `TRACESTATE` to the run's commands, so tools that honour the OpenTelemetry
  environment carrier join the trace. OpenTofu 1.10 or later sends the
  runner its own spans over a loopback port, unless the run's environment
  sets `OTEL_TRACES_EXPORTER` or an `OTEL_EXPORTER_OTLP_*` variable itself.
- **A run's spans.** The runner masks the spans' texts as it masks the log
  and uploads each state's before it reports the state, whatever the
  server's exporter and sampling
  ([0008](0008-run-execution-and-worker-protocol.md#logs-and-artifacts)).
  `runTraceSpans` reads them, and `Run.otelTraceForJaegerDownloadURL` links a
  file of them that Jaeger opens. With `launcher.telemetry.otlp.endpoint` set,
  the runner also exports the spans of a sampled trace to that collector;
  an export that fails is logged and changes nothing about the run.

### Run diagnostics

Once a run of OpenTofu 1.10 or later ends, a job measures the spans it
recorded and stores the figures, which `runWorkerMetrics` answers.

- **Figures.** Each state's length, its five slowest hooks and resources, its
  failed resources by type and its errors; the run's five slowest provider and
  module installs. A run's length is the sum of its states', so the time it
  waited for a worker or a person isn't in it.
- **Comparison.** The figures stand beside the 95th percentile of the stack's
  finished tracked runs that applied in the 30 days before the run, or in
  `comparisonWindowDays` of 1 to 90. A duration has no percentile until three of
  those runs measured it.
- **Slow.** A duration is slow when it takes more than twice the percentile
  and at least 10 seconds longer; its severity is then `MAJOR`.
- **Outcome.** `Run.workerFindings` is null until the run ends. Its category is
  `Failed`, `Interrupted` (stopped, canceled, discarded or skipped), `Slow` (the
  run or a state was slow), `Finished` (with findings) or `Healthy`.
- **Findings,** judged once, over 30 days, when the run is measured:

| Finding | Severity | When |
|---|---|---|
| `SlowState` | `MAJOR` | a state was slow |
| `ProviderVersionConflict` | `MAJOR` | the run installed one provider at several versions |
| `ProviderVersionChange` | `MINOR` | a provider's version differs from the stack's last measured tracked run |
| `ProviderRegistryDuplicate` | `MINOR` | one provider came from both `registry.opentofu.org` and `registry.terraform.io` |
| `SlowProviderInstallCacheDisabled` | `MINOR` | on a private pool and without a provider cache, an install was slow beside the stack's own earlier installs of that provider |

- **Status.** `observabilityStatus.metrics` is `NOT_ELIGIBLE_TERRAFORM_VENDOR`
  for Terraform, `NOT_ELIGIBLE` for any other tool, for OpenTofu before 1.10
  and for a run no worker took, `PROCESSING` until the figures are stored,
  `AVAILABLE`, and `UNAVAILABLE` when the run left no spans or an hour has passed
  without figures.
- **Deletion.** Deleting a run's logs deletes its figures and findings, which
  hold the tool's messages. Its durations stay for later runs to be compared
  with.

Two of these rules are infraweave's own (DV-166): every slow state is `MAJOR`,
and a provider's install is slow by the same test as a state.

### Metrics

- **API.** Code records metrics through the OpenTelemetry metric API.
  Instrument names follow `infraweave.<area>.<name>`; instruments from
  OpenTelemetry instrumentation libraries keep their semantic-convention
  names (`http.server.request.duration` and the like).
- **Export.** The Prometheus exporter for the OpenTelemetry SDK serves
  `GET /metrics` on the admin listener (`:9090`), so
  `infraweave.queue.oldest_pending` appears as
  `infraweave_queue_oldest_pending_seconds`. `telemetry.metrics.exporter:
  otlp` pushes the same instruments to the OTLP endpoint as well.
- **infraweave's own metrics:**

| Instrument | Kind | Attributes |
|---|---|---|
| `infraweave.runs.transitions` | counter | `run_type`, `from`, `to` |
| `infraweave.runs.duration` | histogram, seconds | `run_type`, `final_state` |
| `infraweave.runs.pending` | gauge | `worker_pool_id` |
| `infraweave.workers.connected` | gauge | `worker_pool_id`, `status` (`idle`, `busy`, `drained`, `offline`, the worker statuses of [0008](0008-run-execution-and-worker-protocol.md)) |
| `infraweave.queue.jobs` | gauge | `queue`, `kind`, `state` |
| `infraweave.queue.oldest_pending` | gauge, seconds | `queue` |
| `infraweave.queue.attempts` | counter | `kind`, `outcome` |
| `infraweave.queue.claim_latency` | histogram, seconds | `queue` |
| `infraweave.policy.evaluations` | counter | `type`, `outcome` |
| `infraweave.policy.duration` | histogram, seconds | `type` |
| `infraweave.state.locks` | gauge | none |
| `infraweave.ratelimit.rejections` | counter | `cost_class` |
| `infraweave.db.pool.connections` | gauge | `state` (`acquired`, `idle`, `total`, and `max`, what `database.max_conns` allows) |
| `infraweave.telemetry.export_failures` | counter | `signal` (`traces`, `metrics`, `logs`) |
| `infraweave.build.info` | gauge, always 1 | `version`, `commit`, `goversion` |
| `infraweave.integrity.orphans` | gauge | `column`, the column that holds IDs whose row is gone ([0004](0004-repository-architecture.md)) |

The instruments of platform health are in
[its own section](#platform-health). The records that own an area define its
instruments under the same rules:
[0015](0015-events-notifications-webhooks-audit.md) the `infraweave.events.*`
and `infraweave.audit.*` instruments,
[0012](0012-vcs-integration-model.md) `infraweave.vcs.webhook.rejected`, and
[0021](0021-capability-scope-and-supersession.md) `infraweave.features.skipped`.

- **Cardinality.** Attribute values come from code constants or from sets
  the operator bounds (worker pools). Stack, run, user and request IDs are
  never metric attributes; they belong on spans and log lines.

### Account metrics

- **Endpoint.** `GET /metrics/accounts` on the admin listener of the `serve`
  process mode serves every series `spacelift-promex` publishes
  ([19 section 10](../reference/19-events-notifications-audit.md#10-the-prometheus-exporter)),
  under infraweave's names: the `spacelift_` prefix becomes `infraweave_`,
  as decision [0001](0001-rest-first-spacelift-surface.md) renames provider
  resources, and types, labels and units stay as promex has them. Every
  series also carries an `account` label, the account's slug, and an
  `organization` label, its organization's slug, because one installation
  hosts many organizations and accounts
  ([0007](0007-authorization-spaces-and-roles.md#tenancy)). A separate
  path keeps installation-wide series off the per-process `/metrics`, so the
  operator scrapes them through one Service target instead of once per
  replica.
- **Sources.** Each collector is computed at scrape time from infraweave's
  own tables, by the same queries that answer the REST equivalents of the
  GraphQL fields promex reads:

| Collector | infraweave source |
|---|---|
| `publicworkerpool` | the public worker pool of decision 0008 when one is configured; otherwise zeros, as Spacelift's self-hosted exporter reports |
| `workerpools` | worker pools and their registered workers: pending runs, busy workers, workers, drained workers |
| `usage` | the `usage` read: the trailing 30-day window as start and end, run minutes on private and public worker pools times 60, and seats in use by the account's users and keys ([19 section 11](../reference/19-events-notifications-audit.md#11-usage-data-and-usage-export)); the organization's pooled seat count is the `Organization` tag's usage read ([0021](0021-capability-scope-and-supersession.md#limits)), because a member admitted by two accounts holds one seat |
| `aggregates` | the `metrics` read, whose schema Spacelift calls `SpaceliftMetrics` and infraweave serves as `AccountMetrics` (0001's rename table): stacks by state, resources by drift, average stack size, and average and median run duration in nanoseconds, the unit Spacelift uses despite the name |

- **Configuration**, mirroring promex's flags:
  `telemetry.account_metrics.enabled` (default `true`),
  `.collectors` (default all but `aggregates`), `.scrape_timeout` (default `5s`, one
  deadline for the whole scrape) and `.partial_scrapes` (default `false`).
  Collectors run concurrently.
- **Failure semantics** are promex's: in strict mode any failed collector
  answers HTTP 500 naming it; with `partial_scrapes` the healthy
  collectors' series and every health series are served with 200, and 500
  only when none succeeds. `infraweave_scrape_collector_success`,
  `_supported`, `_duration_seconds`, `infraweave_scrape_duration_seconds`
  and `infraweave_build_info` (carrying infraweave's version) are computed
  as promex computes their counterparts. `aggregates` is not supported until
  the `metrics` read exists: an operator who names it gets promex's answer for
  an unsupported collector, and its `_supported` series reads 0. An account
  without a limit on public workers has no parallelism series. A collector
  disabled by configuration is absent, not unsupported.

### Health

The admin listener (`server.admin_listen`, default `:9090`) serves the
probes. It is never routed through ingress and needs no credentials; the
API listener serves no probe.

| Probe | Answers 200 when | Answers 503 when |
|---|---|---|
| `GET /livez` | the process serves HTTP | never while the process runs; a hung process fails by timeout |
| `GET /startupz` | every startup check of the process's modes has passed once | until then; it never returns to 503 |
| `GET /readyz` | every readiness check of the process's modes passes and shutdown has not begun | otherwise |

Checks per process mode:

| Process mode | Startup checks | Readiness checks |
|---|---|---|
| `serve` | config decoded; schema at the version this binary expects (decision 0005); signing keys loaded (decision 0006); object storage bucket reachable | PostgreSQL answers `SELECT 1` through the pool |
| `scheduler` | as `serve`; every queue kind has a registered handler | PostgreSQL answers; the lease loop has completed a poll within twice its interval |
| `launcher` | registered with the server with a valid pool token; the container runtime (Docker or Kubernetes) answers | the server answered a poll within three poll intervals; the runtime answers |
| `vcs-agent` | connected to the server with a valid VCS agent pool token (decision 0012) | the server answered a poll within three poll intervals |
| `flows-agent` | connected to the agent gateway with a valid Flows agent pool token; the container runtime answers ([0018](0018-flows-runtime.md)) | the gateway socket is open; the runtime answers |

- Each check runs with a 2-second timeout, and results are cached for one
  second so that frequent probing does not load the database.
- Object storage is a startup check only. When it fails later, the
  operations that need it fail with their own errors and a degraded entry
  appears in `/readyz?verbose`, but the process stays ready: removing every
  replica from the load balancer would turn a storage outage into a total
  outage. The check asks each bucket for an object that no one stores, so it
  needs no permission beyond the server's own, and runs with the heartbeat
  every 15 seconds, never within a probe.
- `/readyz?verbose` and `/startupz?verbose` answer JSON
  `{"status": "ok"|"fail", "checks": {"<name>": {"status": …, "error": …}}}`.
  Without `verbose`, the body is `ok` or `fail`.

### Platform health

Every health signal is an OpenTelemetry signal first, and a product view
reads the same figures. Spacelift's documentation (read on 2027-01-01) sets
the floor: operators watch the CPU and memory of the server and the drain,
the load balancer's response time and share of 5xx answers, the database's
CPU, memory and connections, and queue length; the Kubernetes controller has
metrics for its workers; and a named webhook shows its deliveries. Each
subject below says what is above that floor. All of that is infraweave's own.

#### Outgoing dependencies

Above the floor. Every outgoing HTTP call of a server process goes through
one layer, which names the dependency from a fixed list: `vcs.github`,
`vcs.gitlab`, `vcs.bitbucket_cloud`, `vcs.bitbucket_datacenter`,
`vcs.azure_devops`, `vcs.git`, `cloud.aws`, `cloud.azure`, `cloud.gcp`,
`objectstore`, `kek`, `signer`, `slack`, `teams`, `webhook`,
`audit_webhook`, `audit_destination`, `oidc`, `saml`, `github_oauth`,
`registry.source` and `vendor.index`.

| `outcome` | The answer |
|---|---|
| `ok` | 2xx or 3xx |
| `unauthorized` | 401 or 403 |
| `throttled` | 429 |
| `client_error` | any other 4xx |
| `server_error` | 5xx |
| `unreachable` | none came |

#### Integration status

Above the floor, except that named webhooks keep the delivery log and the
automatic disabling of
[0015](0015-events-notifications-webhooks-audit.md#http-delivery) and gain
nothing here.

- **Where.** Each VCS, AWS and Azure integration, the account's Slack
  integration and its Teams integration carry `health`: `status`
  (`UNKNOWN`, `HEALTHY` or `FAILING`), `lastSuccessAt`, `lastFailureAt` and
  `lastError`. Its `code` is the HTTP status or `unreachable`, and its
  `message` the first 512 characters of the provider's answer, less any
  credential the request carried.
- **Slack** answers most refusals with 200 and an error of its own. An error
  about the app's token or its scopes is `unauthorized`, and the `code` is
  Slack's error.
- **A young Azure application's** refusals don't count. Microsoft Entra
  refuses a new application until it has reached every directory server,
  and infraweave waits for that.
- **Rule.** `unauthorized`, `server_error` and `unreachable` are failures.
  `throttled` and `client_error` are neither a failure nor a success: the
  provider answered, and the request may have been at fault. Three failures
  in a row set `FAILING`; one success sets `HEALTHY`. The count is in the
  database, so replicas agree on it.
- **Notice.** The change to `FAILING` raises one `internal_error`
  ([0015](0015-events-notifications-webhooks-audit.md#inbox)). A recovery
  raises none. The error a failed job raises is separate and unchanged.
- **Operators only.** GCP credentials belong to a stack, and OIDC and SAML
  settings to the organization, so neither has an account's integration to
  show a status on; both are in the metrics. The same rule keeps a status,
  under no account, of `objectstore`, `kek` and `signer`. Their `FAILING`
  raises no `internal_error`, because no account's inbox is theirs; the
  operator reads it in the installation's status.

#### Workers

The controller's worker and creation metrics are the floor; the rest is
above it.

- **The poll** carries the launcher's `version` and its `resources`, which
  decision [0008](0008-run-execution-and-worker-protocol.md#the-worker-api)
  defines. The server keeps the latest of each worker.
- **The API** shows a worker's `version`, `os`, `arch`, `lastSeenAt`,
  `versionStatus` and `resources`, and a pool's `outdatedWorkers`, the count
  that isn't `CURRENT`.

  | `versionStatus` | The launcher's minor version |
  |---|---|
  | `CURRENT` | the server's or newer, or the server is no release |
  | `BEHIND` | the one before the server's |
  | `UNSUPPORTED` | older, which a server upgrade can leave behind because the version is checked at registration only |

- **Metrics.** The launcher and the worker controller serve `GET /metrics`
  on their admin listeners. `launcher.telemetry.metrics.exporter` and
  `worker_controller.telemetry.metrics.exporter` are `prometheus` (default)
  or `otlp`, which also pushes.

| Instrument | Kind | Attributes |
|---|---|---|
| `infraweave.launcher.polls` | counter | `outcome` |
| `infraweave.launcher.poll.duration` | histogram, seconds | none |
| `infraweave.launcher.runs` | counter | `reason`, the container exit reasons of 0008 |
| `infraweave.launcher.run.startup.duration` | histogram, seconds | none |
| `infraweave.launcher.busy` | gauge, 0 or 1 | none |
| `infraweave.launcher.cpu.utilization` | gauge, 0 to 1 | none |
| `infraweave.launcher.memory.used`, `.memory.total`, `.disk.used`, `.disk.total` | gauges, bytes | none |
| `infraweave.workerpool.controller.worker.total`, `.worker.idle.total` | gauges | `worker_pool_id` |
| `infraweave.workerpool.controller.worker.creation.errors.total` | counter | `worker_pool_id` |
| `infraweave.workerpool.controller.worker.creation.duration` | histogram, seconds | `worker_pool_id` |
| `infraweave.workerpool.controller.run.startup.duration` | histogram, seconds | `worker_pool_id` |

A poll's `outcome` is that of an outgoing call (§ Outgoing dependencies). A
run's start-up runs from its assignment to its container's start, and a
worker's creation from its resource's to its first registration. The
controller's worker counts are its pools' `registered` and `ready` status
counts, and only the replica that leads shows them. The chart's
`metrics.enabled` adds a headless Service, so a scraper finds every replica,
and its `telemetry.otlpEndpoint` turns the push on.

#### Resources

The process, request, connection and queue figures are the floor; storage,
dead jobs and the health check gauge are above it. Every process mode, the
launcher and the controller record the OpenTelemetry Go runtime and process
metrics under their semantic-convention names, and the API listener records
`http.server.request.duration` by route pattern, method and status. The
server's own are:

| Instrument | Kind | Attributes |
|---|---|---|
| `infraweave.dependency.requests` | counter | `dependency`, `outcome` |
| `infraweave.dependency.duration` | histogram, seconds | `dependency` |
| `infraweave.workers.outdated` | gauge | `worker_pool_id` |
| `infraweave.queue.job.duration` | histogram, seconds | `queue`, `kind` |
| `infraweave.queue.dead` | gauge | `queue` |
| `infraweave.db.size` | gauge, bytes | none |
| `infraweave.db.pool.acquire_duration` | histogram, seconds | none |
| `infraweave.objectstore.bytes` | gauge, bytes | `store` |
| `infraweave.objectstore.objects` | gauge | `store` |
| `infraweave.health.check` | gauge, 1 when it passes | `check` |

A gauge that reads the database is refreshed on a timer, every 15 seconds,
because a scrape never touches the database. Every process with the
scheduler role refreshes its own, so replicas show the same figures, and a
figure not refreshed for a minute leaves the scrape rather than staying at
its last value.

#### The installation's status

Above the floor. Each server process records its mode, version, start time
and latest check results every 15 seconds. `installationStatus`,
`GET /operator/v1/status` on the operator API, answers:

- the processes seen in the last minute with their checks, and whether their
  versions and commits agree; `infraweave all` is one process of mode `serve,scheduler`;
- the status of `objectstore`, `kek` and `signer`;
- each queue's pending, running and dead jobs and its oldest pending age;
- each worker pool's workers by status.

It never replaces the probes: an orchestrator decides about one process from
that process's own answer, which doesn't need the database to be read.

A process deletes its record as it stops. The records of processes that could
not are deleted after 10 minutes.

#### Logs over OTLP

Above the floor. `telemetry.logs.exporter` is `none` (default) or `otlp`,
which sends each log line to the OTLP endpoint as well, with its trace and
span IDs as the record's own. Stdout is always written and `log.level` holds
for both. Run logs are product data and are never exported, so the launcher's
`runner output` lines stay on stdout. Lines about a failed export, and those
before the exporter starts, are on stdout alone. The launcher has
`launcher.telemetry.logs.exporter` and the worker controller
`worker_controller.telemetry.logs.exporter`.

#### Exemplars

Above the floor. `http.server.request.duration` and
`infraweave.queue.job.duration` carry the trace ID of a sampled request or
job, in the OpenMetrics format and over OTLP, so a slow bucket leads to a
trace. `GET /metrics` answers OpenMetrics to a scraper that asks for it, as
Prometheus does when its exemplar storage is on, and the plain format, which
has no exemplars, to any other.

#### Profiling

Above the floor. `server.admin_pprof` and `launcher.admin_pprof`, default
`false`, serve Go's profiling routes under `/debug/pprof/` on the admin
listener. A profile can hold secrets from the process's memory, so the
routes are off until an operator needs one, and never on the API listener.

#### Shipped monitoring

Above the floor. `deploy/monitoring` holds a Grafana dashboard, Prometheus
alert rules and an OpenTelemetry Collector configuration. A test holds their
metric names to the registered instruments, so a renamed instrument can't
leave an alert that never fires.

### Shutdown

On `SIGTERM` or `SIGINT` a server process:

1. sets `/readyz` to 503 at once;
2. waits `server.shutdown.ready_delay` (default `5s`) so load balancers
   stop routing to it;
3. stops accepting connections and drains in-flight requests for up to
   `server.shutdown.timeout` (default `30s`). Worker long-polls answer
   "no work" at once, so launchers reconnect to another replica
   (decision 0008);
4. the `serve` process mode sends `end` with reason `shutdown` to every open
   server-sent-event stream ([0015](0015-events-notifications-webhooks-audit.md)),
   and the `scheduler` process mode stops leasing jobs and hands back the
   leases it holds without counting an attempt (decision 0011);
5. flushes traces, metrics and logs, with a 5-second cap;
6. exits 0. A second signal exits at once with status 1.

The launcher's shutdown, including runs in flight, is decision 0008's; its
`/readyz` answers 503 from the first signal.

### Failure semantics

| Failure | Behaviour |
|---|---|
| OTLP endpoint unreachable or rejecting | spans, metric points and log records are dropped after the batch queue (2048 spans) fills; `infraweave.telemetry.export_failures` counts it; a rate-limited warning is logged; requests are unaffected |
| OTLP misconfigured at start | the process starts with the exporter disabled and logs an error; telemetry never blocks startup |
| A log write fails | ignored; the process does not stop for stdout |
| `/metrics` scrape during load | served from in-memory instruments; never touches the database |
| `/metrics/accounts` collector fails | promex's semantics, above |
| A readiness check times out | counts as failed for that probe |

## Rationale

- **slog and OpenTelemetry** are the standard library's logger and the
  vendor-neutral telemetry standard; every collector Spacelift's users
  deploy (Datadog Agent, ADOT, Grafana Alloy, the OpenTelemetry Collector)
  accepts OTLP, so one exporter covers them.
- **Redaction by type** is what makes it safe: a deny list of keys alone
  misses a secret logged under an unexpected name, while a sealed type
  whose `LogValue` hides it cannot be printed by accident.
- **Links for untrusted parents.** Honouring any client's `traceparent`
  would let a caller force sampling of every request and pollute traces.
- **Account metrics built in.** Mirroring promex's series under a renamed
  prefix lets an operator port a Spacelift dashboard or alert by renaming
  the prefix, without running a second process, and computing them from
  the same reads as the REST API keeps the numbers consistent with what
  users see.
- **Readiness checks only what every request needs.** PostgreSQL backs
  every API operation; object storage backs some. Failing readiness on a
  partial dependency removes capacity that could still serve.
- **Rejected: a `/health` route on the API listener.** It would be public
  through ingress and invite probing from outside; orchestrators and load
  balancers reach the admin port directly.
- **The installation's status is on the operator API**, not the admin
  listener. It answers for every process at once and names failing
  dependencies, so it needs a credential, and the admin listener has none.
- **One outgoing layer** is what makes dependency health trustworthy: an
  integration that counted its own calls would be missing from the metrics
  exactly when somebody forgot to count them.
- **Status from real calls, not from a prober.** A periodic test call would
  spend each provider's rate limit and could pass while the calls users need
  fail on another permission.
- **Rejected: vendor switches like `OBSERVABILITY_VENDOR`.** Each vendor
  SDK adds dependencies and code paths to test; OTLP reaches all of them.
- **Departure from Spacelift:** no `Datadog` or `AWS` observability
  vendor; OTLP is the only export, and Datadog and X-Ray are reached
  through their OTLP-capable agents.
- **Departure from Spacelift:** the exporter's series are served by
  infraweave itself at `/metrics/accounts`, under the `infraweave_` prefix
  and with `account` and `organization` labels, not by a separate exporter process that
  queries the API with an API key.
- **Departure from Spacelift:** probes are `/livez`, `/readyz` and
  `/startupz` on `:9090`, not `/readiness` and `/startup` on `:8080`; port
  `8080` is infraweave's API listener.
- **Departure from Spacelift:** workers upload traces and CPU profiles to
  the `run-observability` store as Spacelift's do
  ([0008](0008-run-execution-and-worker-protocol.md)), but no JSON logs,
  and can also export a run's trace over OTLP to the operator's collector.
- **Departure from Spacelift:** platform health beyond the floor above:
  dependency metrics, `health` on integrations, worker versions and
  resources on the API, `installationStatus`, logs over OTLP, profiling and
  shipped monitoring.
- **Departure from Spacelift:** no per-request query logging at `info`;
  the access log records the route pattern, never the body.

## Constraints

- The `usage` collector's window is a trailing 30 days because infraweave
  has no billing period ([0021](0021-capability-scope-and-supersession.md));
  `infraweave_current_billing_period_*` keep promex's names after the
  prefix, so ported dashboards still find them.
- Trace continuity inside the runner depends on the IaC tool honouring
  `TRACEPARENT`; infraweave makes no claim beyond the runner's spans.
- The admin listener has no authentication; deployments restrict it with
  network policy ([0020](0020-reference-deployments-and-packaging.md)).
- Metric names are a compatibility surface once released: renaming one is
  a breaking change under Conventional Commits.

## Verification

- `TestUnitRedactHandler`: each rule in the redaction table, including a
  sealed value logged under an innocuous key.
- `TestUnitRequestID`: accepted, rejected and generated IDs, echoed in the
  header and present on log lines.
- `TestUnitAccountCollectors`: each collector against fixed store
  contents, strict and partial failure modes, timeout, and the health
  series.
- `TestUnitAccountMetricNames`: the names, types and label sets served
  equal those in promex's collectors at the commit report 19 cites, with
  the prefix renamed and the `account` and `organization` labels added; the promex names are
  held as a fixture extracted under its MIT licence.
- `test/acceptance/features/platform/observability_health.feature` (`@postgres`
  `@objectstore`): startup ordering; `/readyz` failing when PostgreSQL
  stops and recovering when it returns while `/livez` stays 200; the
  shutdown sequence with a request in flight.
- `test/acceptance/features/platform/observability_metrics.feature` (`@postgres`):
  scrapes `/metrics` and `/metrics/accounts` after creating pools, stacks
  and runs and checks the values.
- `test/acceptance/features/platform/observability_tracing.feature` (`@postgres`
  `@objectstore` `@terraform`): an in-process OTLP receiver (a chi server
  for OTLP over HTTP) collects spans; a run's API request, job, launcher
  phases and runner environment share one trace ID.
- Each scenario's assertions follow [0016](0016-testing-and-acceptance.md).

## References

- [19 section 10](../reference/19-events-notifications-audit.md#10-the-prometheus-exporter): the exporter, its metrics and failure semantics.
- [24 section 2.1](../reference/24-self-hosted-reference.md#21-process-inventory) and [section 3.6](../reference/24-self-hosted-reference.md#36-observability): Spacelift's processes, probes and telemetry.
- [27 section 11](../reference/27-reference-materials.md#11-spacelifts-own-open-source-pieces): metrics from the public API, readiness on a separate port.
- <https://opentelemetry.io/docs/specs/otel/configuration/sdk-environment-variables/>
- <https://opentelemetry.io/docs/specs/otel/context/env-carriers/>
- <https://pkg.go.dev/log/slog>
