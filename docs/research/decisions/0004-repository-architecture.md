# 0004: Repository architecture and process topology

Status: Accepted

## Context

infraweave is one Go module that serves Spacelift's feature set behind a
REST API ([0001](0001-rest-first-spacelift-surface.md)). Today it holds a
served skeleton: the bundled `api` OpenAPI document, a generated strict chi
server in `internal/platform/gen/api` whose operations answer 501 through
`UnimplementedStrict`, a generated client in `pkg/client/api`, problem
details in `internal/platform/httpkit/problem`, the `serve` process mode
composed in `internal/app`, and the tooling that builds the Spacelift
reference (`internal/devtools/specref`, `internal/devtools/openapibundle`,
`internal/devtools/stubgen`, `internal/devtools/docscheck`).

The scope ([report 26](../reference/26-scope-and-tiers.md#14-provisional-phase-spine))
grows that skeleton into some twenty business domains: identity, spaces,
stacks, configuration, runs, workers, state, VCS, policies, cloud
credentials, schedules, the module and provider registry, events, vendors,
templates, resources, Intelligence and Flows. Four properties of those
domains decide the shape of the repository:

- **A run transition is a consistency unit.** It changes the run, its
  transition record, the stack lock, the queue item that moves it on, the
  policy receipts that justified it and the event other parts hear
  ([report 08](../reference/08-run-lifecycle.md#4-queueing-the-stack-lock-and-scheduling),
  [report 09](../reference/09-policies.md#8-where-each-type-is-evaluated)).
- **Policies hook into many state points** (push, approval, plan, trigger,
  notification), so the policy engine is called by runs, VCS, access and
  events, and an import cycle is easy to create.
- **Workers run on customer hosts with outbound HTTPS only**
  ([report 10](../reference/10-workers-and-execution.md#42-transports)), so
  worker-side code must not depend on server-side persistence.
- **A Flows organization is an infraweave account**, and Flows keeps its own
  projects and UUIDv7 identifiers, and Intelligence reads across every domain
  ([report 23](../reference/23-flows.md#2-resource-hierarchy),
  [report 28](../reference/28-data-model.md#what-this-means-for-infraweave)).

Spacelift's own self-hosted backend runs every process from one binary
with subcommands, sharing one PostgreSQL database
([report 24](../reference/24-self-hosted-reference.md#21-process-inventory)).

The [architecture options](../architecture-options/README.md) lay out five
complete repository shapes against these domains and compare them.

## Decision

### Repository shape: a modular monolith

infraweave uses option 5 of the architecture options,
[the modular monolith](../architecture-options/5-modular-monolith.md),
with its dependency rules as written there. In summary:

| Tree | Holds | May import |
|---|---|---|
| `internal/<domain>/` | One business domain: its constructor in the root package, a published `api/` package, its rules in `core/`, its `adapters/`, and its own migration stream | `internal/platform`, `internal/kernel`, `internal/iac` where the declared graph says so, its own tree, other domains' `api/` packages, third-party libraries |
| `internal/<domain>/api/` | Interfaces, input and output types and events other domains use | `internal/kernel`, `internal/platform/outbox`, the standard library |
| `internal/platform/` | Infrastructure with no business rules: SQL and the unit of work, the outbox, decision 0011's job queue and cron ticker, object storage, the audit write (`platform/audit`), envelope encryption and KMS signing (`platform/crypt`), the HTTP kit with problem details, the in-process operation dispatcher (`platform/httpkit/dispatch`), the generated servers, the embedded OPA runtime, the sealed formats (`platform/seal`), the expression engine (`platform/expr`), build information | no domain, no `internal/agent`, no `internal/app` |
| `internal/gateway/` | HTTP surfaces that own no data and that no domain calls: the expression editor's endpoints (`gateway/expressions`) and the console's embedded build (`gateway/console`) | `internal/kernel`, `internal/platform` |
| `internal/kernel/` | Value types shared by domain APIs: IDs, spaces, principals, the run state vocabulary | the same as `platform` |
| `internal/iac/` | Pure IaC vendor knowledge used by both the server and the worker | the same as `platform` |
| `internal/agent/` | Everything that runs on a customer host: the launcher, the runner, vendor command sets, container runtimes, log masking, the internal worker-protocol client, the VCS agent and the Flows agent | `internal/kernel`, `internal/iac`, seven named `platform` packages, among them `platform/observe` and `platform/httpkit/serve`, because every agent process mode logs, traces and answers its own probes ([0017](0017-observability-and-health.md)), `platform/seal`, because the runner seals workspaces ([0013](0013-secrets-at-rest.md)), and `platform/expr`, because it renders workflow command templates ([0024](0024-expression-language.md)); `pkg/flows/app/v1`; its own tree; never a domain, never SQL, the queue, object storage credentials or the keyring, which stays in `platform/crypt` |
| `internal/app/` | The composition root and the process modes | everything |
| `internal/ctl/` | The command tree of `infraweavectl` | `pkg/sdk`, `platform/buildinfo`, `platform/private` |
| `internal/layout/` | The declared graph, and the tests that hold the repository to this layout | the standard library |
| `internal/devtools/` | Libraries behind `tools/` (`specref`, `openapibundle`, `stubgen`) and the docs check (`docscheck`, run by `make docs-check`) | imported only by `tools/` and their own tests |
| `pkg/client/` | Generated public clients, one per served OpenAPI document | nothing under `internal/` |
| `pkg/sdk/` | The SDK of [0001](0001-rest-first-spacelift-surface.md): the hand-written layer over `pkg/client/<spec>` that every Go client uses | `pkg/client/`, the standard library and third-party libraries; nothing under `internal/` |
| `pkg/flows/appsdk/` | The Go SDK for Flows apps ([0018](0018-flows-runtime.md)) | the generated `App` stubs; nothing under `internal/` |
| `web/console/` | The console's TypeScript source ([0023](0023-console.md)); its build output is embedded by `internal/gateway/console`, which `serve` mounts | not Go; it reaches infraweave only through the REST API |

- **Boundaries.** A domain reaches another domain only through its `api/`
  package. The tests of `internal/layout` enforce it: they judge every import
  by the rules the [repository layout](../../implementation/repo-layout.md#import-rules)
  lists, and hold every domain to one shape.
- **Consistency.** Domain boundaries follow consistency: the `runs` domain
  owns every table a run transition writes, including the stack's run lock
  and run state, and commits a transition in one transaction
  ([run execution path](../architecture-options/5-modular-monolith.md#run-execution-path)).
  The same transaction writes the stack's state projection through
  `stacksapi`, so stack lists filter, sort and count by state from
  `stacks`' own table.
- **One declared graph.** Which domain may import which is written once, as
  one Go table in `internal/layout/graph.go` that lists, per domain, the other
  domains' `api/` packages it may import. Back edges (below) are bound in
  `internal/app`, not imported, so they add no edge, and the graph is
  acyclic; a cycle in the table fails the schema check. VCS reads
  effective context IDs through configuration and credential-free private pool
  metadata through workers for typed GIT_PUSH inputs; both owners precede VCS,
  and their APIs retain attachment selection and account qualification.
- **No foreign keys between domains.** A domain's tables reference its own
  tables and the platform's (`blob_objects`, `events`), and hold another
  domain's IDs as plain columns. No view reads another domain's table. Each
  domain's migration stream therefore applies on the platform stream alone,
  and its store tests migrate only those two streams. The guarantees a key
  would give are kept in code, through the owning domain's `api/`, in the
  caller's transaction:
  - **Holds.** A domain that stores another domain's ID first holds the
    referenced row: a call such as `accessapi.Spaces.Hold` takes
    `SELECT … FOR KEY SHARE` on it in the caller's transaction and answers
    `not-found` when it is gone. That is the lock PostgreSQL's own key
    check takes, so the row cannot be deleted, or its key changed, before
    the caller commits.
  - **Guards.** The owner keeps no list of who holds its rows: each
    holding domain registers a guard on the owner's `api/`, as `stacks`
    registers an `accessapi.SpaceGuard`. Before the owner deletes
    or moves a row, it locks the row `FOR UPDATE`, then asks every guard in
    a new statement of the same transaction. The lock waits for every
    transaction that holds the row, and the guard's statement then sees what
    they committed, so a hold and a delete cannot both succeed. A guard that
    answers in use refuses the delete with the owner's refusal, such as
    the `422` a space delete answers.
    A guard whose rows belong to the held row, and mean nothing without
    it, removes them instead, in the same transaction: `configuration`'s
    `stacksapi.StackGuard` deletes a deleted stack's elements and
    attachments. On a move, each guard answers what its rows would lose,
    and the owner refuses the move with `422` naming each one, as
    `stacksapi.StackGuard` and `accessapi.SpaceGuard` do for attachments a
    move would leave out of reach.
  - **Purges.** Deleting an account or an organization deletes `access`'
    rows of it in one transaction, revoking its sessions and keys, so it
    answers `404` from then on. The same transaction appends an
    `account.deleted` event per account to the outbox
    ([0015](0015-events-notifications-webhooks-audit.md)). Each domain
    that keeps rows of an account consumes the event and deletes them in
    batches, a transaction each; the outbox retries a consumer that fails
    or stops part way until it finishes
    ([0011](0011-persistent-work-queue.md)). Nothing waits for the
    purges, and `access` registers none. A purge removes rows the account
    owns whatever guards would say, since nothing outside the account can
    hold them. The nightly `integrity.orphans` task counts, per held
    column, the IDs whose row is gone, so a purge that never finishes is
    seen.
  - **Reads across domains.** A list that filters by another domain's data
    takes an ID set from that domain's `api/`, as stack search takes the
    caller's reachable spaces from `accessapi`. Data a list must also sort
    or count by is kept as a projection in the reading domain's tables,
    written through the reader's `api/` in the writer's transaction when
    the writer imports the reader, as `runs` writes a stack's state through
    `stacksapi`.
  - **Within a domain**, foreign keys stay, and `ON DELETE` rules are
    chosen per key, as [0005](0005-persistence-postgresql.md) says.
- **Cross-domain effects.** Queries, authorization and policy decisions are
  synchronous calls on `api/` interfaces. Consequences are events appended
  to a transactional outbox in the producer's transaction. The `policies`
  domain owns the input contracts and returns decisions as data; it
  imports none of its callers.
- **Operations called in process.** Flows' API Request block and
  Intelligence's `query` and `mutate` tools run a REST operation by its
  `operationId` through `platform/httpkit/dispatch`, which `internal/app`
  binds to the composed router after construction. The call passes the same
  middleware, authorization and feature gate as an external request, as the
  calling principal, and adds no edge to the declared graph.
- **Worker work that is not a stack run.** Intent operations
  ([0019](0019-ai-provider-boundary.md)) and scan runs reach a worker pool
  through `runsapi`, so workers claim every job through one path
  ([0008](0008-run-execution-and-worker-protocol.md)).
- **Inside a domain.** Every domain splits `core/` from `adapters/`, and core
  never imports adapters. A domain's root constructs and binds; rules and the
  transactions they decide in belong in `core/`, in an area named for what it
  owns. Rules with no
  I/O, such as the run transition table, priority levels, policy combination
  and version numbering, sit in packages of their own and are tested as
  tables. Each VCS provider's webhook and API shapes stay in a package of
  its own inside `vcs`, behind one normalized event.
- **Generated code.** Each spec's strict server is generated into
  `internal/platform/gen/<spec>`; `internal/app` composes the per-domain
  partial implementations by embedding, with `UnimplementedStrict` one
  level deeper. An embedded field takes its type's name, so each domain's
  root package re-exports its partial under a name of its own
  (`StacksAPI`, `RunsAPI`). An operation two domains implement makes
  the method ambiguous, and the required assertion
  `var _ api.StrictServerInterface = apiServer{}` then fails to
  compile; without the assertion the ambiguity would pass. Protocols
  that are not infraweave's REST API (VCS webhooks, the Terraform `http`
  state backend, service discovery, the registry protocols, `login.v1`)
  are hand-written chi routes that domains contribute.
- **No package path element is named `vendor`**, because the go tool
  treats such a directory as vendored code; IaC vendor code lives under
  `internal/iac`.
- **Domains other records name.** Decision
  [0021](0021-capability-scope-and-supersession.md)'s feature catalogue,
  entitlement and operator API form the `features` domain,
  `internal/features`, at the bottom of the domain graph: every domain may
  import its `api/`, and it imports no domain. It also holds each
  organization's tier, grants, pooled limits and account limits, because
  the entitlement is computed from them; its tables carry organization and
  account IDs as plain columns, and its purge removes them. The tenancy of decision
  [0007](0007-authorization-spaces-and-roles.md) (organizations, accounts,
  members, identity providers, sessions, keys, the break-glass credential
  and the OAuth authorization server of
  [0006](0006-authentication-and-tokens.md)) forms the `access` domain,
  `internal/access`, with authorization. Decision
  [0024](0024-expression-language.md)'s expression engine is
  `internal/platform/expr`, with no business rule, which the server and the
  runner both use. Its editor endpoints are `internal/gateway/expressions`,
  which is handed each domain's `Surfaces()` and so imports no domain.
- **Package names in other records.** Decisions 0005 to 0024 name packages
  by responsibility (`internal/store`, `internal/run` and so on). Their
  places in this layout are:

  | Named in a record | Place |
  |---|---|
  | `internal/store`, `internal/store/migrations` | `internal/platform/sql`; each domain's migrations under its `adapters/postgres/migrations` |
  | `internal/queue`, `internal/cron` | `internal/platform/queue`, `internal/platform/cron` |
  | `internal/objectstore` | `internal/platform/objectstore` |
  | `internal/secrets` | `internal/platform/crypt`; `internal/secrets/mask` is `internal/platform/mask` |
  | `internal/policy` | `internal/platform/rego` for the engine; `internal/policies` for data, inputs, combination and sampling; `internal/runs` for transition-owned receipts/flags |
  | `internal/run`, `internal/workerapi` | `internal/runs`; `internal/workers` (the `/worker/v1` adapter) |
  | `internal/vcs/<provider>`, `internal/vcs/agent` | `internal/vcs` adapters; `internal/agent/vcsagent`, with route tables in `internal/kernel/vcsroutes` |
  | `internal/authn`, `internal/authz` | `internal/access` |
  | `internal/statebackend`, `internal/registry` | `internal/state`, `internal/registry` |
  | `internal/events`, `internal/audit` | `internal/events` for the sinks; the envelope, the kind registry and the outbox in `internal/platform/outbox`; the audit write in `internal/platform/audit`, called in the change's own transaction, and the audit trail's search and shipper in `internal/events` |
  | `internal/expr` | `internal/platform/expr`; the editor endpoints in `internal/gateway/expressions` |
  | `internal/features` | `internal/features` |
  | `internal/flows`, `internal/flows/agent` | `internal/flows`, `internal/agent/flowsagent` |
  | `internal/ai`, `internal/intent` | `internal/intelligence` |
  | `internal/problem`, `internal/buildinfo`, `internal/telemetry`, `internal/clock` | `internal/platform/httpkit/problem`, `internal/platform/buildinfo`, `internal/platform/observe`, `internal/platform/testkit` |

  A package no row names joins `internal/platform` when it holds no
  business rule, and the domain that owns its rule otherwise.
- **Today's packages** move as the
  [package mapping](../architecture-options/5-modular-monolith.md#package-mapping)
  lists; `api/`, `tools/` and `test/acceptance` stay where they are, and
  `pkg/client/deploy` becomes `pkg/client/api` with the one served document.

### Process topology: one binary, several process modes

infraweave ships one binary, `infraweave`, built from `cmd/infraweave`,
with these cobra subcommands:

| Process mode | Starts | Spacelift equivalent |
|---|---|---|
| `serve` | Each domain's routes: the served REST API, webhooks, the state backend, the registry protocols, the worker long-poll endpoints, the VCS agent long-poll endpoints (decision 0012) and the Flows agent WebSocket gateway (decision 0018); readiness on its own port. It consumes no queue except the `flows.agent_task` jobs of the Flows agents connected to it (decision 0018) | server, and the VCS and Flows gateways |
| `scheduler` | Each domain's queue consumers and outbox subscriptions, and the cron ticker, which every replica runs: due rows are claimed with `FOR UPDATE SKIP LOCKED`, so no leader is elected (decision 0011) | drain, with the scheduler folded in |
| `launcher` | The launcher for a worker pool, from `internal/agent` only; it never calls `internal/app` | launcher |
| `worker-controller` | Kubernetes pool/worker/Pod controller from `internal/agent` only, on the worker protocol; planned by P14 | worker-controller |
| `all` | `serve` and `scheduler` in one process, for single-node installs and acceptance tests | none |
| `runner` (hidden) | The runner, which executes a run's phases inside the run container, from the same static binary the launcher mounts | worker binary |
| `vcs-agent` | The VCS agent for a VCS agent pool; it long-polls `serve` (decision 0012) | VCS agent |
| `flows-agent` | The Flows agent for a Flows agent pool (decision 0018) | Flows agent |
| `migrate up`, `migrate status` | Applies or reports the embedded migrations, then exits (decision 0005) | none |
| `version` | Build information from `internal/platform/buildinfo` | none |
| `auth hash-password` | Reads a password on standard input and prints the break-glass password hash of decision 0006, then exits | none |
| `secrets generate-kek`, `secrets rewrap`, `secrets rotate` | Key operations of decision 0013 against the database, then exits | none |

The process modes share one PostgreSQL database and are each stateless, so each
scales as its own deployment. `serve` also holds the VCS and Flows agent
gateways; a gateway becomes a process mode of its own only if its long-lived
connections need separate scaling
([process topology](../architecture-options/README.md#process-topology)).
The infraweave CLI is a separate client binary, `infraweavectl`, built from
`cmd/infraweavectl` over the SDK, `pkg/sdk`; it is not a process mode. Packaging
both binaries is decision 0020's.

## Rationale

The [comparison matrix](../architecture-options/README.md#comparison-matrix)
rates all five options on 24 criteria. Option 5 rates Good on 17 and Poor on
none, and leads the roadmap table outright. Its import rules rate Good,
because one list holds for every domain and a new domain adds one row to the
declared graph.

- **Option 1, layered**, keeps runs acyclic only by adding a `workflow`
  tier with a hand-kept order, spreads each domain over six trees, and
  leaves Flows and late domains with nowhere separable to live.
- **Option 2, hexagonal**, isolates infrastructure well but holds every
  domain in one core, separated by a per-domain lint list, with shared port
  and DTO files that every phase edits.
- **Option 3, clean**, makes the rule-heavy cores pure, which this decision
  keeps inside option 5, but charges boundaries and presenters on every
  CRUD operation and cannot express "no sibling use case" without about
  110 generated lint rules.
- **Option 4, DDD**, as drawn, separates late domains best but pays the
  full tactical cost on the CRUD phases, commits policy receipts apart from
  the transition that uses them, and carries the heaviest lint and package
  count. Its strongest variant keeps tactical patterns to the rule-heavy
  domains and uses nested `internal/` directories, and then converges on
  option 5's shape. What remains is DDD's preference for events between
  contexts over synchronous calls, which a run transition committed in one
  transaction does not want.
- **Spacelift's workflow concepts and the three clouds do not separate the
  options.** Flows is a domain on the shared event model and queue in
  options 4 and 5 alike. Custom workflows are pure vendor knowledge in
  `internal/iac` plus the runner's rendering through `platform/expr`. AWS,
  Azure and Google Cloud are drivers behind interfaces in `platform`
  (object storage, KEK and signing, database IAM authentication) and
  adapters inside `cloud`, in every option.

Option 5 keeps the property option 4 is strongest at (separable domains
with their own tables) and the property options 1 to 3 keep (one
transaction for a run transition), while the compiler, not a growing lint
file, carries most of the boundary. The
[recommendation](../architecture-options/README.md#recommendation) lists
what makes it hold.

**No foreign keys between domains, with holds, guards and purges in their
place.** Keys along the import direction were weighed and rejected for
three reasons:
- **Deletion.** A key from `stacks` to `access`' spaces and accounts must
  not cascade, or one domain would remove rows another owns. Without a
  cascade, deleting an account fails on every domain's rows, and `access`,
  which imports none of those domains, cannot remove them first.
  Deleting `access`' rows first, with each domain purging its own after
  from an event, is the only order that works, and it needs no key.
- **Test isolation.** With keys, a domain's store tests must migrate every
  stream it references, so a test of `stacks` would carry `access`' schema
  and seed data. Without them each domain tests on its own stream, with
  fakes of the other domains' `api/`.
- **Schema coupling.** A key ties a domain's migrations to another
  domain's table and key shape, which then cannot change without both
  streams moving together.

A key's two guarantees remain. A hold takes the same `FOR KEY SHARE` lock
PostgreSQL's key check takes, so an insert cannot reference a row being
deleted. A guard, asked after the owner's `FOR UPDATE` lock, sees every
committed hold, so a delete cannot orphan a row. What is lost is the check
on rows written outside the code, such as a manual `INSERT`; the
integrity task under Constraints counts such orphans. One schema with keys
everywhere, owned by no domain, would keep every key but give up the
separable domains this decision is for.

For topology, the [process topology](../architecture-options/README.md#process-topology)
section weighs one binary against separate binaries and separate services.
Separate services would split the data a run transition must commit
together and add version skew between process modes, while the process modes already give
independent scaling and keep queue load away from API latency. Spacelift
reached the same shape: two stateless processes from one binary after
folding its scheduler into its drain, and the same pattern for Flows.

**Departure from Spacelift.** Spacelift ships its launcher as a separate
binary and image that embeds the worker binary. infraweave's launcher process
mode is the same `infraweave` binary, so the launcher, the mounted runner and
the server share a version by construction. The launcher's package graph
stays free of server code, so a separate launcher build remains a one-file
change.

## Constraints

- **`runs` concentrates work and stays one domain.** It holds the state
  machine, queue gates, scheduling, handover, timers, promotion and
  dependencies. Splitting it would move a transition's writes across `api/`
  calls and lose the single transaction. Its core packages reach the store
  only through `lifecycle`, and the gate fails on a duplicate migration
  number within a stream, so parallel phases collide in review, not in
  production.
- **Back edges** are bound after construction in `internal/app`: `stacks`
  reads run state (`stacksapi.StackStatus`, which `runs` implements), `runs` reads VCS sources,
  module owners and state versions through interfaces that `vcs`, `registry`
  and `state` satisfy (`runsapi.RunSources`, `runsapi.ModuleOwners`,
  `runsapi.StateOutputs`), the worker protocol in
  `workers` claims and reports through `workersapi.Scheduler` and
  `workersapi.Reports`, which `runs` implements, and `access` evaluates
  `LOGIN` policies through its own `accessapi.LoginEvaluator`, which policies
  implements and app binds after construction. Access imports no policies API. The
  [declared graph](../../implementation/repo-layout.md#declared-graph)
  lists every edge, the back edges and the construction order.
- **Stack state is a projection.** A stack's `state` and `blocked` are
  written into `stacks`' table through `stacksapi` by each run transition,
  in its transaction, so stack lists filter, sort and count by state
  without reading `runs`' tables. The blocker's details and the run lock
  are read through `stacksapi.StackStatus`.
- **Orphans written outside the code go unseen** until the nightly
  integrity task counts them: for each ID column that names another
  domain's row, the rows whose ID the owner's `api/` no longer knows. It
  reports a count per column as a metric and deletes nothing.
- **The binary on worker hosts carries server code** it never executes. If
  image size or a customer's review requires it, `cmd/infraweave-agent` links
  only `internal/agent`.
- **Thin packages and the 90% floor.** `api/` packages and domain roots hold
  little logic; keeping validation and constructors there gives each a
  test surface. Coverage exclusions are decision
  [0016](0016-testing-and-acceptance.md#coverage)'s.
- **The boundary is a test, not the compiler's.** With one `internal/`
  directory in a path, a build passes with a forbidden import, and the unit
  tests refuse it before merge. Each rule therefore has a case it allows and
  a case it refuses, and a directory under `internal/` that is neither a shared
  tree nor a domain of the declared graph fails.
- **Undecided neighbours.** The queue implementation is decision 0011's; a
  workflow engine run as a separate cluster would move run orchestration
  out of the `runs` transaction and reopen this decision. Packaging and
  deployment artefacts are decision 0020's; this decision owns the code
  layout and the process modes.

## Verification

- `internal/layout`'s tests fail on a forbidden import, a directory outside the
  shape of a domain, a rule or transaction in a domain's root, a transaction
  in an adapter, and a package the layout guide does not name.
- `make build` cross-compiles `cmd/infraweave` with CGO disabled, which the
  launcher process mode needs to mount the binary into runner images.
- Acceptance features start `infraweave all` and an `infraweave launcher` against real
  PostgreSQL and object storage (decision 0016).
- `make verify-generate` checks the generated servers at their
  `internal/platform/gen/<spec>` paths.
- `TestAccSchemaDependencies` applies each domain's migration stream in
  registration order to a fresh database and attributes the tables that
  appear to that stream's domain. It fails when a foreign key in
  `pg_constraint`, or a view in `pg_depend`, goes from one domain's
  relation to another domain's, when the platform's relations reference a
  domain's, when the declared graph has a
  cycle, or when a stream is registered before the platform's. It also
  applies each domain's stream alone on the platform stream, and fails when
  one does not apply.
- For each guard, a test in `internal/app` opens a hold in one
  transaction, starts the owner's delete in another, commits the hold, and
  expects the delete to be refused. `access`' account deletion scenario
  expects every domain's rows of the account gone once the purges
  complete.
- `internal/app/router.go` asserts that each composed server satisfies its
  generated interface, so `make build` fails on an operation with two
  owners.
- `make docs-check` checks that the five option files keep one heading
  sequence and that this record's links resolve.

## References

- [Architecture options](../architecture-options/README.md): the
  [options](../architecture-options/README.md#the-options), the
  [comparison matrix](../architecture-options/README.md#comparison-matrix),
  the [process topology](../architecture-options/README.md#process-topology),
  the [recommendation](../architecture-options/README.md#recommendation),
  [what would change it](../architecture-options/README.md#what-would-change-it)
  and the [distance from today's tree](../architecture-options/README.md#appendix-distance-from-todays-tree).
- The five option files: [layered](../architecture-options/1-layered.md),
  [hexagonal](../architecture-options/2-hexagonal.md),
  [clean](../architecture-options/3-clean.md),
  [DDD](../architecture-options/4-ddd.md),
  [modular monolith](../architecture-options/5-modular-monolith.md).
- Report 24, [process inventory](../reference/24-self-hosted-reference.md#21-process-inventory)
  and [message queues](../reference/24-self-hosted-reference.md#33-message-queues).
- Report 27, [OTF's architecture](../reference/27-reference-materials.md#31-architecture)
  and [OPA as the embedded policy engine](../reference/27-reference-materials.md#9-opa-as-the-embedded-policy-engine).
- Report 08, [queueing and the stack lock](../reference/08-run-lifecycle.md#4-queueing-the-stack-lock-and-scheduling);
  report 10, [the launcher and the worker protocol](../reference/10-workers-and-execution.md#4-the-launcher-and-the-worker-protocol).
- Related decisions: 0005 persistence, 0008 run execution and the worker
  protocol, 0009 policy engine, 0011 persistent work queue, 0015 events,
  0016 testing and acceptance, 0018 Flows engine, apps and agents, 0020 reference
  deployments and packaging.
