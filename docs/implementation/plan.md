# Implementation plan

This plan orders the work that turns the [research](../research/README.md),
the [decision records](../research/decisions/README.md) and the
[architecture options](../research/architecture-options/README.md) into a
working infraweave. The decision records say *what* infraweave does and *why*;
report [26](../research/reference/26-scope-and-tiers.md) says *which* capabilities are in scope. This file says in
which *order* they are built, the *tasks* each phase holds and the *exit
criteria* that must hold before a phase counts as done.

Every phase is also subject to the [definition of done](definition-of-done.md).
The target package tree is in [repo-layout.md](repo-layout.md), every
feature's kind, seeded tier and owning phase is in the
[feature catalogue](../data/features.json), which the
[capability roadmap](capability-roadmap.md) explains, and every deliberate difference
from Spacelift is in the [deviations register](../data/deviations.json),
which [deviations.md](deviations.md) explains. Research
baseline: **2026-10-28**. Implementation status is reviewed against `main`
and the GitHub issues on the same date.

Decisions 0001 to 0024 are Accepted, and this plan builds them. Where a
decision marks a behaviour as infraweave's choice until a capture of report
[30](../research/reference/30-open-questions.md) settles it, the phase builds
the choice and its scenarios assert it; P28 replays the captures, and the
[deviations a capture may change](deviations.md#deviations-a-capture-may-change)
are the records that can move.

## Scope direction

- **Everything Spacelift offers is in scope**: Deploy at every tier,
  Intelligence (AI integrations, Infra Assistant, Intent and MCP), Flows and
  the console. The scope rule and the supersession test are decision
  [0021](../research/decisions/0021-capability-scope-and-supersession.md)'s. An interface is left out only when it passes that test,
  with its replacement, evidence, coverage of the original use and the path
  for stored data recorded in report 26 section 7; the
  [supersession register](capability-roadmap.md#supersession-register) lists
  every such interface.
- **Seeded tiers, billing off by default.** Every feature is an entry of one
  catalogue, [docs/data/features.json](../data/features.json), from which
  `make generate` writes `internal/features/catalogue.gen.go`: a capability,
  an option or a limit. Four tiers (Free, Starter, Business and Enterprise) are
  seeded from report 26, and the operator can add its own. Billing is off
  by default, so every organization behaves as Enterprise: `tier` answers the
  Enterprise tier object, `tierFeatures` lists every feature not in
  `features.disabled`, and no limit applies. With billing on, a feature
  outside the organization's entitlement answers `403 feature-not-in-tier`,
  and a limit, pooled across the organization's accounts, answers
  `403 limit-reached`
  ([0021](../research/decisions/0021-capability-scope-and-supersession.md),
  [0022](../research/decisions/0022-api-errors-and-update-semantics.md), P3b).
- **Root, organization, account, spaces.** `root` is the installation's
  top node: only operators act on it, and it holds nothing but
  organizations. An organization is a customer's agreement: its tier and
  grants, limits pooled across its accounts, its members and its identity
  providers. An account is a separate business entity and the data
  boundary: its spaces, stacks, runs, state and secrets are invisible to
  every other account, and its top space is addressed by its immutable
  slug. Nothing inherits from root or from the organization. Members
  authenticate at the organization and are authorized per account by the
  account's `LOGIN` policies. Organization admins manage accounts, members
  and limits through the served `Organization` tag, outside the parity
  surface; the operator API keeps the installation-level actions
  ([0006](../research/decisions/0006-authentication-and-tokens.md),
  [0007](../research/decisions/0007-authorization-spaces-and-roles.md),
  [0021](../research/decisions/0021-capability-scope-and-supersession.md),
  P3, P3b, P4, P13b, P23).
- **infraweave's own names.** No served operationId, schema, property, enum
  value, header, environment variable, policy input key or description
  contains "spacelift". Decision 0001's rename table maps each reference name that
  does to its infraweave name, such as `spaceliftAwsAccountId` to
  `installationAwsAccountId`, and "root admin" becomes "account admin";
  `TestUnitServedNames` checks every served bundle against both from P1c.
- **REST, not GraphQL.** The served API is REST over JSON described by
  OpenAPI 3 ([0001](../research/decisions/0001-rest-first-spacelift-surface.md), [0003](../research/decisions/0003-api-conventions.md), [0022](../research/decisions/0022-api-errors-and-update-semantics.md)). The Spacelift reference
  `api/reference/spacelift/spacelift.openapi.yaml` is the parity oracle for
  Deploy and `api/reference/spacelift-flows/flows.openapi.yaml` for Flows; the
  served documents are `api/api.openapi.yaml`, which holds Deploy and Flows
  under `/api/v1`, and the operator API's `api/operator.openapi.yaml`. Each difference is
  recorded in `x-infraweave-divergence` and in the
  [deviations register](../data/deviations.json).
- **infraweave's own clients.** `pkg/sdk` wraps the generated
  `pkg/client/<spec>` packages and is the only way infraweave's Go clients
  call the API ([0001](../research/decisions/0001-rest-first-spacelift-surface.md)). It lands in P1c, where every acceptance step
  drives the API through it, and gains the token exchange in P3.
  `infraweavectl` starts in P3b with its `operator` group and covers
  report 06 section 8 and Flows in P24b; infraweave's provider is P24 and the
  console ([0023](../research/decisions/0023-console.md)) is P24c. Each is held to a parity oracle
  ([0016](../research/decisions/0016-testing-and-acceptance.md)).
- **One event model.** Deploy and Flows share decision
  [0015](../research/decisions/0015-events-notifications-webhooks-audit.md)'s event envelope and emit path from the queue phase on: P2c's
  outbox writes the `events` rows whose fan-out begins in P12b with Commit
  checks and extends in P18 to other sinks and kinds. The Flows
  engine consumes them ([0018](../research/decisions/0018-flows-runtime.md)). Flows therefore follows the events phase
  directly, as P18c and P18d.
- **One expression language.** Every expression a user writes is CEL
  ([0024](../research/decisions/0024-expression-language.md)). `internal/platform/expr` and the expression endpoints land in
  P6 with environment interpolation, the first surface that uses them; each
  later surface adds its context in its own phase.
- **FIPS from the start.** The `fips-only` CI job runs `make test` and
  every acceptance partition under `GOFIPS140=certified` and
  `GODEBUG=fips140=only` from P2b, where the keyring and the object store drivers land
  ([0013](../research/decisions/0013-secrets-at-rest.md), [0016](../research/decisions/0016-testing-and-acceptance.md)).
- **Self-hosted, with SaaS behaviour.** infraweave is installed by its
  operator but mirrors SaaS: it keeps the Azure integration, an optional
  public worker pool and an optional installation AI default, and no
  capability depends on the public worker pool ([0021](../research/decisions/0021-capability-scope-and-supersession.md)).
- **Evidence over claims.** A capability is `implemented` only when decision
  [0016](../research/decisions/0016-testing-and-acceptance.md)'s evidence rule holds: every operation is served, answers
  something other than 501, and is named by passing `@op:` scenarios for a
  success, a denial and a failure. The state of each record of
  [capabilities.json](../data/capabilities.json) follows the tests through
  `specref parity --states --check`, never the other way round.

## Open items

These have no decision. The plan builds what does not depend on the answer
and invents no answer.

| Item | State | What the plan does meanwhile |
|---|---|---|
| Where the provider's checks run | Decision [0001](../research/decisions/0001-rest-first-spacelift-surface.md) places the provider's source in `weaveplatform/terraform-provider-infraweave`; decision [0016](../research/decisions/0016-testing-and-acceptance.md) defines `provider-parity` and `TestAccProvider` against a live `infraweave all` and lists the job in this repository's CI | P24 builds the provider in its own repository over `pkg/sdk`, and keeps `api/reference/provider-parity.yaml` and the `test/terraform/` configurations in this repository, which builds the provider at a pinned commit |

## Build status

Updated as phases land. "Done" means the exit criteria hold, `make gate`
passes with merged coverage of at least 95% in total and 90% per package,
and lint is clean.

| Phase | Status | Notes |
|---|---|---|
| P0 Specification reference | Done | [#5](https://github.com/weaveplatform/infraweave/issues/5): the Spacelift reference spec, its coverage report, the Bruno and Terraform provider enrichment and `make verify-reference` |
| P1 Served API skeleton | Done | Epic [#8](https://github.com/weaveplatform/infraweave/issues/8). Done: [#9](https://github.com/weaveplatform/infraweave/issues/9) bundling, [#10](https://github.com/weaveplatform/infraweave/issues/10) decision 0003 and the convention components, [#12](https://github.com/weaveplatform/infraweave/issues/12) scaffolding with Stacks seeded, [#13](https://github.com/weaveplatform/infraweave/issues/13) the strict chi server, client and 501 stubs, [#14](https://github.com/weaveplatform/infraweave/issues/14) `infraweave serve`, [#11](https://github.com/weaveplatform/infraweave/issues/11) the parity report, [#15](https://github.com/weaveplatform/infraweave/issues/15) rate limits and idempotency |
| P1b Domain layout and depguard | Done | Epic [#72](https://github.com/weaveplatform/infraweave/issues/72). Done: [#73](https://github.com/weaveplatform/infraweave/issues/73) the moves and the `deploy` to `api` rename, [#74](https://github.com/weaveplatform/infraweave/issues/74) depguard, the fixtures that prove each rule fires and the `time.Sleep` ban |
| P1c Test harness, SDK and parity tooling | Done | **M1**. Epic [#94](https://github.com/weaveplatform/infraweave/issues/94) |
| P1d Flows specification reference | Done | Epic [#82](https://github.com/weaveplatform/infraweave/issues/82). Done: [#83](https://github.com/weaveplatform/infraweave/issues/83) the product seam, [#84](https://github.com/weaveplatform/infraweave/issues/84) the Flows reference, [#85](https://github.com/weaveplatform/infraweave/issues/85) Flows parity, [#86](https://github.com/weaveplatform/infraweave/issues/86) product-scoped capabilities, [#87](https://github.com/weaveplatform/infraweave/issues/87) CI for both references |
| P2 PostgreSQL, migrations and operability | Done | Epic [#114](https://github.com/weaveplatform/infraweave/issues/114). Done: [#115](https://github.com/weaveplatform/infraweave/issues/115) the pools, transactions, `LISTEN` fan-out, ULIDs and `sqltest`, [#116](https://github.com/weaveplatform/infraweave/issues/116) IAM token authentication for AWS, Azure and GCP, [#117](https://github.com/weaveplatform/infraweave/issues/117) the migration runner, the `platform` stream, `infraweave migrate` and the schema checks, [#118](https://github.com/weaveplatform/infraweave/issues/118) `postgres-next`, [#119](https://github.com/weaveplatform/infraweave/issues/119) idempotency keys, rate limits and disabled callers shared across replicas, [#120](https://github.com/weaveplatform/infraweave/issues/120) structured logs, request IDs, probes, the shutdown order and the `scheduler` and `all` modes, [#121](https://github.com/weaveplatform/infraweave/issues/121) problem `instance` and `service-unavailable` |
| P2b Object storage and secrets at rest | Done | Epic [#149](https://github.com/weaveplatform/infraweave/issues/149). Done: [#150](https://github.com/weaveplatform/infraweave/issues/150) the sealed formats, the keyring and the `local` KEK, [#151](https://github.com/weaveplatform/infraweave/issues/151) object storage on S3, Cloud Storage, Blob Storage and a local volume, `blob_objects` with `blob.delete` and `blob.expire`, and sealed stores, [#152](https://github.com/weaveplatform/infraweave/issues/152) the `awskms`, `gcpkms`, `azurekv` and `vault` KEK providers, [#153](https://github.com/weaveplatform/infraweave/issues/153) data key rotation and reseal, `rewrap` between KEKs, `infraweave secrets` and sealed idempotency bodies, [#154](https://github.com/weaveplatform/infraweave/issues/154) the `fips-only` job, the nightly `objectstore-cloud` job and the FIPS line of `infraweave version` |
| P2c Work queue, cron, outbox and the event model | Done | Epic [#132](https://github.com/weaveplatform/infraweave/issues/132). Done: [#133](https://github.com/weaveplatform/infraweave/issues/133) transactional enqueue and claims across replicas, [#135](https://github.com/weaveplatform/infraweave/issues/135) workers with leases, retries, timeouts and the ordered shutdown, [#136](https://github.com/weaveplatform/infraweave/issues/136) five-field cron and periodic tasks, [#139](https://github.com/weaveplatform/infraweave/issues/139) the outbox, typed event kinds and fan-out to consumers, [#134](https://github.com/weaveplatform/infraweave/issues/134) audit entries in the change's transaction, [#138](https://github.com/weaveplatform/infraweave/issues/138) the queue and periodic tasks in the `scheduler` and `all` modes, [#137](https://github.com/weaveplatform/infraweave/issues/137) `messageQueueStats` |
| P3 Identity and tokens | Done | Epic [#165](https://github.com/weaveplatform/infraweave/issues/165). Done: [#166](https://github.com/weaveplatform/infraweave/issues/166) the `access` domain, the tenancy and identity tables, `account_users` and the kernel principal, [#167](https://github.com/weaveplatform/infraweave/issues/167) JWTs under rotating installation signing keys, [#168](https://github.com/weaveplatform/infraweave/issues/168) signing through AWS KMS, Cloud KMS, Key Vault and Vault, [#169](https://github.com/weaveplatform/infraweave/issues/169) the bearer-token middleware, sessions and their revocation across replicas, [#170](https://github.com/weaveplatform/infraweave/issues/170) API keys and OIDC API keys, [#171](https://github.com/weaveplatform/infraweave/issues/171) the break-glass login, browser sessions, CLI tokens and account switching, [#172](https://github.com/weaveplatform/infraweave/issues/172) the account reads, [#173](https://github.com/weaveplatform/infraweave/issues/173) the operator API with organizations, break-glass credentials and `infraweave auth hash-password` |
| P3b Organizations, members, account settings and the feature catalogue | Done | Epic [#184](https://github.com/weaveplatform/infraweave/issues/184). Done: [#185](https://github.com/weaveplatform/infraweave/issues/185) the `features` domain below `access`, its tables and `featuresapi`; [#186](https://github.com/weaveplatform/infraweave/issues/186) the generated catalogue, seeded tiers, the billing switch, the feature middleware on every operation, the dequeue skip and the `seats` check at an API key's first use; [#187](https://github.com/weaveplatform/infraweave/issues/187) the account settings no other domain owns, with the account delete; [#188](https://github.com/weaveplatform/infraweave/issues/188) tiers, organization tiers, grants, the billing switch with the default tier, dead jobs and the data key rotation through the operator API, and `infraweavectl` with its `operator` group; [#189](https://github.com/weaveplatform/infraweave/issues/189) the Billing and Feature Flags reads from the organization's entitlement, with the subscription mutations refused; [#190](https://github.com/weaveplatform/infraweave/issues/190) the Organization tag with accounts, members, organization-admin, organization keys and account limits; [#192](https://github.com/weaveplatform/infraweave/issues/192) the Managed Users tag: invitations, pending members holding seats, removal from an account, invite and role change requests on the account trail, and groups from the identity provider groups each sign-in reports; [#193](https://github.com/weaveplatform/infraweave/issues/193) personal API keys, whose tokens act as their owner in the key's account and which their owner's removal or deactivation disables as `DEPROVISIONED`; [#191](https://github.com/weaveplatform/infraweave/issues/191) the OAuth server for MCP clients: registration, consent in the console, PKCE `S256` codes and rotating refresh tokens, each grant a session of the member's. |
| P3c Feature previews | Done | Epic [#820](https://github.com/weaveplatform/infraweave/issues/820). Done: [#821](https://github.com/weaveplatform/infraweave/issues/821) the catalogue's `preview` marker ([PR #829](https://github.com/weaveplatform/infraweave/pull/829)); [#822](https://github.com/weaveplatform/infraweave/issues/822) the account's opt-in and the member's setting, the gate and `preview-not-enabled` ([PR #830](https://github.com/weaveplatform/infraweave/pull/830)); [#823](https://github.com/weaveplatform/infraweave/issues/823) `featurePreview`, `accountSetFeaturePreviewsEnabled` and `featurePreviewSetPersonalEnabled` served, with `organization/feature_previews.feature` ([PR #833](https://github.com/weaveplatform/infraweave/pull/833)); [#824](https://github.com/weaveplatform/infraweave/issues/824) `infraweavectl preview` and the hiding of a command whose preview is not active for the caller, with `cli/feature_previews.feature` ([PR #836](https://github.com/weaveplatform/infraweave/pull/836)); [#825](https://github.com/weaveplatform/infraweave/issues/825) the [delivery matrix](feature-previews-delivery.md) with the executed baseline and literal 403 coverage ([PR #909](https://github.com/weaveplatform/infraweave/pull/909)); [#959](https://github.com/weaveplatform/infraweave/issues/959) `featurePreviewSetPersonalFeatureEnabled`, a member's opt-out of one preview, with `infraweavectl preview personal enable|disable [key]` ([PR #960](https://github.com/weaveplatform/infraweave/pull/960)) |
| P4 Spaces and authorization | Done | Epic [#209](https://github.com/weaveplatform/infraweave/issues/209). Done: [#211](https://github.com/weaveplatform/infraweave/issues/211) each account's space tree, its top space and `legacy`, and the closure table; [#212](https://github.com/weaveplatform/infraweave/issues/212) the generated action catalogue, the system roles, the role tables and each account admin's `space-admin` binding; [#213](https://github.com/weaveplatform/infraweave/issues/213) the evaluator, `Authorize`, `Reachable` and the explaining variant, from per-account snapshots each replica rebuilds on `authz:<account>` or a moved `authz_version`; [#214](https://github.com/weaveplatform/infraweave/issues/214) every operation's action and subject in the spec, the route table that denies a route no operation names, the middleware that decides each operation's action on its subject's space, infraweave's account actions on API keys, sessions, managed users and groups, and the `allowedActions` of their views; [#215](https://github.com/weaveplatform/infraweave/issues/215) the Spaces operations but search, the `query:` subject, and the non-admin space creation setting with the second check it gives space admins below the top space; [#216](https://github.com/weaveplatform/infraweave/issues/216) the generic search that compiles `SearchInput` to SQL under the caller's reachable spaces, `searchSpaces` and `searchSpacesSuggestions`, the `spaces` list on the compiled filter, and the action catalogue's `GET /actions` |
| P4b Roles and role bindings | Done | Epic [#235](https://github.com/weaveplatform/infraweave/issues/235). Done: [#236](https://github.com/weaveplatform/infraweave/issues/236) custom roles created, read, listed, replaced with `PUT`, patched and deleted from the action catalogue, each slug made from its name and kept, a disabled action refused as `422` naming it and a deprecated one by the `Action` enum as `400`, a system role refused any change and a role with bindings its delete, each write moving the account's `authz_version`; [#237](https://github.com/weaveplatform/infraweave/issues/237) roles bound to managed users, groups and API keys in spaces, one at a time or in all-or-nothing batches, each needing `SPACE_ADMIN` on its space, and the access rules and role bindings that managed users, groups and API keys carry stored as bindings, removed with their actor; [#238](https://github.com/weaveplatform/infraweave/issues/238) the user, group, API key and session grant views and their suggestions, each holder and its grants found by the evaluator that decides requests, `RESIDENT`, `PROPAGATED` or `INHERITED` with `space-reader`, and each view searching its holders alone; [#239](https://github.com/weaveplatform/infraweave/issues/239) roles bound to stacks in other spaces, one at a time or in all-or-nothing batches, each needing `STACK_MANAGE` on the stack's space and `SPACE_ADMIN` on the space bound in, a top-space binding needing the stack to live in the top space, bindings kept when the stack moves and deleted with it, and `stacksWithAccessToSpace` listing a space's residents or, for its admin, every stack whose own read or binding reaches it; [#240](https://github.com/weaveplatform/infraweave/issues/240) a removed binding, a role's changed actions or a deleted group reaching a member's live session on every replica within a second, every write path audited to move the account's `authz_version`, send `authz:<account>` and drop the writing replica's snapshot on commit, and an `ACTIVE` managed user with no binding signing in with empty grants; [#241](https://github.com/weaveplatform/infraweave/issues/241) each Organization tag operation refusing an account admin without the organization role with `403` naming `ORGANIZATION_ADMIN`, and a limit cleared for no account or no limit refused; [#242](https://github.com/weaveplatform/infraweave/issues/242) the managed user, group and API key operations refusing a key bound `space-writer` on the top space with `403` naming each action, and an admin of a space below the top reading the account's users, groups and keys but changing none; [#243](https://github.com/weaveplatform/infraweave/issues/243) the account settings and `messageQueueStats` refusing a key bound `space-writer` on the top space with `403` naming `ACCOUNT_ADMIN`, the settings any principal of the account reads refused to a session no account admits with `401`, and each with its failure case; [#292](https://github.com/weaveplatform/infraweave/pull/292) the success and failure scenarios P3b's operations lacked and `spacePatch`'s denial, Billing's subscription mutations having no success to show because they are always refused. |
| P5 Stacks | Done | **M2**. Epic [#227](https://github.com/weaveplatform/infraweave/issues/227). Done: [#228](https://github.com/weaveplatform/infraweave/issues/228) the `vendors` and `stacks` domains after `access`, the stacks stream, `stacksapi.Stacks`, `accessapi.Spaces.Hold`, and the space guard that refuses deleting a space a stack lives in; [#229](https://github.com/weaveplatform/infraweave/issues/229) `internal/iac` with the `terraform` and `opentofu` settings checks, refused at write time as `422 validation-failed`, the `iactest` contract suite, and the `vendor-terraform` and `vendor-opentofu` options on their `vendorConfig` members; [#230](https://github.com/weaveplatform/infraweave/issues/230) stacks created, read, listed, replaced with `PUT`, moved, reslugged, disabled, enabled, locked, unlocked, starred and deleted in spaces, each change a `stack.changed` event in the outbox; [#231](https://github.com/weaveplatform/infraweave/issues/231) a `PATCH` merge patch beside every update `PUT`, `ETag` on reads and writes, `If-Match` answering `412 precondition-failed` when stale, every input schema refusing an unknown field as `400` with its pointer, and the one label rule on stacks and spaces; [#232](https://github.com/weaveplatform/infraweave/issues/232) `searchStacks` and `searchStacksSuggestions` over the reachable spaces, the space tree read through `accessapi.Spaces.Tree`, and `searchtest.FuzzCompile` holding every entity's search to parameterized SQL; [#233](https://github.com/weaveplatform/infraweave/issues/233) the Version Catalog's `terraformVersions`, `openTofuVersions`, `terraformEffectiveVersion` and `openTofuEffectiveVersion` from `vendor_releases`, which the hourly `vendors.refresh` task reads from HashiCorp's and OpenTofu's release indexes, `vendorsapi.Catalog`, the `indextest` contract suite over fixtures from `make vendors-fixtures`, and the nightly `vendors-upstream` job; [#234](https://github.com/weaveplatform/infraweave/issues/234) `stackRuns`, `stackRunsInRange`, `stackProposedRuns` and `stackTasks` answering empty pages, and `stackRun` answering `404`, on the stack's space until P7; [#257](https://github.com/weaveplatform/infraweave/issues/257) account and organization deletion that deletes `access`' rows at once and appends `account.deleted`, which the `features` and `stacks` purges consume in batches, and the nightly `integrity.orphans` count of held IDs whose row is gone. |
| P6 Contexts, configuration and expressions | Done | Epic [#254](https://github.com/weaveplatform/infraweave/issues/254). Done: [#255](https://github.com/weaveplatform/infraweave/issues/255) each flat domain's logic package named `internal/core`; [#256](https://github.com/weaveplatform/infraweave/issues/256) P6's contracts in the plan and decisions: the masker in `internal/platform/mask`, the error `range`, the `/configs/{configId}` item routes, the expression endpoints, the `environment` surface, the stack guard and back edge, and captures C98 and C101 to C103 moved to P9; [#258](https://github.com/weaveplatform/infraweave/issues/258) the `configuration` domain after `stacks`, with its stream, and the `expressions` domain last, each with its `graph-` rule; [#259](https://github.com/weaveplatform/infraweave/issues/259) decision 0013's masker for literal values in `internal/platform/mask`, which the agent may import; [#260](https://github.com/weaveplatform/infraweave/issues/260) `stacksapi.Stacks.Hold` and `Find`, the `StackGuard` a stack's move and delete ask, `accessapi.SpaceNode.Inherit`, and the stack view's contexts and config elements through the `stacksapi.StackConfiguration` back edge; [#261](https://github.com/weaveplatform/infraweave/issues/261) the expression engine in `internal/platform/expr`, the `expressions` limits, and the error `range`; [#262](https://github.com/weaveplatform/infraweave/issues/262) contexts created, read, listed, searched, replaced with `PUT`, patched and deleted in spaces, their config elements added, set by name and deleted with each value sealed to its row and a write-only value answered only by its checksum, their attachments to stacks within reach, and the space and stack guards that refuse a delete or move leaving an attachment out of reach, each change a `context.changed` event in the outbox; [#263](https://github.com/weaveplatform/infraweave/issues/263) a stack's own config elements, added, set at `PUT /stacks/{stackId}/configs/{configId}`, read and deleted, never answering a write-only value, deleted with the stack, and the contexts a stack may attach; [#264](https://github.com/weaveplatform/infraweave/issues/264) contexts attached automatically to the stacks within reach that carry the label their `autoattach:<label>` names, or every one for `autoattach:*`, following label and space changes on the context's side in its write and on the stack's through a `stack.changed` consumer, under one lock per account, an automatic attachment refused a manual detach; [#265](https://github.com/weaveplatform/infraweave/issues/265) `configurationapi.Environment.Resolve`, a stack's elements by report 13's precedence with every value opened and each phase's hooks in its nesting order, the `environment` expression surface with `env` and `stack` bound from one registry `internal/app` builds, and a value's `${{ … }}` templates checked when it is saved, a stack's read of a variable it does not resolve to refused with its range, a value reading a write-only one made write-only; `expr.Check` reports each literal read with its range; [#266](https://github.com/weaveplatform/infraweave/issues/266) the `Expressions` tag's check, complete and evaluate over every registered surface, starting with `environment`, a stack the caller cannot read answering 404, a context closing `env` to the names its stack resolves to so a misspelt one is an error with its range, a write-only value evaluated masked, and the tag's `capabilities.json` record as infraweave's own product; [#267](https://github.com/weaveplatform/infraweave/issues/267) the `configuration.purge` consumer of `account.deleted`, deleting a deleted account's attachments, config elements and contexts 500 rows a statement, each its own transaction, a purge stopped part way finishing when run again |
| P6b Sources | Done | Epic [#295](https://github.com/weaveplatform/infraweave/issues/295). Done: [#296](https://github.com/weaveplatform/infraweave/issues/296) the plan and decisions rewritten for sources before runs; [#297](https://github.com/weaveplatform/infraweave/issues/297) the `vcs` domain with the `Sources` port other domains call; [#298](https://github.com/weaveplatform/infraweave/issues/298) a Gitea fixture seeded per `@vcs` scenario; [#299](https://github.com/weaveplatform/infraweave/issues/299) refs resolved and files read from public Git repositories over HTTPS, `rawgit` passing `sourcetest` against Gitea; [#300](https://github.com/weaveplatform/infraweave/issues/300) each stack's branch head and tracked commit, `stackSyncCommit` and `stackSetCurrentCommit` |
| P7 Run state machine and scheduling | Done | Epic [#301](https://github.com/weaveplatform/infraweave/issues/301). Done: [#302](https://github.com/weaveplatform/infraweave/issues/302) the `runs` domain after `configuration`, its tables, the run types and the stack's run projection; [#303](https://github.com/weaveplatform/infraweave/issues/303) every transition of the register held as data in the machine, every other pair refused; [#304](https://github.com/weaveplatform/infraweave/issues/304) a run moved between states in one fenced transaction, its transition recorded and `runsapi.Updated` in the outbox, and created once per stack, type and commit among runs that have not ended; [#305](https://github.com/weaveplatform/infraweave/issues/305) a stack's queued runs moved to READY in priority order by one coalesced `run.schedule` job, a blocking run once it takes the stack's run lock and a proposed run whatever the lock; [#306](https://github.com/weaveplatform/infraweave/issues/306) `runTrigger` on a stack's tracked commit or one the caller names, a locked stack taking runs from its holder alone and a disabled stack none; [#307](https://github.com/weaveplatform/infraweave/issues/307) `run`, `runStack`, `searchRuns` with offset and total, `searchRunsSuggestions`, `runCancel` (`RUN_CANCEL_BLOCKING` for the lock's holder), `runPrioritySet`, each run's `allowedActions`, and a stack's run lists from the runs domain; [#308](https://github.com/weaveplatform/infraweave/issues/308) `run` on the environment surface, declared by `runs` beside `configuration`'s `env` and `stack`; [#309](https://github.com/weaveplatform/infraweave/issues/309) the `runs.purge` consumer of `account.deleted`, 500 rows a statement. Captures C25 and C33 are not yet recorded; until they are, the scenarios assert decision 0008's choices. |
| P8 Worker protocol, private pools and the Docker launcher | Done | Epic [#358](https://github.com/weaveplatform/infraweave/issues/358). Done: [#359](https://github.com/weaveplatform/infraweave/issues/359) the claim columns, back edges, timeouts and Docker acceptance in the plan and decisions; [#361](https://github.com/weaveplatform/infraweave/issues/361) private worker pools from a CSR under an installation pool CA; [#362](https://github.com/weaveplatform/infraweave/issues/362) a stack's reachable worker pool and the account's default runner images; [#360](https://github.com/weaveplatform/infraweave/issues/360) worker session, run and in-run API tokens through `accessapi`; [#363](https://github.com/weaveplatform/infraweave/issues/363) workers registered and their polls held over `/worker/v1`, with drain and cycle; [#364](https://github.com/weaveplatform/infraweave/issues/364) ready runs claimed in priority order exactly once across instances; [#365](https://github.com/weaveplatform/infraweave/issues/365) a run's specification served with its secrets sealed to the pool's key; [#366](https://github.com/weaveplatform/infraweave/issues/366) worker reports, log chunks, artifacts and workspace uploads; [#367](https://github.com/weaveplatform/infraweave/issues/367) `infraweave launcher` running assigned runs in Docker with the runner stub; [#368](https://github.com/weaveplatform/infraweave/issues/368) silent workers marked `OFFLINE`, lost runs failed and the preparing timeout; [#369](https://github.com/weaveplatform/infraweave/issues/369) each pool's workers and queued runs sampled every minute; [#370](https://github.com/weaveplatform/infraweave/issues/370) `workers/protocol.feature` against a real `infraweave all`, launcher and Docker |
| P8b Managed state backend | Done | Epic [#394](https://github.com/weaveplatform/infraweave/issues/394). Done: [#395](https://github.com/weaveplatform/infraweave/issues/395) the state surface, deviations, plan decision and purges in the plan and decisions; [#397](https://github.com/weaveplatform/infraweave/issues/397) the state domain with its workspaces, locks and versions; [#396](https://github.com/weaveplatform/infraweave/issues/396) a run's state access decided from its current state; [#398](https://github.com/weaveplatform/infraweave/issues/398) the plan decision taken when no policy is attached; [#399](https://github.com/weaveplatform/infraweave/issues/399) the state backend named in the run specification and `infraweave_backend.tf` written by the agent; [#400](https://github.com/weaveplatform/infraweave/issues/400) `/state/v1` and its locks served behind the API's shared controls; [#401](https://github.com/weaveplatform/infraweave/issues/401) a deleted stack's and account's state purged; [#402](https://github.com/weaveplatform/infraweave/issues/402) sealed state versions written and read through `/state/v1`; [#403](https://github.com/weaveplatform/infraweave/issues/403) `state/backend.feature` proving the backend with real Terraform and OpenTofu |
| P9 First tracked run end to end | Done | **M3**. Epic [#413](https://github.com/weaveplatform/infraweave/issues/413). Done: [#414](https://github.com/weaveplatform/infraweave/issues/414) P9's run specification, artifacts, log compaction, images and captures in the plan and decisions; [#415](https://github.com/weaveplatform/infraweave/issues/415) a run's source, tool version and masking named in its specification, and the full plan delta taken; [#420](https://github.com/weaveplatform/infraweave/issues/420) Terraform and OpenTofu downloaded, verified and cached for each run; [#421](https://github.com/weaveplatform/infraweave/issues/421) a run's source fetched into its workspace before its container starts; [#416](https://github.com/weaveplatform/infraweave/issues/416) Terraform and OpenTofu plan JSON parsed into a run's changes and delta; [#423](https://github.com/weaveplatform/infraweave/issues/423) a run's phases executed with their hooks in one shell session; [#425](https://github.com/weaveplatform/infraweave/issues/425) a run's log masked and uploaded in chunks; [#426](https://github.com/weaveplatform/infraweave/issues/426) a run's plan sealed and its encrypted workspace saved for confirmation; [#422](https://github.com/weaveplatform/infraweave/issues/422) runs proposed on uploaded local workspaces; [#417](https://github.com/weaveplatform/infraweave/issues/417) runs awaiting confirmation confirmed and discarded; [#419](https://github.com/weaveplatform/infraweave/issues/419) a run's logs served per state with their compacted download; [#424](https://github.com/weaveplatform/infraweave/issues/424) a run's changes and delta served; [#418](https://github.com/weaveplatform/infraweave/issues/418) infraweave's Terraform and OpenTofu runner images, built in CI and the harness; [#429](https://github.com/weaveplatform/infraweave/issues/429) the runs reader in-run API tokens authenticate through; [#441](https://github.com/weaveplatform/infraweave/issues/441) the run's account named in its specification, so a runner derives each artifact's key; [#427](https://github.com/weaveplatform/infraweave/issues/427) `runs/terraform.feature`, `runs/tofu.feature`, `runs/runner_image.feature` and `platform/secrets_run_delivery.feature` proving tracked, discarded, local preview and proposed runs end to end through a real launcher with the newest Terraform and OpenTofu |
| P10 Run lifecycle completeness | Done | Epic [#451](https://github.com/weaveplatform/infraweave/issues/451). Done: [#452](https://github.com/weaveplatform/infraweave/issues/452) P10's run actions, timers, outputs, profiles and captures in the plan and decisions; [#453](https://github.com/weaveplatform/infraweave/issues/453) `.infraweave/workflow.yml` command templates checked at initialization and rendered by the runner with every value one shell word, the built-in commands as the same templates, and the `workflow` editor surface; [#454](https://github.com/weaveplatform/infraweave/issues/454) `taskCreate`, `runTriggerBatch` and destroy on delete, the stack deleted in the transaction of its destroy run's `FINISHED`; [#456](https://github.com/weaveplatform/infraweave/issues/456) `runStop` and `runKill`, each signal delivered once through the busy worker's poll, the runner passing `SIGINT` to the running command's process group and reporting `stopped`, and a killed container failing its run with the note `killed`; [#458](https://github.com/weaveplatform/infraweave/issues/458) `run.timers` ending abandoned runs on report 08's 2, 7 and 30 day rules, each move noting its rule and naming it on `run_updated`, and `runLogRetentionDays`; [#460](https://github.com/weaveplatform/infraweave/issues/460) each stack's outputs kept from its last apply's sealed `outputs.json`, each value sealed to its row, with descriptions from the plan's JSON and no value answered for a sensitive output; [#457](https://github.com/weaveplatform/infraweave/issues/457) `runRetry`, `runPromote`, `runDiscardAll`, `runComment` and `runLogsDelete`, each run's `canRetry`, `canPromote` and their blockers, and its comments; [#459](https://github.com/weaveplatform/infraweave/issues/459) `launcher.run_timeout` and `launcher.log_timeout`, the launcher killing a container that runs too long or goes silent and reporting `run-timeout` or `log-timeout`, which fail its run with the note `run timeout` or `no log output`; [#455](https://github.com/weaveplatform/infraweave/issues/455) a task's command performed through `sh -c` between its hooks, `skipInitialization` running the init hooks alone, and destroy runs and test runs destroying through the workflow's `destroy`; [#467](https://github.com/weaveplatform/infraweave/issues/467) a stack locked by another caller answered `409 resource-locked` with `lockedBy` on every run-creating operation, as on the stacks surface; [#466](https://github.com/weaveplatform/infraweave/issues/466) every run-creating operation rate-limited as `expensive`, which the server checks at start; [#461](https://github.com/weaveplatform/infraweave/issues/461) OpenTofu runs profiled per tool command, each state's merged profile uploaded and served by `runCpuProfileDownloadURL`; [#462](https://github.com/weaveplatform/infraweave/issues/462) `runTargetedReplan`, a tracked run waiting for confirmation planned again with one `-target` for each resource or module address, its workspace restored in `PREPARING_REPLAN` and a failed restore failing it (T44); [#470](https://github.com/weaveplatform/infraweave/issues/470) a sensitive output's value kept, sealed, only where both its stack's `enableSensitiveOutputUpload` and its launcher's `launcher.sensitive_output_upload` allow it, and otherwise recorded with no value in its object and its row; [#481](https://github.com/weaveplatform/infraweave/issues/481) a refused authorization compared with the account's `authz_version` before it stands, so a grant committed on another replica holds at the caller's next request before its message arrives; [#478](https://github.com/weaveplatform/infraweave/issues/478) every query parameter checked against its schema before the handler, and a refused value of a query parameter or a body named by its pointer and the refusing keyword's reason; [#486](https://github.com/weaveplatform/infraweave/issues/486) a log chunk whose upload the store refuses signed afresh and sent again within one ten-minute budget an outage spends once, a chunk that still fails committed as lost, and each lost chunk, and each below the count the state's report names that was never committed, read and downloaded as `infraweave: part of this log could not be stored.`; [#485](https://github.com/weaveplatform/infraweave/issues/485) every path parameter checked against its schema before the handler, a worker API run ID longer than any run's answered `400` at `#/path/run` like any refused value; [#487](https://github.com/weaveplatform/infraweave/issues/487) the runs partition run weekly and on demand under stress, a share of signed uploads refused as a skewed store refuses them, a slow store and capped run containers, with no assertion or budget changed; [#491](https://github.com/weaveplatform/infraweave/issues/491) every signed transfer of the runner and the launcher, a log chunk, an artifact, a saved workspace, the outputs, a CPU profile, a local preview's archive and a saved workspace's download, retried with a URL signed afresh when the store refuses its signature; [#483](https://github.com/weaveplatform/infraweave/issues/483) every Go function signature that fits on one line of golines' 180 characters joined onto it, and `make sig-check`, in `make lint` and CI's lint job, failing one wrapped that fits; [#463](https://github.com/weaveplatform/infraweave/issues/463) `runs/lifecycle.feature`, every run type, action and timer end to end with each run's history and `run_updated` events, the timers, the reap and the preparing timeout reached by moving time on for one run or worker, and C10, C34, C36, C39, C42 and C44 awaited against it. |
| P11 State management | Done | Epic [#503](https://github.com/weaveplatform/infraweave/issues/503). Done: [#504](https://github.com/weaveplatform/infraweave/issues/504) P11's state URLs, import, rollback, external access, workspaces, retention and Terragrunt units in the plan and decisions; [#505](https://github.com/weaveplatform/infraweave/issues/505) `objectstore.retention.states` and `objectstore.retention.modules` refused at the configuration's load, since a store-wide expiry would delete live objects; [#506](https://github.com/weaveplatform/infraweave/issues/506) `stateUploadUrl` and `stateDownloadUrl`, each URL signed for 15 minutes under a key derived from the data key and sent with no credential, an upload sealed as it streams and kept a day for an import; [#507](https://github.com/weaveplatform/infraweave/issues/507) `searchTofuWorkspaces`, its suggestions, `tofuWorkspaceUnlock` and `tofuWorkspaceUnlockAll`, each release audited and the holding run's next write answered `423`; [#508](https://github.com/weaveplatform/infraweave/issues/508) Terragrunt stacks, `useStateManagement` deciding over `manageState` at creation, and their runs handed Terragrunt and its tool; [#510](https://github.com/weaveplatform/infraweave/issues/510) a stack's state read through the `http` backend with an API key or a bearer token, and by another stack's run with no credential in its code, where `externalStateAccessEnabled` allows it, with no Terraform Cloud service served; [#509](https://github.com/weaveplatform/infraweave/issues/509) a state file imported at a stack's creation through `stackObjectID` and later through `stackManagedStateImport`, under the caller's lock and with no tracked run, task or destroy run under way, a client-encrypted state stored unparsed; [#511](https://github.com/weaveplatform/infraweave/issues/511) `stackManagedStateRollback` making a past version current as a new version, `isStateRollback` until the next write, and `stackSearchManagedStateVersions`; [#513](https://github.com/weaveplatform/infraweave/issues/513) the launcher verifying Terragrunt's signed sums, and Terragrunt's `run --all` with a backend file per unit, each unit in its own state workspace; [#512](https://github.com/weaveplatform/infraweave/issues/512) non-current state versions deleted, row and object, after `state.noncurrent_retention` by the daily `state.retention` task; [#514](https://github.com/weaveplatform/infraweave/issues/514) `state/import.feature`, `state/rollback.feature`, `state/external_access.feature`, `state/urls.feature` and `state/terragrunt_units.feature` proving import, rollback, external access, the URLs' and uploads' expiry and Terragrunt units end to end, and C106 to C110 and C112 to C114 awaited against them. The captures are not yet recorded; until they are, the scenarios assert decision 0010's choices |
| P12 VCS integrations | Done | Epic [#313](https://github.com/weaveplatform/infraweave/issues/313). Done: [#314](https://github.com/weaveplatform/infraweave/issues/314) the plan and decisions rewritten with P12 before runs and every provider a peer; [#315](https://github.com/weaveplatform/infraweave/issues/315) VCS integrations stored with sealed credentials, one default per provider; [#316](https://github.com/weaveplatform/infraweave/issues/316) GitHub, [#317](https://github.com/weaveplatform/infraweave/issues/317) GitLab, [#321](https://github.com/weaveplatform/infraweave/issues/321) Bitbucket Cloud, [#322](https://github.com/weaveplatform/infraweave/issues/322) Bitbucket Data Center and [#323](https://github.com/weaveplatform/infraweave/issues/323) Azure DevOps, each with its integration operations and provider; [#318](https://github.com/weaveplatform/infraweave/issues/318) repositories, branches and users browsed through every provider's integrations; [#319](https://github.com/weaveplatform/infraweave/issues/319) private stacks tracked on every provider, each run handed its source credential; [#320](https://github.com/weaveplatform/infraweave/issues/320) every provider proved by `vcs-provider-integration` against real repositories that Terraform provisions. The Bitbucket Data Center lab is optional: it runs only where the `hosted-vcs-providers` environment holds a licence, and is skipped otherwise. |
| P12b VCS events and feedback | Done | Epic [#529](https://github.com/weaveplatform/infraweave/issues/529): durable webhook intake, push-created runs and native feedback on every provider. [#634](https://github.com/weaveplatform/infraweave/pull/634) records the operation, capture, parity and real-provider evidence for [#550](https://github.com/weaveplatform/infraweave/issues/550) and [#551](https://github.com/weaveplatform/infraweave/issues/551), including final gate and main lab results. Bitbucket Data Center is optional when no licence is configured |
| P13 Policy engine and workflow policies | Done | **M4**. Epic [#635](https://github.com/weaveplatform/infraweave/issues/635); the [delivery audit](policy-workflow-delivery.md) links main `3ff32129`, 1,066 passing API/workflow scenarios, strict capture replays, all four required native providers and verified cleanup. Full certified-FIPS/quality CI passes at 95.4% total / ≥90% per package; this final audit merges only after its own unchanged quality gate. Approved experimental producer evidence and later phase owners remain explicit. |
| P13b Login, task and initialization policies, sampling and simulation | Done | Epic [#636](https://github.com/weaveplatform/infraweave/issues/636), closed with its delivery gate [#666](https://github.com/weaveplatform/infraweave/issues/666); LOGIN admission, account scheme switching, TASK/server INITIALIZATION, sealed evidence, simulation, catalogue and page projections have integrated acceptance proof. [Delivery audit](policy-workbench-delivery.md) records the 31-operation baseline and executable capture/OPA matrix; #666 passed the final combined CI and the main real-provider lab. |
| P14 Public worker pool, Kubernetes workers and signed runs | In progress | Epic [#737](https://github.com/weaveplatform/infraweave/issues/737); the public worker pool, pooled public limits, pool projections, the Kubernetes controller, Pod execution and recovery, the worker chart, worker initialization with isolated commands, signed-run admission and phase-scoped inputs are delivered on Docker and the Terraform-owned k3s lab. The [delivery audit](worker-pool-delivery.md) records every pool operation's success, denial and failure evidence and the requirement matrix; EKS/AKS/GKE hosting and the concurrent three-cloud proof remain with #755–#759. |
| P15 Cloud integrations and OIDC federation | In progress | Epic [#839](https://github.com/weaveplatform/infraweave/issues/839). Done: [#841](https://github.com/weaveplatform/infraweave/issues/841) each account's federation subject template ([#855](https://github.com/weaveplatform/infraweave/pull/855)); [#859](https://github.com/weaveplatform/infraweave/issues/859) federation tokens signed with rotating RSA keys, held locally or in a KMS ([#876](https://github.com/weaveplatform/infraweave/pull/876)); [#860](https://github.com/weaveplatform/infraweave/issues/860) the federation discovery document and JWKS ([#884](https://github.com/weaveplatform/infraweave/pull/884)); [#861](https://github.com/weaveplatform/infraweave/issues/861) every run's OIDC federation token ([#890](https://github.com/weaveplatform/infraweave/pull/890)); [#862](https://github.com/weaveplatform/infraweave/issues/862) its refresh in long phases ([#897](https://github.com/weaveplatform/infraweave/pull/897)); [#864](https://github.com/weaveplatform/infraweave/issues/864) AWS integrations stored and attached to stacks in the `cloud` domain ([#878](https://github.com/weaveplatform/infraweave/pull/878)); [#865](https://github.com/weaveplatform/infraweave/issues/865) the AWS credentials the server assumes, handed to runs ([#885](https://github.com/weaveplatform/infraweave/pull/885)); [#867](https://github.com/weaveplatform/infraweave/issues/867) Azure integrations created through the operator's Entra application and attached to stacks ([#904](https://github.com/weaveplatform/infraweave/pull/904)). Worker-assumed AWS roles, Azure run credentials, the token-exchange fakes, the verifier proofs and the real-cloud proofs remain with [#863](https://github.com/weaveplatform/infraweave/issues/863), [#866](https://github.com/weaveplatform/infraweave/issues/866), [#868](https://github.com/weaveplatform/infraweave/issues/868)–[#874](https://github.com/weaveplatform/infraweave/issues/874). The live federation proofs on each cloud hosting environment wait for P27 task 1, the installation identities. |
| P16 Scheduling, drift detection and stack dependencies | Done | Epic [#967](https://github.com/weaveplatform/infraweave/issues/967). Done: [#968](https://github.com/weaveplatform/infraweave/issues/968) the schedules domain serving scheduled runs, tasks and deletes ([#1006](https://github.com/weaveplatform/infraweave/pull/1006)); [#969](https://github.com/weaveplatform/infraweave/issues/969) resources changed outside the tool read from Terraform and OpenTofu plans ([#1007](https://github.com/weaveplatform/infraweave/pull/1007)); [#970](https://github.com/weaveplatform/infraweave/issues/970) stack dependencies and output references stored as an acyclic graph ([#1005](https://github.com/weaveplatform/infraweave/pull/1005)); [#971](https://github.com/weaveplatform/infraweave/issues/971) runs held on external dependencies until marked complete ([#1012](https://github.com/weaveplatform/infraweave/pull/1012)); [#972](https://github.com/weaveplatform/infraweave/issues/972) scheduled runs, tasks and deletes fired once across replicas, missed firings coalesced ([#1011](https://github.com/weaveplatform/infraweave/pull/1011)); [#973](https://github.com/weaveplatform/infraweave/issues/973) a dependant's run queued with its upstream's and skipped or released when the upstream ends ([#1013](https://github.com/weaveplatform/infraweave/pull/1013)); [#974](https://github.com/weaveplatform/infraweave/issues/974) drift detection on a schedule with reconcile and ignore-state ([#1015](https://github.com/weaveplatform/infraweave/pull/1015)); [#975](https://github.com/weaveplatform/infraweave/issues/975) an upstream's referenced outputs handed to its dependant's run ([#1017](https://github.com/weaveplatform/infraweave/pull/1017)); [#976](https://github.com/weaveplatform/infraweave/issues/976) stacks and resources marked drifted from drift detection runs ([#1039](https://github.com/weaveplatform/infraweave/pull/1039), [#1051](https://github.com/weaveplatform/infraweave/pull/1051)); [#828](https://github.com/weaveplatform/infraweave/issues/828) destroying a stack that has dependants refused ([#1014](https://github.com/weaveplatform/infraweave/pull/1014)); [#977](https://github.com/weaveplatform/infraweave/issues/977) dependency changes needing space admin on the dependant (C166) and the [delivery audit](scheduling-delivery.md) with the integrated proof `runs/schedules_delivery.feature` ([#1063](https://github.com/weaveplatform/infraweave/pull/1063)). The epic stays open until the maintainer closes it |
| P17 Module registry | Done | Epic [#1802](https://github.com/weaveplatform/infraweave/issues/1802). Done: [#1804](https://github.com/weaveplatform/infraweave/issues/1804) and [#1805](https://github.com/weaveplatform/infraweave/issues/1805) the registry's contracts and observed rules ([#1850](https://github.com/weaveplatform/infraweave/pull/1850)); [#1806](https://github.com/weaveplatform/infraweave/issues/1806) the registry domain and its modules ([#1877](https://github.com/weaveplatform/infraweave/pull/1877)); [#1807](https://github.com/weaveplatform/infraweave/issues/1807) runs that belong to a module ([#1912](https://github.com/weaveplatform/infraweave/pull/1912)); [#1808](https://github.com/weaveplatform/infraweave/issues/1808) attached contexts, policies and configuration elements ([#1892](https://github.com/weaveplatform/infraweave/pull/1892)); [#1809](https://github.com/weaveplatform/infraweave/issues/1809) AWS and Azure integrations ([#1928](https://github.com/weaveplatform/infraweave/pull/1928)); [#1810](https://github.com/weaveplatform/infraweave/issues/1810) a module's repository and source ([#1918](https://github.com/weaveplatform/infraweave/pull/1918)); [#1811](https://github.com/weaveplatform/infraweave/issues/1811) versions and their archives, [#1812](https://github.com/weaveplatform/infraweave/issues/1812) their description, search, yank and deletion, [#1813](https://github.com/weaveplatform/infraweave/issues/1813) and [#1814](https://github.com/weaveplatform/infraweave/issues/1814) their test runs, and [#1817](https://github.com/weaveplatform/infraweave/issues/1817) service discovery and the module protocol ([#1955](https://github.com/weaveplatform/infraweave/pull/1955)); [#1815](https://github.com/weaveplatform/infraweave/issues/1815) versions released by pushes, [#1816](https://github.com/weaveplatform/infraweave/issues/1816) local previews and tarball releases, [#1820](https://github.com/weaveplatform/infraweave/issues/1820) every run's registry credentials, [#1824](https://github.com/weaveplatform/infraweave/issues/1824) test runs in the run views, and [#1827](https://github.com/weaveplatform/infraweave/issues/1827) metadata parsed in a run ([#1958](https://github.com/weaveplatform/infraweave/pull/1958)); [#1818](https://github.com/weaveplatform/infraweave/issues/1818) downloads through the server, [#1819](https://github.com/weaveplatform/infraweave/issues/1819) the login protocol, and [#1823](https://github.com/weaveplatform/infraweave/issues/1823) sharing and publication ([#1960](https://github.com/weaveplatform/infraweave/pull/1960)); [#1821](https://github.com/weaveplatform/infraweave/issues/1821) a version's consumers, [#1822](https://github.com/weaveplatform/infraweave/issues/1822) triggers on a release, [#1825](https://github.com/weaveplatform/infraweave/issues/1825) proposed changes, and [#1826](https://github.com/weaveplatform/infraweave/issues/1826) policies on test runs ([#1967](https://github.com/weaveplatform/infraweave/pull/1967), [#1974](https://github.com/weaveplatform/infraweave/pull/1974)); [#1828](https://github.com/weaveplatform/infraweave/issues/1828) the [delivery audit](module-registry-delivery.md) with the integrated proof `registry/modules_delivery.feature` ([#1978](https://github.com/weaveplatform/infraweave/pull/1978)). C55, C293, C364 to C368 are open and wait for the maintainer. The epic stays open until the maintainer closes it |
| P17b Provider registry and GPG keys | Done | Epic [#1803](https://github.com/weaveplatform/infraweave/issues/1803). Done: [#1829](https://github.com/weaveplatform/infraweave/issues/1829) GPG keys, [#1830](https://github.com/weaveplatform/infraweave/issues/1830) Terraform providers, [#1831](https://github.com/weaveplatform/infraweave/issues/1831) the VCS provider lists and [#1832](https://github.com/weaveplatform/infraweave/issues/1832) pending uploads kept while their owner holds them ([#1913](https://github.com/weaveplatform/infraweave/pull/1913), [#1917](https://github.com/weaveplatform/infraweave/pull/1917)); [#1833](https://github.com/weaveplatform/infraweave/issues/1833) draft versions, their platforms and uploads, and [#1834](https://github.com/weaveplatform/infraweave/issues/1834) publication, revocation and verification ([#1960](https://github.com/weaveplatform/infraweave/pull/1960)); [#1836](https://github.com/weaveplatform/infraweave/issues/1836) the provider protocol ([#1967](https://github.com/weaveplatform/infraweave/pull/1967), [#1974](https://github.com/weaveplatform/infraweave/pull/1974)); [#1835](https://github.com/weaveplatform/infraweave/issues/1835) version documentation, and [#1837](https://github.com/weaveplatform/infraweave/issues/1837) the [delivery audit](provider-registry-delivery.md) with the integrated proof `registry/providers_delivery.feature` ([#1978](https://github.com/weaveplatform/infraweave/pull/1978)). C387 and C388 are partly observed and stay open. The epic stays open until the maintainer closes it |
| P18 Notifications, webhooks, Slack and event streams | Done | Epics [#2001](https://github.com/weaveplatform/infraweave/issues/2001) and [#2011](https://github.com/weaveplatform/infraweave/issues/2011). Done: [#2003](https://github.com/weaveplatform/infraweave/issues/2003) each event sent to the notification policies of its space; [#2004](https://github.com/weaveplatform/infraweave/issues/2004) notification text rendered as templates with run logs; [#2005](https://github.com/weaveplatform/infraweave/issues/2005) the notification inbox ([#2023](https://github.com/weaveplatform/infraweave/pull/2023)); [#2006](https://github.com/weaveplatform/infraweave/issues/2006) named webhooks and their secret headers; [#2007](https://github.com/weaveplatform/infraweave/issues/2007) signed deliveries with retries and a delivery log; [#2008](https://github.com/weaveplatform/infraweave/issues/2008) the webhooks of a stack or module; [#2009](https://github.com/weaveplatform/infraweave/issues/2009) pull request comments from a notification policy; [#2010](https://github.com/weaveplatform/infraweave/issues/2010) the streams of run logs, run state and worker pool queues; [#2012](https://github.com/weaveplatform/infraweave/issues/2012) to [#2015](https://github.com/weaveplatform/infraweave/issues/2015) Slack: connecting, run messages, channel access and actions; [#2016](https://github.com/weaveplatform/infraweave/issues/2016) to [#2018](https://github.com/weaveplatform/infraweave/issues/2018) the same for Microsoft Teams; [#2054](https://github.com/weaveplatform/infraweave/issues/2054) and [#2056](https://github.com/weaveplatform/infraweave/issues/2056) Slack and Teams tested every night with real messages; [#2019](https://github.com/weaveplatform/infraweave/issues/2019) both services followed by hand from connecting to removal. |
| P18b Audit trail and observability | In progress | **M5**. Epics [#2105](https://github.com/weaveplatform/infraweave/issues/2105), [#2113](https://github.com/weaveplatform/infraweave/issues/2113) and [#2120](https://github.com/weaveplatform/infraweave/issues/2120). Done: [#2106](https://github.com/weaveplatform/infraweave/issues/2106) to [#2112](https://github.com/weaveplatform/infraweave/issues/2112) the audit trail: every change recorded, searched, and sent to a webhook and to OpenTelemetry destinations ([#2146](https://github.com/weaveplatform/infraweave/pull/2146)); [#2114](https://github.com/weaveplatform/infraweave/issues/2114) to [#2119](https://github.com/weaveplatform/infraweave/issues/2119) usage, metrics, traces and run diagnostics; [#2121](https://github.com/weaveplatform/infraweave/issues/2121) to [#2132](https://github.com/weaveplatform/infraweave/issues/2132) platform health: dependencies, integrations, workers and processes measured, the installation's status, logs over OTLP, and the [shipped dashboard and alerts](monitoring.md). Left: `Run.otelTraceForJaegerDownloadURL`, a run's trace as a Jaeger file. |
| P18c Flows engine and API | Not started | |
| P18d Flows apps, agents and Deploy blocks | Not started | **M6** |
| P19b VCS agent pools and other source providers | Not started | |
| P20 Other vendors | In progress | Done: [#558](https://github.com/weaveplatform/infraweave/issues/558) each vendor's contract in decisions 0008, 0009, 0010, 0016 and 0024, from what Pulumi, kubectl and ansible-core write when driven, kept in `test/fixtures/vendor-documents`, and from AWS's CloudFormation reference |
| P20b Ansible, OpenTofu migration and plugins | Not started | |
| P21 Blueprints, templates and external integrations | Not started | |
| P22 Resources, search and console support | Not started | |
| P22b Scans | Not started | **M7** |
| P23 Organization identity providers, SCIM and MFA | Done | Epic [#838](https://github.com/weaveplatform/infraweave/issues/838), brought forward ahead of the cloud worker proofs, with its delivery gate [#853](https://github.com/weaveplatform/infraweave/issues/853); report [36](../research/reference/36-identity-provider-integration.md) holds its library and test identity provider research. The [delivery audit](identity-provider-delivery.md) records every SSO, Auth, Sessions and Security Keys, Account Settings, untagged and `Organization` tag operation of P23 with passing success, denial and failure scenarios, the integrated admission, seat, provisioning and deactivation proof on two replicas, the certified-FIPS refusals and the pending captures. Done: [#840](https://github.com/weaveplatform/infraweave/issues/840) identity provider key sets with `x5c` under certified FIPS ([#854](https://github.com/weaveplatform/infraweave/pull/854)); [#842](https://github.com/weaveplatform/infraweave/issues/842) the organization's identity providers, managed through the Organization tag ([#856](https://github.com/weaveplatform/infraweave/pull/856)); [#843](https://github.com/weaveplatform/infraweave/issues/843) test OIDC identity providers with sign-in flows and faults ([#875](https://github.com/weaveplatform/infraweave/pull/875)); [#844](https://github.com/weaveplatform/infraweave/issues/844) sign-in through an organization's OIDC provider ([#883](https://github.com/weaveplatform/infraweave/pull/883)); [#845](https://github.com/weaveplatform/infraweave/issues/845) OIDC single sign-on configured through the SSO tag ([#886](https://github.com/weaveplatform/infraweave/pull/886)); [#846](https://github.com/weaveplatform/infraweave/issues/846) identity provider groups carried into managed user groups ([#888](https://github.com/weaveplatform/infraweave/pull/888)); [#847](https://github.com/weaveplatform/infraweave/issues/847) linking and unlinking a member's identities ([#895](https://github.com/weaveplatform/infraweave/pull/895)); [#852](https://github.com/weaveplatform/infraweave/issues/852) the account's OIDC subject template through the SSO tag ([#893](https://github.com/weaveplatform/infraweave/pull/893)); [#889](https://github.com/weaveplatform/infraweave/issues/889) admission through identity provider groups ([#898](https://github.com/weaveplatform/infraweave/pull/898)); [#848](https://github.com/weaveplatform/infraweave/issues/848) sign-in through an organization's SAML provider ([#925](https://github.com/weaveplatform/infraweave/pull/925)); [#849](https://github.com/weaveplatform/infraweave/issues/849) sign-in through GitHub OAuth ([#927](https://github.com/weaveplatform/infraweave/pull/927)); [#850](https://github.com/weaveplatform/infraweave/issues/850) SCIM v2 provisioning ([#930](https://github.com/weaveplatform/infraweave/pull/930)); [#851](https://github.com/weaveplatform/infraweave/issues/851) MFA with security keys and the session lifetime ([#946](https://github.com/weaveplatform/infraweave/pull/946)); [#853](https://github.com/weaveplatform/infraweave/issues/853) the delivery proof. The epic stays open until the maintainer closes it |
| P24 infraweave Terraform provider | Not started | |
| P24b infraweavectl | Not started | **M8** |
| P24c Console | Not started | **M9** |
| P25 AI integrations, Infra Assistant and MCP | Not started | |
| P25b Intent | Not started | **M10** |
| P27 Reference deployments and packaging | Not started | **M11** |
| P28 Capture replay and qualification | Not started | **M12** |

## Milestones

| Milestone | Reached after | Demonstrable outcome |
|---|---|---|
| M1 Walking skeleton | P1c | `infraweave serve`, built with `-cover`, runs as a subprocess under godog and every step drives it through `pkg/sdk`; every reference operation is classified served, served with divergence, superseded or missing by `make verify-parity`; depguard enforces decision 0004's shared rules over the whole tree |
| M2 Authorized API on PostgreSQL | P5 | An operator creates an organization with its first account, and an organization admin adds a second account whose data the first cannot see; an API key exchanges for a token that works in its own account only; spaces and roles decide every route; a feature in `features.disabled` answers `403 feature-disabled`; a stack is created, read, replaced with `PUT`, merged with `PATCH`, locked, searched and deleted, and survives a restart and a second `serve` replica |
| M3 First run | P9 | `runs/terraform.feature` and `runs/tofu.feature`: a tracked run on a private Docker worker fetches its source, plans, waits for `runConfirm`, applies through the managed state backend into the object store, masks a secret in its log and reaches `FINISHED` |
| M4 GitOps loop | P13 | The walkthrough passes against GitHub, GitLab, Bitbucket Cloud and Azure DevOps: actual pushes/requests/webhooks, both plan dialect warnings, one native check/comment, OpenTofu superseding/cancel, terminal trigger isolation and edit/revert path union; cleanup verified. Deterministic provider models remain separate regression evidence |
| M5 Deploy core | P14, P15, P16, P17b and P18b | Public worker pool and Kubernetes workers, cloud credentials through OIDC, schedules, drift detection, stack dependencies, the module and provider registries, notifications, webhooks, Slack, the event streams, the audit trail and the per-account metrics all pass their features |
| M6 Flows | P18d | A flow's Deploy trigger block reacts to a real run and a Trigger Run block starts another; a Go app built on `pkg/flows/appsdk` runs on a Flows agent; every expression in the flow is CEL |
| M7 Ecosystem | P19b, P21 and P22b | Every VCS provider, VCS agent pools, every vendor of report 20, blueprints and templates, the resources view, generic search, the console-support operations and scans pass their features |
| M8 Identity and clients | P24b | SAML and OIDC identity providers at the organization, SCIM, MFA and identity linking work, and each account's login policies decide who enters it; infraweave's provider passes schema parity and apply, empty plan, import, empty plan and destroy for every resource that is not superseded, Flows resources included; `infraweavectl` covers report 06 section 8 and its `flows` group covers `flowctl` |
| M9 Console | P24c | The console, embedded in `infraweave`, passes every Playwright journey against a real `infraweave all` with no CSP, other-origin or accessibility violation |
| M10 Intelligence | P25b | AI integrations, Infra Assistant, the hosted `/mcp` server and Intent work against recorded providers |
| M11 Release | P27 | Signed binaries, images, the Helm charts, the Compose file and the Terraform modules install infraweave; an upgrade from the previous release runs both versions against one database |
| M12 Qualified | P28 | Every capture of report 30 is replayed or recorded as unobtainable; report 26 has no row in `missing` or `partial` |

## Sequence

```mermaid
flowchart LR
  P0[P0 Reference] --> P1[P1 Served skeleton]
  P1 --> P1b[P1b Domain layout]
  P1b --> P1c[P1c Harness and SDK]
  P1b --> P1d[P1d Flows reference]
  P1c --> P2[P2 PostgreSQL]
  P2 --> P2c[P2c Queue, outbox and events]
  P2c --> P2b[P2b Objects and secrets]
  P2b --> P3[P3 Identity]
  P3 --> P3b[P3b Organizations and features]
  P3 --> P4[P4 Spaces and authz]
  P3b --> P3c[P3c Feature previews]
  P4 --> P3c
  P4 --> P5[P5 Stacks]
  P3b --> P5
  P5 --> P4b[P4b Roles and bindings]
  P3b --> P4b
  P5 --> P6[P6 Configuration and expressions]
  P5 --> P6b[P6b Sources]
  P6b --> P7[P7 Run machine]
  P6b --> P12[P12 VCS integrations]
  P7 --> P8[P8 Workers]
  P6 --> P8
  P8 --> P8b[P8b State backend]
  P6 --> P9[P9 First run]
  P8b --> P9
  P12 --> P9
  P9 --> P10[P10 Run lifecycle]
  P10 --> P11[P11 State management]
  P10 --> P12b[P12b VCS events and feedback]
  P12 --> P12b
  P12b --> P13[P13 Policies]
  P13 --> P13b[P13b Login and other policies]
  P4b --> P13b
  P13 --> P14[P14 Public worker pool and Kubernetes]
  P9 --> P15[P15 Cloud and OIDC]
  P10 --> P16[P16 Schedules and dependencies]
  P13 --> P17[P17 Module registry]
  P15 --> P17
  P17 --> P17b[P17b Provider registry]
  P13 --> P18[P18 Events, webhooks and streams]
  P18 --> P18b[P18b Audit and observability]
  P18 --> P18c[P18c Flows engine]
  P4b --> P18c
  P1d --> P18c
  P18c --> P18d[P18d Flows apps and agents]
  P21 --> P18d
  P12b --> P19b[P19b VCS agents and sources]
  P11 --> P20[P20 Vendors]
  P13 --> P20
  P20 --> P20b[P20b Ansible and plugins]
  P16 --> P21[P21 Templates]
  P20b --> P22[P22 Resources and search]
  P22 --> P22b[P22b Scans]
  P14 --> P22b
  P13b --> P23[P23 Identity providers and SCIM]
  P23 --> P24[P24 Provider]
  P21 --> P24
  P22b --> P24
  P19b --> P24
  P18b --> P24
  P18d --> P24
  P17b --> P24
  P15 --> P24
  P25 --> P24
  P24 --> P24b[P24b infraweavectl]
  P24b --> P24c[P24c Console]
  P18d --> P24c
  P25b --> P24c
  P3c --> P24c
  P15 --> P25[P25 AI and MCP]
  P3b --> P25
  P25 --> P25b[P25b Intent]
  P14 --> P25b
  P14 --> P27i[P27 task 1 Installation identities]
  P15 --> P27i
  P24c --> P27[P27 Packaging]
  P27i --> P27
  P25b --> P27
  P27 --> P28[P28 Qualification]
```

The chart shows the main edges; each phase's **Depends on** line is the full
list. Numbering does not serialize independent work: a phase starts as soon as
the phases it depends on are done.

**Critical path:** P0 → P1 → P1b → P1c → P2 → P2c → P2b → P3 → P4 → P5 → P6b →
P7 → P8 → P8b → P9 → P10 → P12b → P13 → P20 → P20b → P22 → P22b → P24 → P24b →
P24c → P27 → P28, the longest chain of **Depends on** edges (26 edges). Between
P5 and P8, P6 is one phase shorter than P6b → P7, and between P6b and P9, P12
is two phases shorter than P7 → P8 → P8b. P20 waits on P13, whose
`internal/iac/sanitize` sanitizes every vendor's plan, so P11 is one phase
shorter than P12b → P13 between P10 and P20. From P13 to P24, the Flows chain
(P18 → P18c → P18d) is one phase shorter than the vendor chain, and the policy
and identity chain (P13b → P23), the registry chain (P17 → P17b) and the audit
chain (P18 → P18b) are each two phases shorter.

**Parallel lanes:**
- P2c comes before P2b, because object storage registers `blob.delete` and
  `blob.expire` on the queue and `secrets rotate` enqueues `secrets.reseal`.
  P2c also fixes the event envelope that P18 and the Flows engine share.
- P1d runs beside P1c once P1b lands; nothing waits on it before P18c.
- P3b runs beside P4. P4b follows P5, because stack role bindings bind a
  stack. P3c follows P3b and P4, since the preview gate sits in P3b's
  feature lookup and only account admins opt an account in; no phase but
  the console (P24c) waits on it. P3b's authorization server is ready long
  before `/flows/mcp` (P18c, through P4b) and `/mcp` (P25) use it.
- P6 and P6b run side by side once P5 lands, and P7 follows P6b, because a
  run is created on its stack's tracked commit. P8 needs P6 and P7, because
  the run handover carries the resolved environment.
- P12 runs beside P7, P8 and P8b once P6b lands. P9 needs it, because the
  handover carries the run's source credential, and P12b needs it, because
  events arrive through integrations.
- P15 (cloud and OIDC) starts once P9 lands, and Intelligence (P25 → P25b)
  follows it.
- P27 task 1, the installation identities, starts once P14 and P15 land,
  ahead of the rest of P27, which keeps its place on the critical path;
  P15's live federation proofs and its delivery record follow it.
- Once P10 lands, four lanes run independently:
  - state and vendors: P11, then P20 once P13 has landed, → P20b → P22 →
    P22b;
  - VCS and policy: P12b → P13, then P19b, P13b → P23, P14,
    P17 → P17b (with P15) and P18 → P18b, each from P13 or P12b as its
    **Depends on** line says;
  - events and Flows: P18 → P18c → P18d, once P4b has landed for Flows
    roles and P21 for the Deploy Template and Deploy Blueprint blocks;
  - scheduling and templates: P16 → P21, where P21 also needs P12b.
- Events (P18 → P18b) start once P13 lands, because notification policies
  route every event.
- P24 waits for every phase whose operations a provider resource calls; P24b
  follows it so the CLI and provider share fixtures, and the console (P24c)
  follows P24b because its journeys cover every surface, Flows and Intent
  included.

**Adjustments to report 26's provisional spine.** Report
[26 section 1.4](../research/reference/26-scope-and-tiers.md#14-provisional-phase-spine)
gives a provisional phase spine. Each change below follows a dependency the
research shows. Where option 5's
[domain status table](../research/architecture-options/5-modular-monolith.md#domain-status-by-phase)
assigns a domain to another phase, this plan's assignment holds.

| Change | Why |
|---|---|
| P1b and P1c inserted after P1 | Decision [0004](../research/decisions/0004-repository-architecture.md) moves today's packages into the domain layout and enables depguard; decision [0016](../research/decisions/0016-testing-and-acceptance.md) defines the harness, the test-name split and the parity outcomes. Doing both before persistence lands every later phase in its final package and inside a working test loop, as `CLAUDE.md`'s correctness-loop rule requires |
| P1d inserted after P1b | Decision [0018](../research/decisions/0018-flows-runtime.md)'s Flows reference needs only `specref` and the renamed served document; built straight after the layout moves, it holds the Flows clients' operations as a parity list from the start, and the weekly refresh reports upstream Flows changes long before P18c scaffolds from it |
| `pkg/sdk` lands in P1c | Decision [0001](../research/decisions/0001-rest-first-spacelift-surface.md) makes the SDK the base of every Go client, and decision [0016](../research/decisions/0016-testing-and-acceptance.md)'s steps drive the API through it, so every scenario from the first one also tests the SDK |
| P2 split into P2, P2c and P2b | P3 seals signing keys and idempotency bodies ([0006](../research/decisions/0006-authentication-and-tokens.md), [0005](../research/decisions/0005-persistence-postgresql.md)), so object storage and the keyring ([0013](../research/decisions/0013-secrets-at-rest.md)) come first, and they run their jobs on the queue |
| The work queue, cron, outbox and event envelope move from P7 to P2c | `blob.expire` and `blob.delete` ([0005](../research/decisions/0005-persistence-postgresql.md)), `authn.keys.rotate` and `authn.sessions.expire` ([0006](../research/decisions/0006-authentication-and-tokens.md)) and `idempotency.purge` are queue jobs and periodic tasks ([0011](../research/decisions/0011-persistent-work-queue.md)), needed long before runs. The one event model of [0015](../research/decisions/0015-events-notifications-webhooks-audit.md) and [0018](../research/decisions/0018-flows-runtime.md) is fixed with the outbox, so Deploy and Flows emit the same envelope. P7 keeps the run state machine and `run.schedule` |
| The object store emulators, the `fips-only` job and the scheduled cloud job land in P2b | Decision [0016](../research/decisions/0016-testing-and-acceptance.md) runs `objectstoretest` on RustFS, fake-gcs-server, Azurite and `fs` in every pull request and against the real services nightly, and runs the tests under `fips140=only`; each lands with the drivers and the crypto it checks ([0013](../research/decisions/0013-secrets-at-rest.md)) |
| Process logging, request IDs and the admin listener's health endpoints move from P18 to P2 | Every process mode reports `/readyz` against PostgreSQL from its first connection ([0017](../research/decisions/0017-observability-and-health.md), [0004](../research/decisions/0004-repository-architecture.md)); P18b keeps metrics, the per-account series and run tracing |
| P3 and P4 split into P3, P3b, P4 and P4b | Size: about 110 identity operations and 47 spaces and roles operations |
| The organization level, the feature catalogue, tiers, billing, the `features` operations of the operator API and the OAuth authorization server land in P3b; the operator API's document and its `access` operations land in P3 | Every operation of every served document carries `x-infraweave-feature` ([0021](../research/decisions/0021-capability-scope-and-supersession.md)), so the gate exists before the first domain beyond identity; entitlement and pooled limits belong to the organization, and `seats` counts the members and keys P3b creates across its accounts. The authorization server ([0006](../research/decisions/0006-authentication-and-tokens.md)) needs only P3's sessions and P3b's redirect allowlist, and it stays off the critical path there. The operator API is the only way to create an organization and to set its break-glass credential, so it ships with the break-glass login that needs it |
| Expressions land in P6 | Environment interpolation is the first surface of decision [0024](../research/decisions/0024-expression-language.md); `internal/platform/expr` and its endpoints exist before workflow files (P10), notification text (P18), templates (P21) and Flows (P18c) need them |
| Private pools move from P14 to P8; the public worker pool moves from P8 to P14 | Every acceptance run uses a private pool ([0016](../research/decisions/0016-testing-and-acceptance.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md)); the pool token CSR of [0008](../research/decisions/0008-run-execution-and-worker-protocol.md) is the private pool's path, and the public worker pool is an optional operator-run pool on the same protocol |
| P8b inserted before P9 | The first real run writes state through infraweave's `http` backend ([0016](../research/decisions/0016-testing-and-acceptance.md), [0010](../research/decisions/0010-state-backend.md)). P11 keeps import, rollback, external access, the signed URLs and Tofu workspaces. Its acceptance acts as a worker over `/worker/v1` and runs `terraform` and `tofu` itself, so it needs no runner before P9's |
| P6b inserted before P7; `runTrigger` moves from P9 to P7; `stackSyncCommit` and `stackSetCurrentCommit` move from P12 to P6b | A run is created on its stack's tracked commit, so the commit's source comes before the run machine: `vcs` begins with `Source` and the raw Git provider ([0012](../research/decisions/0012-vcs-integration-model.md)), served in acceptance by Gitea ([0016](../research/decisions/0016-testing-and-acceptance.md)). P7's queue and P8's claim then act on runs `runTrigger` created, and P9 adds their execution |
| The raw Git `Source` moves from P19 to P6b | The first tracked run needs a source with no webhook; decision [0016](../research/decisions/0016-testing-and-acceptance.md) serves it from Gitea |
| P12 moves before P9, after P6b; its webhooks, processing and feedback become P12b after P10; P19's providers join both, and P19 folds into them | Every provider is a peer ([0012](../research/decisions/0012-vcs-integration-model.md)): GitHub, GitLab, Bitbucket Cloud, Bitbucket Data Center and Azure DevOps each gain every capability in the same phase. Integrations need only stacks and P6b's sources, and a private repository needs an integration's credential before its first run, so P12 runs beside P7 to P8b. Webhooks create proposed runs, which P10 completes, so events and feedback wait for it. P19b keeps its name |
| Login policies and the `LOGIN_POLICIES` scheme move from P4 to P13b | They evaluate through decision [0009](../research/decisions/0009-policy-engine-opa.md)'s engine ([0007](../research/decisions/0007-authorization-spaces-and-roles.md)) |
| Flows moves from the end of the spine to P18c and P18d | Flows is built on Deploy's events from the start ([0018](../research/decisions/0018-flows-runtime.md)): the engine needs the fan-out of P18 and the queue of P2c, nothing later, and its clients join `infraweavectl` and the provider in P24 and P24b |
| P3c added for feature previews | The reference schema of 2026-11-23 adds `featurePreview`, `accountSetFeaturePreviewsEnabled` and `featurePreviewSetPersonalEnabled`. infraweave serves them over its own catalogue ([0021](../research/decisions/0021-capability-scope-and-supersession.md#feature-previews)), so they follow P3b's catalogue and P4's account admins instead of waiting for a later phase, and the console's pages for them join P24c |
| P24c added for the console | Decision [0023](../research/decisions/0023-console.md) builds a console over the public API only, so it follows the last client phase and covers every surface |
| P12, P13, P17, P20, P22, P24 and P25 each split in two; P18 splits in four | Size: each part is a few pull requests. P18's parts are events, audit and observability, the Flows engine, and Flows apps and agents |
| A minimal Terragrunt vendor moves from P20 to P11 | P11's exit runs `state/terragrunt_units.feature` and captures C113 and C114, which need a Terragrunt stack whose units each reach their own workspace, and P20 depends on P11. P11 takes the vendor, its release index, a run specification that names Terragrunt and its tool, the launcher's verification and the runner's `run --all` with a backend per unit; P20 keeps smart sanitization, `MANUALLY_PROVISIONED`, `skipReplan`, explicit stacks, the version operations, the changes view, outputs and the policy input (maintainer, 2026-11-16) |
| P28 added | Decision [0016](../research/decisions/0016-testing-and-acceptance.md) replays captures as fixtures, and report [30](../research/reference/30-open-questions.md) lists 269 of them; qualification closes the loop once an authorized account is available |
| P23 brought forward ahead of the cloud worker proofs, with P15's account subject template | A platform deployed to a cloud needs a real sign-in to onboard an account, and only P23 makes a member `active`; P23 depends only on P3b and P13b, both done, and its `oidcSubjectTemplate` reads the subject template P15 stores, so that part of P15 task 1 lands first (maintainer, 2026-11-24) |
| P27 task 1, the installation identities, brought forward ahead of the rest of P27 | The live cloud credential federation proofs need the server's and the launchers' cloud identities and one owner for the principals an installation creates, which no earlier phase builds; the task needs only P14's worker modules and P15's credential code (maintainer, 2026-12-17) |
| Report 26's provisional Terraform phases remapped | The reference rows `spacelift_worker_pool`, `spacelift_worker_pools` and `spacelift_worker_pool_recycle` to P8; `spacelift_ips` to P14; `spacelift_current_stack` and `spacelift_current_space` to P9, where the in-run token first exists; `spacelift_idp_group_mapping` to P3b; the Billing tag to P3b, with `usage` in P18b; the OAuth tag to P18, with the Slack redirect; the Worker Pools tag to P8. [capabilities.json](../data/capabilities.json) is the assignment |

## Adding a domain

The phase that creates a domain wires it into the
[declared graph](repo-layout.md#declared-graph) in the same pull request:

- `.golangci.yml` gains its `graph-<domain>` rule. Its entries in
  `constructors` and `shared-below-domains`, and in `core-not-adapters` for a
  hexagon, are there from P1b, and `agent-isolation` needs none; a domain
  outside the 19 adds those entries too.
- `internal/app/domains.go` constructs it at its place in the construction
  order, its migration stream registers at the same place, and
  `internal/app/router.go` embeds its `<Domain>API` alias.
- Each import edge whose other end already exists lands with it. An edge to
  a domain that arrives later lands with that later phase.
- Its tables hold other domains' IDs as plain columns, never foreign keys.
  Each such column comes with a hold on the owner's `api/` where the row is
  written, a guard registered with the owner for its deletes and moves, its
  purge of a deleted account, which `internal/app` subscribes to
  `account.deleted`, and its declaration among the held columns the nightly
  orphan count reads
  ([0004](../research/decisions/0004-repository-architecture.md#repository-shape-a-modular-monolith)).
  Its store tests migrate the platform stream and its own, and fake the
  other domains' `api/`; the hold and guard race is tested in
  `internal/app`.
- A back edge, a call to a domain constructed later, is bound in
  `internal/app` by the first phase that makes the call.

`TestUnitDepguardFixtures` fails on a domain directory without its rule
entries, and `TestAccSchemaDependencies` on a key or view between two
domains.

## P0: Specification reference

Decisions: [0001](../research/decisions/0001-rest-first-spacelift-surface.md), [0002](../research/decisions/0002-reference-sources-and-licensing.md).

**Depends on:** nothing.

The Spacelift reference is the parity oracle every later phase is measured
against: a REST projection of every GraphQL root field, enriched with the Bruno
collection and the Terraform provider, with a coverage report that accounts for
every field ([#5](https://github.com/weaveplatform/infraweave/issues/5)).

**Tasks**
1. `internal/devtools/specref` and `tools/specref`: `fetch`, `generate` and `check`
   over the snapshots in `api/reference/spacelift/` (`introspection.json`,
   `bruno.json`, `terraform-schema.json`, `terraform-operations.json`,
   `sources.lock.yaml`), producing `spacelift.openapi.yaml`,
   `rest-mapping.yaml` and `coverage.md`. Tests: the golden spec in
   `internal/devtools/specref/testdata/golden/`.
2. `make reference-fetch`, `make reference` and `make verify-reference`, and
   the weekly `openapi-spec-update.yml` refresh.
3. `specref inventory`, which generates the register
   [`graphql-inventory.json`](../data/graphql-inventory.json) and report
   [29](../research/reference/29-data-model-inventory.md) that summarises it,
   and their drift check in `make verify-reference`.

**Exit criteria**
- 725 reference operations in 53 tags plus 8 untagged, 622 routed root fields
  and 43 excluded, every exclusion with its reason in `coverage.md`.
- `make verify-reference` fails on any drift of the reference, of report 29
  or of the GraphQL inventory register.
- `make gate` passes at 95% in total and 90% per package.

**Outcome: done.** The research and decision layer built on it is reports 01
to 31 and decisions 0001 to 0024.

## P1: Served API skeleton

Decisions: [0001](../research/decisions/0001-rest-first-spacelift-surface.md), [0003](../research/decisions/0003-api-conventions.md).

**Depends on:** P0.

infraweave serves its own REST API: fragments scaffolded from the reference,
bundled into `api/api.openapi.yaml` and generated into a strict chi server
in which every operation answers `501` until a family implements it (epic
[#8](https://github.com/weaveplatform/infraweave/issues/8)). Its packages
sit where P1b places them; the paths below are those.

**Tasks**
1. Done: [#9](https://github.com/weaveplatform/infraweave/issues/9) `internal/devtools/openapibundle` and `tools/openapi-bundle` bundle
   `api/src/api/*.yaml`; [#12](https://github.com/weaveplatform/infraweave/issues/12) `specref scaffold` and `make scaffold`
   seed `api/src/api/paths-stacks.yaml` (69 Stacks and 3 Runs
   operations); [#13](https://github.com/weaveplatform/infraweave/issues/13) `make generate` writes the strict server and
   `UnimplementedStrict` into `internal/platform/gen/api` and the client
   into `pkg/client/api`, with `make verify-generate`; [#10](https://github.com/weaveplatform/infraweave/issues/10) decision
   0003 and `api/src/api/components-common.yaml`.
2. Done: [#14](https://github.com/weaveplatform/infraweave/issues/14) `cmd/infraweave` with `serve` and `version`;
   `internal/app` and `internal/platform/httpkit` build the chi router with request ID and recovery,
   mounts the strict handler under `/api/v1`, turns `404` and `405` into
   problem details and serves `GET /livez` on the admin listener
   (`server.admin_listen`, `:9090`), never on the API listener
   ([0017](../research/decisions/0017-observability-and-health.md#health)).
   Strict YAML config with flag over environment over file. Tests:
   unit tests for `/livez`, a `501` stub, `404`, `405`
   and recovery; config precedence and unknown-key
   rejection; `api/served.feature`.
3. Done: [#15](https://github.com/weaveplatform/infraweave/issues/15) `internal/platform/httpkit/middleware/ratelimit`,
   `internal/platform/httpkit/middleware/idempotency` and
   `internal/platform/httpkit/page`: token buckets per caller and cost class
   from `x-infraweave-cost`, `X-RateLimit-*` headers and `429` with
   `Retry-After`; `Idempotency-Key` replay, `409` in flight and `422` reuse;
   the `api-disabled` switch; opaque versioned cursors with
   `invalid-cursor`. In-memory stores behind interfaces until P2; settings
   under `server.rate_limit` and `server.idempotency`. Tests: a
   `-race` test of concurrent reservations, limiter refill with an injected
   clock, cursor tamper cases, `api/served.feature` scenarios for `429`,
   replay and the disabled caller. Records DV-003 to DV-007.
4. Done: [#11](https://github.com/weaveplatform/infraweave/issues/11) `specref parity` in `internal/devtools/specref` with `make parity` and
   `make parity-baseline`: present, missing, moved and infraweave-only
   operations by tag, against `api/parity-baseline.deploy.json`; the `api/` test
   fails on a regression and on an entry that is now present.

**Exit criteria**
- The epic's acceptance holds on `main`: `make generate` reproduces the
  committed bundle, server, client and stubs byte for byte; a Stacks route
  answers a `501` problem, `/livez` answers `200` on the admin listener and an unknown path answers a
  `404` problem; a retried `POST` acts once; an exhausted budget answers
  `429` with `Retry-After`.
- The parity report shows the 72 scaffolded operations present and every
  other reference operation in the baseline.
- `make gate` passes at 95% in total and 90% per package.

## P1b: Domain layout and depguard

Decisions: [0004](../research/decisions/0004-repository-architecture.md), [0016](../research/decisions/0016-testing-and-acceptance.md).

**Depends on:** P1.

Today's packages move into option 5's tree before any domain exists, so no
later phase pays for a move, and depguard starts enforcing the boundaries
with a clean run over the whole tree.

**Tasks**
1. Move per option 5's [package mapping](../research/architecture-options/5-modular-monolith.md#package-mapping)
   and the [repo layout](repo-layout.md):
   `internal/buildinfo` to `internal/platform/buildinfo`,
   `internal/server/problem` to `internal/platform/httpkit/problem`,
   `internal/server/{ratelimit,idempotency,pagination}` to
   `internal/platform/httpkit/{middleware,page}`, `internal/specref`,
   `internal/openapibundle`, `internal/stubgen`, `internal/docscheck` and
   `internal/dataview` to `internal/devtools/...`. The rest of
   `internal/server` splits four ways: the listener lifecycle and the
   two-listener drain to `internal/platform/httpkit/serve`, which the agent
   process modes share from P8; `GET /livez` to `internal/platform/observe`;
   recovery and the `404` and `405` problem handlers to
   `internal/platform/httpkit/middleware`; routing and the operation table
   the guards read (`operations.go`) to `internal/app`. Update the `Makefile` (`LDFLAGS`, `generate`,
   `verify-generate`, `docs-check`), `.testcoverage.yml` and the `tools/`
   imports.
2. Rename the served document from `deploy` to `api`
   ([#73](https://github.com/weaveplatform/infraweave/issues/73)), since it
   holds Deploy and Flows alike ([0018](../research/decisions/0018-flows-runtime.md)):
   `api/src/deploy` becomes `api/src/api`, `api/oapi-server-deploy.yaml`
   and `api/oapi-client-deploy.yaml` become `api/oapi-server-api.yaml` and
   `api/oapi-client-api.yaml`, the bundle becomes `api/api.openapi.yaml`,
   `pkg/client/deploy` becomes `pkg/client/api`, `api/parity-baseline.json`
   becomes `api/parity-baseline.deploy.json`, `TestUnitDeployParity` and
   `TestUnitDeployParityChecks` become `TestUnitAPIParity` and
   `TestUnitAPIParityChecks`, and `api/deploy_test.go` becomes
   `api/api_test.go`, its `TestUnitDeployBundleCurrent`,
   `TestUnitDeployConventionComponents` and `TestUnitDeployProblemTypes`
   becoming `TestUnitAPIBundleCurrent`, `TestUnitAPIConventionComponents`
   and `TestUnitAPIProblemTypes`. The same pull request updates the
   documents that describe the code as it stands and so name the old files:
   the `README.md` sections on the served API and the `make` targets, report
   26's state computation and versions, report 01's scaffold row, this
   plan's REST bullet, decision 0004's "Today it holds" sentence, decision
   0001's implemented checks, decision 0022's problem-type check and
   `docs/data/README.md`. Regenerate the strict server into
   `internal/platform/gen/api` (package `api`) through the renamed server
   configuration's output; stubgen reads the new path.
   `internal/app/router.go` composes an `apiServer` struct that
   embeds each domain's partial and `UnimplementedStrict` one level deeper,
   with `var _ api.StrictServerInterface = apiServer{}`. An embedded
   field takes its type's name, so each domain's `assembly/` package
   re-exports its partial under its domain's name (`StacksAPI`); no
   domain exists yet, so the struct holds only the stubs.
3. Create `internal/kernel` with `page.go` (decision 0003's cursor and page,
   which `httpkit/page` encodes); `ids.go` lands with P2 and `principal.go`
   with P3. `internal/app/config.go` becomes the package `internal/app/config`
   with its keys, flags and strictness unchanged, and `internal/app/modes.go`
   holds `app.Serve`; `platform.go` lands with P2 and `domains.go` with the
   first domain. The server process modes are cobra files in
   `cmd/infraweave` (`serve`, `version`; the others land with their phases).
   From P8, the agent process modes' commands live in `internal/agent/cli`
   and register through the one `cmd/infraweave/agent.go`, which imports no
   `internal/app` ([repo layout](repo-layout.md#annotated-tree)).
4. `.golangci.yml`: enable depguard with the shared rules of option 5's
   [tests and enforcement](../research/architecture-options/5-modular-monolith.md#tests-and-enforcement)
   and the [repo layout](repo-layout.md#depguard-rules): `api-packages`,
   `constructors`, `core-not-adapters`, `shared-below-domains`,
   `agent-isolation`, `devtools` and `public-packages`, the `pkg/` rule of
   decision 0004 that nothing under `pkg/` imports `internal/`.
   `agent-isolation` is an allow list: outside its own tree, `internal/agent`
   imports only `internal/kernel`, `internal/iac`, `pkg/flows/app/v1` and the
   platform packages `buildinfo`, `observe`, `rego`,
   `httpkit/serve`, `seal` and `expr`. No domain exists yet, so no
   `graph-<domain>` rule lands here; each domain's phase adds its own
   ([adding a domain](#adding-a-domain)). depguard rejects a rule with an
   empty list, so `constructors` and `shared-below-domains` name all 19
   domains and `core-not-adapters` all 8 hexagons from the start. Add
   forbidigo for `time.Sleep` in `_test.go` files
   ([0016](../research/decisions/0016-testing-and-acceptance.md)), and lint
   the whole tree, tests, `cmd/` and `tools/` included.
5. `make lint-fixtures` lints `test/depguard`, a module of its own, with the
   repository's `.golangci.yml`: a domain that imports another domain's
   `internal/` and `assembly/` packages, an `api/` package that imports a
   sibling of an allowed package (`internal/platform/outboxutil`), a
   hexagon's core that imports its adapters, a platform package that
   imports a domain, an agent package that imports `internal/platform/sql`
   and `pkg/sdk`, a domain that imports `internal/devtools`, a `pkg/`
   package that imports `internal/`, and a test that calls `time.Sleep`.
   It fails unless the findings are exactly `test/depguard/expected.txt`,
   and the blocking lint job runs it. `internal/app/depguard_test.go`
   (`TestUnitDepguardFixtures`): the seven shared rules exist, every allow
   entry in `.golangci.yml` ends in `$` or `/` and every deny entry is bare
   ([repo layout](repo-layout.md#depguard-rules)), and every domain
   directory under `internal/` has its graph rule and its entries in
   `constructors` and `shared-below-domains`, and in `core-not-adapters` for
   a hexagon.

**Exit criteria**
- `GOWORK=off go list ./...` shows no package under `internal/server`, and
  every package it lists sits where the [repo layout](repo-layout.md) places
  it.
- `make verify-generate` checks `internal/platform/gen/api` and
  `pkg/client/api`, and no file under `api/`, `internal/` or `pkg/` names
  `deploy.openapi.yaml`; the parity report is unchanged.
- `README.md`, reports 01 and 26, decisions 0001, 0004 and 0022, this plan
  and `docs/data/README.md` name `api/api.openapi.yaml`, `api/src/api`,
  `pkg/client/api`, `api/parity-baseline.deploy.json` and the `TestUnitAPI…`
  tests wherever they describe the code as it stands.
- depguard runs clean over the whole tree, and `make lint-fixtures` reports
  each fixture violation and nothing else.
- `make gate` passes at 95% in total and 90% per package.

## P1c: Test harness, SDK and parity tooling

Decisions: [0016](../research/decisions/0016-testing-and-acceptance.md), [0001](../research/decisions/0001-rest-first-spacelift-surface.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0022](../research/decisions/0022-api-errors-and-update-semantics.md).

**Depends on:** P1b.

The acceptance harness, the SDK it drives the API through and the parity
outcomes of decision 0016 exist before the first domain, so every later
operation is proved by the same rule: served, not `501`, and named by
passing success, denial and failure scenarios.

**Tasks**
1. Test names: rename every top-level test to `TestUnit...` or `TestAcc...`;
   `internal/devtools/docscheck/testnames_test.go` (`TestUnitRepositoryTestNames`)
   fails on any other name.
   `make test` selects `-run '^TestUnit'` across all packages and
   `make accept` selects `-run '^TestAcc'`, so store and domain suites beside
   the code run in the acceptance job.
2. `test/acceptance`: `TestAccFeatures` runs godog with `Strict: true` over
   `features/<area>/<topic>.feature`; the harness builds `cmd/infraweave`
   once with `-cover -covermode=atomic`, runs `infraweave all` (serve plus
   scheduler) as a subprocess per scenario on a free port with `GOCOVERDIR`
   set to `cover/accept`, starts `@postgres` (PostgreSQL 18),
   `@objectstore` (RustFS) and `@oidc` dependencies lazily through
   testcontainers-go, and writes logs to
   `test/acceptance/out/<scenario>/` on failure. `test/deps/images.go`
   pins every image by digest. `deps.Eventually` is the only wait.
   Feature: `selftest/harness.feature` (skip without Docker, failure with
   `INFRAWEAVE_ACCEPT_REQUIRE_DOCKER=1`, evidence on failure).
3. `internal/devtools/specref`: `specref parity` decides served, served with
   divergence (`x-infraweave-divergence`), superseded (report 26 section 7)
   and missing for each of the 731 Deploy and 50 Flows reference
   operations, failing on an unrecorded divergence or a served superseded
   operation; `--states` computes report 26's state per tag and per
   Terraform row from `cover/accept/cucumber.json` and the
   `@op:<operationId>`, `@case:` and `@provider:` tags; `--check` fails when
   a record claims more or less. `make verify-parity`. The P1 baseline
   file becomes the computed `missing` list. A reference name that decision
   0001's rename table renames is matched to its served name, so a renamed
   operation counts as served with divergence, never as missing. The
   operations of the `Organization` tag are infraweave-only, outside the
   parity surface.
4. `api/api_test.go`: `TestUnitFeaturePartitions` (every scenario tag
   maps to one CI partition), `TestUnitServedDeprecations`,
   `TestUnitSupersededEnums`, `TestUnitSupersededFields` and
   `TestUnitAPIProblemTypes`; the problem
   slug registry in `internal/platform/httpkit/problem` gains every slug of
   decision 0022 (`TestUnitProblemRegistry`). `TestUnitServedNames`, the
   rename-table test, fails when an operationId, schema, property, enum
   value, header, environment variable, policy input key or description of
   any served bundle contains "spacelift" in any case, and when a row of decision
   0001's rename table is served under its reference name rather than its
   infraweave name. Each later bundle (worker, registry, operator)
   joins the test in the phase that adds it. Records DV-114.
5. CI: split the acceptance job into the `core`, `runs` and
   `integrations` parallel job partitions, add `parity` and a scheduled `nightly`, and list
   every job it adds in the `Quality gate` job's `needs`.
6. `test/fixtures/captures/` layout with `TestUnitCaptureRedaction` and an
   empty `TestAccCaptures` replayer, ready for P28.
7. `pkg/sdk` over `pkg/client/api` ([0001](../research/decisions/0001-rest-first-spacelift-surface.md)): one client for every
   served document, `Idempotency-Key` on every `POST` and `PATCH` reused
   across its retries, retries on `429` and on `503` with `Retry-After`,
   iterators that follow `nextCursor`, and a typed error per problem slug of
   decision 0022. A ready token is used as is; the API key exchange lands in
   P3. Every acceptance step calls the API through it. Tests: unit tests
   against a chi test server, and a test that fails when the SDK's slugs
   differ from the problem registry.

**Exit criteria**
- `api/served.feature`, `api/reference_spec.feature` and `api/bundle.feature`
  run against the subprocess binary, and its coverage reaches the merged
  profile.
- `make verify-parity` reports the 72 scaffolded operations served and every
  other reference operation superseded or missing, and a deliberately
  removed operation fails it.
- No acceptance step calls `pkg/client` directly; `pkg/sdk` meets the
  per-package coverage bar.
- `TestUnitServedNames` passes on `api/api.openapi.yaml`, and a fixture
  bundle with a property named `spaceliftAwsAccountId` and a description
  that names Spacelift fails it.
- `make gate` passes at 95% in total and 90% per package; CI fails a run in
  which any scenario was skipped.

## P1d: Flows specification reference

Decisions: [0018](../research/decisions/0018-flows-runtime.md), [0001](../research/decisions/0001-rest-first-spacelift-surface.md); report [02](../research/reference/02-graphql-to-rest-mapping.md#flows-rpc-to-rest)'s Flows: RPC to REST.

**Depends on:** P1b, for the package moves and the `deploy` to `api` rename of
[#73](https://github.com/weaveplatform/infraweave/issues/73).

The Flows reference exists long before any Flows operation is served, so
the Flows families are scaffolded from it when P18c starts, and an upstream
change to `flowctl` or the Flows provider shows up in the weekly refresh
rather than in the middle of the Flows phases. It needs only `specref` and
the renamed served document, not the acceptance harness, so it runs beside
P1c.

**Tasks**
1. The product seam in `internal/devtools/specref`: one reference per
   Spacelift product, each with its own fetch, sources, build, entries in
   its own `sources.lock.yaml`, document title and report text. The Deploy
   reference, `api/reference/spacelift/`, regenerates byte for byte, and
   `specref scaffold` reads either product's tags, so
   `make verify-reference` and the golden files under
   `internal/devtools/specref/testdata/golden/` show no diff.
2. The Flows reference, `api/reference/spacelift-flows/`, beside
   `api/reference/spacelift/`
   ([02](../research/reference/02-graphql-to-rest-mapping.md#flows-rpc-to-rest)):
   `specref fetch` pins the `terraform-provider-flows` Go structs (read
   with `go/ast`) and `flowctl`'s `src/api.ts` (path literals and interface
   types) in `sources.lock.yaml`, and validates the 46 published templates
   and a live registry manifest against the overlay `schemas.yaml`
   (`FlowDefinition`, `RegistryManifest`, `AppVersions`); `specref
   inventory` writes the `@slflows/sdk` identifiers to the register
   `docs/data/flows-sdk-inventory.json`, which feeds no REST operation. The
   hand-written `rest-mapping.yaml` maps every RPC path by the verb rules
   and overrides, or excludes it with a reason, and `specref generate`
   writes `flows.openapi.yaml`, each operation marked `x-rpc`, a list of
   `{path, client}` with `client` `provider` or `flowctl`
   (`/cli/flows/export` and `/provider/flows/export_definition` share one
   operation), and `coverage.md`, failing on an unmapped or stale RPC path.
3. Parity: `TestUnitFlowsParity` compares the Flows reference with the
   served `api/api.openapi.yaml`. `api/parity-baseline.flows.json` accepts
   every Flows reference operation as missing, since none is served before
   P18c, which shrinks it; the five test-scenario operations stay accepted
   until PD-16 is decided. `make parity-baseline` rewrites both baselines.
4. Product-scoped capabilities: each record of
   [capabilities.json](../data/capabilities.json) gains `product` (`deploy`
   or `flows`), the `Flows `-prefixed tags join as `flows` records, and
   docscheck checks each reference's tags against its own product's records.
5. CI: `openapi-spec-update.yml` also moves the `terraform-provider-flows`
   commit, the `flowctl` version and `@slflows/sdk`; `make reference-fetch`,
   `make reference`, `make reference-inventory` and `make verify-reference`
   cover both products; and the `Quality gate` job lists `generated` in its
   `needs`, so drift in generated code blocks a merge.

**Exit criteria**
- `make verify-reference` regenerates the Deploy reference byte for byte.
- Every `/provider/...` and `/cli/...` RPC path of the pinned sources is
  mapped in `rest-mapping.yaml` or excluded with its reason.
- The 46 published templates validate against `schemas.yaml`.
- `TestUnitFlowsParity` passes against `api/parity-baseline.flows.json`.
- docscheck fails on a Flows reference tag with no `flows` record, and on a
  Deploy reference tag with no `deploy` record.
- `make gate` passes at 95% in total and 90% per package.

## P2: PostgreSQL, migrations and operability

Decisions: [0005](../research/decisions/0005-persistence-postgresql.md), [0017](../research/decisions/0017-observability-and-health.md), [0020](../research/decisions/0020-reference-deployments-and-packaging.md), [0003](../research/decisions/0003-api-conventions.md).

**Depends on:** P1c.

PostgreSQL becomes the only store, with the migration runner every domain
uses, and the binary gains the process modes, logs and health endpoints an operator
needs from its first database connection.

**Tasks**
1. `internal/platform/sql`: `pgxpool` from `database.url`, the optional
   `database.read_url`, statement and idle timeouts; `internal/platform/tx`
   with `tx.Do`, retries on `40001` and `40P01`, and the lock order.
   `internal/platform/sql/notify`: one `LISTEN` connection per replica with
   reconnect. `internal/kernel/ids.go`: decision 0005's ULIDs, monotonic
   within a millisecond, in `uuid` columns and as 26-character text on the
   wire, and slugs. Tests: `internal/platform/sql/sqltest` gives each case a
   database from the `iw_template` template; `TestAccTxRetry`,
   `TestAccNotifyReconnect`.
2. `database.iam_auth`
   ([0005](../research/decisions/0005-persistence-postgresql.md)): `aws`
   signs an RDS IAM token, `azure` takes an azidentity token for scope
   `https://ossrdbms-aad.database.windows.net/.default`, and `gcp` takes an
   Application Default Credentials token with the `sqlservice.login`
   scope. Each fetches a token for every new connection in pgx's
   `BeforeConnect` and uses it as the password; there is no Cloud SQL
   connector, and a URL without TLS fails startup. Tests:
   `TestUnitIAMAuth` with a fake credential source per provider, a token
   refreshed between two connections, and the TLS refusal.
3. `internal/platform/sql/migrate`: embedded streams of
   `NNNNN_snake_case.sql`, `schema_migrations` and `schema_state`, the
   advisory lock, `-- infraweave:no-transaction` and
   `-- infraweave:compatible-from`, refusal on checksum mismatch, a too-old
   binary or a skipped major. `internal/app/platform.go` opens the pool and
   migrates every stream in the
   [declared graph](repo-layout.md#declared-graph)'s construction order.
   `infraweave migrate up` and `infraweave migrate status`;
   `database.migrate: auto | check`. Tests: `TestUnitMigrationNames`,
   `TestAccMigrateConcurrent` (two replicas apply once),
   `TestAccMigrateRefusals`.
   `TestAccSchemaDependencies`
   ([0004](../research/decisions/0004-repository-architecture.md#verification))
   applies each stream in registration order to a fresh database and reads
   the `graph-<domain>` rules from `.golangci.yml`. It fails when a foreign
   key in `pg_constraint`, or a view's dependency in `pg_depend`, goes from
   one domain's relation to another's or from the platform to a domain, when
   the graph has a cycle, when a stream registers before the platform's, and
   when a domain's stream does not apply on the platform stream alone.
   Fixture streams and rules prove each failure.
4. Move decision 0003's stores to PostgreSQL in
   `internal/platform/httpkit/middleware`: `idempotency_keys` (body sealed
   from P2b; plaintext behind the store interface until then),
   `rate_limit_buckets` (`UNLOGGED`, one upsert per request) and
   `api_disabled_callers` with cache invalidation on `infraweave_invalidate`.
   `serve` requires `database.url` and keeps all three there. Tests: the store
   contracts against PostgreSQL, and `api/idempotency_replicas.feature`,
   `api/rate_limit_replicas.feature` and `api/disabled_callers.feature`
   against two `serve` replicas on one database.
5. `internal/platform/observe`: `log/slog` JSON to stdout with the standard
   fields, `log.level` re-read on `SIGHUP`, the redacting handler and
   rate-limited warnings; `httpkit/middleware`: `X-Request-Id` validation
   and echo, and the access log on the API listener; `/readyz` and
   `/startupz` beside P1's `/livez` on the admin listener, from a check
   registry each process mode adds to (P2's: the configuration and the
   schema at startup, PostgreSQL for readiness); decision 0017's shutdown
   order, with `server.shutdown.ready_delay`. `infraweave scheduler` serves
   only the admin listener and `infraweave all` both, with no consumers
   yet; the acceptance harness runs `infraweave all`. Tests:
   `TestUnitRedactHandler`, `TestUnitRequestID`, `TestUnitServerListeners`,
   the registry with fake checks, the `SIGHUP` reload, and
   `platform/observability_health.feature` (readiness fails while the scenario's own
   PostgreSQL container is paused and recovers when it resumes; the
   shutdown sequence with a request in flight; the log fields; the
   `scheduler` listeners). Records DV-009 and DV-062.
6. CI: `postgres-next` runs the `sqltest` suites, `queuetest` once P2c lands and
   the `core` parallel job partition on the next PostgreSQL major, its beta or release
   candidate, without blocking ([0016](../research/decisions/0016-testing-and-acceptance.md)).
7. Problem bodies carry `instance` as `urn:infraweave:request:<id>`
   ([0022](../research/decisions/0022-api-errors-and-update-semantics.md)),
   read from the response's `X-Request-Id`, and so do the spec's problem
   examples. `sql.Unavailable` marks a connection failure, a dropped or
   timed-out connection and a shutting-down server (`57P01`–`57P03`, class
   `08`) with `kernel.ErrUnavailable`, which the problem writer answers with
   `503 service-unavailable` and `Retry-After: 2`; any other failure stays
   `500`. Tests: the classifier against pgconn errors and SQLSTATEs, the
   writer's `instance`, and `platform/observability_health.feature` (a `POST` answers
   `503` while the scenario's PostgreSQL is stopped and succeeds once it
   starts; `pkg/sdk`'s `DefaultRetry` rides out the outage).

**Exit criteria**
- Store suites run on PostgreSQL 18, the floor, in the `core` parallel job partition, and
  `postgres-next` reports them on the next major.
- A second `serve` replica shares idempotency and rate-limit state; a
  replay through either replica returns the stored response.
- `infraweave all` refuses to start on a database migrated by a newer
  incompatible binary and says why.
- `make gate` passes at 95% in total and 90% per package.

## P2b: Object storage and secrets at rest

Decisions: [0005](../research/decisions/0005-persistence-postgresql.md), [0013](../research/decisions/0013-secrets-at-rest.md), [0011](../research/decisions/0011-persistent-work-queue.md), [0016](../research/decisions/0016-testing-and-acceptance.md).

**Depends on:** P2, P2c.

Object storage and envelope encryption are platform services every later
domain writes through: state, logs, artifacts, archives and every sealed
column. The FIPS 140-3 job and the object store emulators join CI with
them, so no later phase can add an algorithm or a driver call that the
checks have not seen.

**Tasks**
1. `internal/platform/objectstore`: the `Store` port (`Put`, `Get`, `Head`,
   `Delete`, `SignURL`) with the `s3`, `gcs`, `azureblob` and `fs` drivers,
   the logical stores and prefixes of decision 0005, `GET` and `PUT
   /blobs/{token}` for `fs`. `blob_objects` with `pending`, `live` and
   `deleting`, the `blob.delete` job and the `blob.expire` periodic task on
   P2c's queue and ticker. Tests:
   `internal/platform/objectstore/objectstoretest`, run as `TestAcc` suites
   for `s3` on RustFS, `gcs` on fake-gcs-server and `azureblob` on Azurite,
   and as a `TestUnit` suite for `fs`. Records DV-010 and DV-011.
2. `internal/platform/seal`, which holds the formats and no keys: the
   column format, the object stream (`IWSB`, 64 KiB segments) and the
   pool envelope, each with a known-answer vector. `internal/platform/crypt`,
   which holds the keys: the keyring in `encryption_keys` with `active`,
   `retiring` and `retired` keys, loaded before any listener binds; `Seal`,
   `Open` and `DeriveKey`; `crypt.Value` that renders `[redacted]`;
   `SealObject` and `OpenObject` under per-object content keys;
   `crypt.Registry` of sealed columns. `internal/platform/crypt/kek`: the
   `Provider` interface and the `local` provider, which `serve`, `scheduler`
   and `all` require through `secrets.kek.provider`. Tests: round trips,
   wrong key and AAD, truncated and reordered segments, a 1 GiB stream in
   bounded memory, replicas racing to create the first key, a wrong KEK,
   `TestAccSealedColumnRegistry`.
3. `internal/platform/crypt/kek`: the `awskms`, `gcpkms`, `azurekv` and
   `vault` providers. Tests: `vault` and `awskms` (moto) as `TestAcc`
   suites, recorded fixtures for the other two.
4. `cmd/infraweave` `secrets generate-kek`, `secrets rewrap` and
   `secrets rotate`, which enqueues `secrets.reseal` on the `maintenance`
   queue; the daily `secrets.rotate` periodic task under
   `secrets.rotation_interval`; replicas reload the keyring on
   `infraweave_invalidate`; the idempotency store seals `body_sealed`.
   Feature: `platform/secrets_key_rotation.feature` (`@vault`: rotate with two
   replicas, rewrap from `local` to Vault). Records DV-048 to DV-050.
5. CI ([0016](../research/decisions/0016-testing-and-acceptance.md)): the required `fips-only` job runs `make test` and every
   acceptance partition with the binary built with `GOFIPS140=certified`
   and every process run with `GODEBUG=fips140=only`, outside the merged
   coverage; the scheduled `objectstore-cloud` job runs `objectstoretest`
   against Amazon S3, Google Cloud Storage and Azure Blob Storage through
   OIDC federation, in buckets with a one-day lifecycle rule, and opens or
   updates an issue when it fails.

**Exit criteria**
- `objectstoretest` passes on RustFS, fake-gcs-server, Azurite and `fs`; a
  pending object older than 24 hours disappears with its row.
- `fips-only` passes and is in the `needs` of the `Quality gate` job; a test
  that calls MD5 or SHA-1 fails it.
- A sealed value copied to another row fails to open; a rotation leaves every
  value readable and deletes the old key.
- `make gate` passes at 95% in total and 90% per package.

## P2c: Work queue, cron, outbox and the event model

Decisions: [0011](../research/decisions/0011-persistent-work-queue.md), [0015](../research/decisions/0015-events-notifications-webhooks-audit.md), [0005](../research/decisions/0005-persistence-postgresql.md).

**Depends on:** P2.

Background work, periodic tasks and the transactional outbox run on
PostgreSQL in the `scheduler` process mode, so that storage, identity and every later
domain can enqueue work in the transaction that asks for it. The event
envelope that Deploy and Flows share is fixed here, with the outbox that
writes it.

**Tasks**
1. `internal/platform/queue`: the `jobs` table and indexes, `EnqueueTx` and
   `Enqueue` with `pg_notify('infraweave_jobs', ...)`, `Coalesce` and `Ignore`
   duplicates, ordering keys, leases with `generation` fencing,
   `CompleteTx`, `Snooze`, `Permanent`, backoff with full jitter, the
   `dead` state, pruning; the seven logical queues with per-replica worker
   counts. Tests: `internal/platform/queue/queuetest` (`TestAccQueue...`
   for every case decision 0011 lists).
2. `internal/platform/cron`: the five-field grammar, time zones, next-fire
   computation and the ticker that claims due rows of `periodic_tasks` with
   `FOR UPDATE SKIP LOCKED`. Tests: table tests across daylight-saving
   changes in `Europe/London`, `America/New_York` and
   `Australia/Lord_Howe`; `FuzzParse`.
3. `internal/platform/outbox`: decision 0015's envelope (`id`, `kind`, `account`, subject, `occurred_at`,
   `document`) and the kind registry, each kind with a JSON Schema
   (`TestUnitEventSchemas`), which Flows events use unchanged from P18c;
   `outbox.Append` writes an `events` row and an `events.fanout` job in the
   caller's transaction, and the fan-out gives the event its position and
   notifies `infraweave_events`;
   `Subscribe(kind, consumer, handler)`;
   `internal/platform/audit` records `audit_trail_entries` in the caller's
   transaction (the audit API lands in P18b).
4. Periodic tasks: `queue.prune` and `idempotency.purge`. The
   `scheduler` process mode starts queue workers and the ticker. The
   queue's list, retry and discard of dead jobs, which the operator API
   serves from P3b. Records DV-037 to DV-040.
5. `messageQueueStats` (Infrastructure tag) reads the queue's depth by
   logical queue.

**Exit criteria**
- `platform/queue_periodic_tasks.feature`: two `infraweave all` instances never run
  one task twice; a job that exhausts its attempts is `dead` with its last
  error.
- An enqueue rolled back with its transaction leaves no job, and a killed
  handler's job is retried by the other instance within one lease.
- `make gate` passes at 95% in total and 90% per package.

## P3: Identity and tokens

Decisions: [0006](../research/decisions/0006-authentication-and-tokens.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0022](../research/decisions/0022-api-errors-and-update-semantics.md), [0013](../research/decisions/0013-secrets-at-rest.md).

**Depends on:** P2b, P2c.

Every API request carries a principal: API keys exchange for tokens, sessions
can be listed and revoked, the operator creates organizations with their
first account through the operator API, and each organization's
break-glass admin, whose credential only the operator sets, can log in
before any identity provider exists. The `access` domain is created with
the tenancy model: root, the organizations it holds, their accounts, their
members and the members each account admits.

**Tasks**
1. `internal/access` skeleton (`api/`, `assembly/`, `internal/core`,
   `internal/adapters/{http,pg}`) with its migration stream:
   `organizations` (an immutable slug and a display name), `accounts` (its
   organization, an immutable slug and a display name), `members` and
   `member_identities` (one row per identity provider identity of a
   member), `account_users` (the members an account admits, one row per
   account and member of its organization), `api_keys` (each belonging to
   one account), `sessions`, `signing_keys` and
   `organization_break_glass`. `root` has no row: it is the installation's top node,
   which only operator principals reach. `internal/kernel`
   `organization.go`, `account.go` and `principal.go`, whose principal names
   its organization, its account and, for a person, its member.
2. `internal/access/internal/core/token`: JWTs with go-jose, the
   `api-token` ES256 key, `next`, `active`, `retiring` and `retired`
   states and the daily `authn.keys.rotate` task.
   `internal/platform/crypt/signer` signs with a local key or a KMS
   signing key from the providers of `crypt/kek`
   ([0006](../research/decisions/0006-authentication-and-tokens.md)).
   The issuer defaults to `server.public_url`, which `serve` and `all`
   require ([0020](../research/decisions/0020-reference-deployments-and-packaging.md)).
   Tests: `TestUnitTokenClaims`, `TestUnitKeyRotation` in virtual time.
3. `internal/access/internal/core/apikey`: `iwk_` secrets hashed with
   SHA-256, `POST /auth/token` exchange (`apiKeyUser`), reset, disable,
   delete, `last_used_at`; OIDC API keys verified against the issuer's JWKS
   with the allowlist. `pkg/sdk` gains the exchange and exchanges again
   before `validUntil`. Operations: `apiKeys`, `apiKeyCreate`, `apiKey`,
   `apiKeyUpdate`, `apiKeyDelete`, `apiKeyReset`,
   `apiKeyEnableNonAdminManagers` (the reference's
   `apiKeyEnableNonRootManagers`, at `/account/api-key-non-admin-managers`),
   `apiKeyUser`. An API key belongs to one account, and its token works
   there only. `ApiKeyInput` has no
   `admin` field: a body that sets it answers `400 invalid-request`
   ([0006](../research/decisions/0006-authentication-and-tokens.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md)); the key's `admin` reads whether it holds a
   `space-admin` binding on the account's top space, which P4 seeds the
   `role_bindings` table for and reads, and P4b's API key bindings
   write. Feature: `auth/api_keys.feature` (`@postgres`,
   `@oidc`). Records DV-013 and DV-014.
4. `internal/access/internal/core/session` and the chi
   `authn.Middleware`: session rows, the `__Host-infraweave_session` cookie
   with the `Origin` rule, the 60-second cache cleared by
   `infraweave_invalidate`, forced revocation, `authn.sessions.expire`;
   break-glass login at `/admin-login/{organization}`, an
   organization-admin session with no account and no seat that reaches
   only the `Organization` and `SSO` tags, its credential in
   `organization_break_glass` set through task 8's operator API; CLI
   loopback tokens. A session or token works in one account at a time:
   entering another account of the member's organization issues a session
   bound to that account when `account_users` admits the member, which
   P4b's bindings and P13b's login policies extend. Operations:
   `sessions`, `sessionDelete`, `sessionDeleteAll`, `logout`,
   `cliConfirmationToken`, `viewer`. Feature: `auth/sessions.feature`.
5. Account reads: `id`, `name`, `type` and the vendor-bound
   `defaultPrivateWorkerPoolRunnerImage` placeholder. The rate-limit and
   idempotency caller becomes `<kind>:<actor ID>`; `401` with
   `WWW-Authenticate: Bearer` on every authenticated route.
6. Remove the "auth not enforced" note from `README.md`; `bearerAuth` is now
   enforced by the middleware on every route except health, discovery and
   login callbacks.
7. The [domain wiring](#adding-a-domain) of `access`, a
   hexagon, so it also takes a `core-not-adapters` entry; it is the first
   domain in `domains.go` and the migration order. Its `features` edge lands with
   P3b and its access-owned `accessapi.LoginEvaluator` back edge with P13b
   ([declared graph](repo-layout.md#declared-graph)).
8. The operator API ([0021](../research/decisions/0021-capability-scope-and-supersession.md)):
   `api/src/operator/` bundled to `api/operator.openapi.yaml` under
   `/operator/v1`, generated into `internal/platform/gen/operator` and
   `pkg/client/operator`, outside the parity surface, with `access`'
   operations: create an organization with its first account (which
   starts unclaimed) and optionally its break-glass credential; list,
   read and delete organizations; set, replace and remove an
   organization's break-glass credential. Operator principals from
   `auth.operator.keys` exchange at `POST /auth/token` for a token only
   `/operator/v1` accepts ([0006](../research/decisions/0006-authentication-and-tokens.md)), and any other credential answers `401`
   there. `infraweave auth hash-password` reads a password on standard
   input and prints its PBKDF2-HMAC-SHA256 hash; a hash below 600,000
   iterations answers `422 validation-failed`. Feature:
   `platform/operator_organizations.feature`.

**Exit criteria**
- Every operation listed above is served and passes its success and failure
  scenarios; the parity report shows them served. Their `403` denial
  scenarios need P4's authorizer, so P4's exit holds them to decision 0016's
  evidence rule.
- A revoked session stops working on a second replica within a second.
- A key or session of one account reads nothing of another account, in the
  same organization or in another.
- On an empty installation, an operator key creates an organization with
  its first account and sets its break-glass credential, and the
  break-glass admin signs in and reaches no account route.
- Captures C22 and C119 replay through `TestAccCaptures` once recorded;
  until then the scenarios assert decision 0006's choices.
- `make gate` passes at 95% in total and 90% per package.

## P3b: Organizations, members, account settings and the feature catalogue

Decisions: [0006](../research/decisions/0006-authentication-and-tokens.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0022](../research/decisions/0022-api-errors-and-update-semantics.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0001](../research/decisions/0001-rest-first-spacelift-surface.md), [0019](../research/decisions/0019-ai-provider-boundary.md).

**Depends on:** P3.

The organization level and its served `Organization` tag; members,
managed users, groups, personal keys and the account-wide settings that
have no other owner; decision 0021's feature catalogue, with entitlement
and pooled limits per organization, the seeded tiers, the billing switch,
the `features` operations of the operator API and the answers for the
commercial operations; and
decision 0006's OAuth authorization server, which `/flows/mcp` and `/mcp`
use.

**Tasks**
1. Members, managed users and groups in
   `internal/access/internal/core/{member,user,group}`. A managed user is a
   member of the organization as one account sees it: inviting adds the
   person to the organization if it is not yet a member and admits it to
   the account, and a role in one account grants nothing in another.
   Operations: `managedUsers`, `managedUser`, `managedUserInviteV2`,
   `managedUserUpdate`, `managedUserDelete`, `managedUserResendInvite`,
   `managedUserRequestInvite`, `managedUserRequestRoleChange`,
   `managedUserPersonalApiKeys`, `managedUserGroups`,
   `managedUserGroupCreateV2`, `managedUserGroup`,
   `managedUserGroupUpdateV2`, `managedUserGroupDelete`,
   `managedUserGroupManagedUsers`, `availableUserGroups`. Invitations are
   recorded without e-mail delivery (capture C251). Feature:
   `organization/managed_users.feature`.
2. Personal API keys: `personalApiKeys`, `personalApiKeyCreate`,
   `personalApiKeysCount`, `personalApiKeyDisable`, with
   `DEPROVISIONED` on owner removal. Feature: `auth/personal_keys.feature`.
3. Account settings without another owner: `personalApiKeysEnabled`,
   `accountSetPersonalApiKeysEnabled`,
   `accountRequestPersonalApiKeysEnabling`, `apiKeysManageableByNonHumans`,
   `accountToggleAPIKeyManagementFromNonHumans`,
   `apiKeysManagedByNonAdmins` (the reference's
   `apiKeysManagedByNonRootAdmins`), `securityEmail`,
   `accountUpdateSecurityEmail`, `oauthRedirectAllowedHosts`,
   `accountSetOAuthRedirectAllowlist`, `awarenessSourceSurvey`,
   `accountUpdateAwarenessSourceSurvey`, `markedForDeletion`,
   `accountToggleDeletionMark`, `accountCanBeDeleted`,
   `accountCanBeDeletedAt`, `accountConfirmDelete`. API keys and runs
   manage API keys only once a member allows it, which is off by default
   and which no key or run may change. An account is deleted only once
   marked, at once and never as its organization's last; the deletion
   revokes its sessions, removes its rows and records an organization
   trail entry, leaving the platform's trails, events and jobs as an
   organization delete does. Feature: `organization/account_settings.feature`.
4. `internal/features` ([0021](../research/decisions/0021-capability-scope-and-supersession.md)): `catalogue.gen.go`, which `make generate`
   writes from [docs/data/features.json](../data/features.json), the
   catalogue's one source, with the `BillingTierFeature` values each feature
   covers from the `tier-feature:` records of
   [capabilities.json](../data/capabilities.json): every capability, option
   and limit, its requirements, those values and its seeded tiers, and
   `make verify-generate` fails when the file is stale; the four seeded
   tiers and their limits, installed once; `x-infraweave-feature` on every operation of every
   served document and on each gated schema property. The chi middleware
   after authentication answers `403 feature-disabled` and, with billing
   on, `403 feature-not-in-tier`; input validation checks options.
   Entitlement belongs to the organization: its tier plus its grants,
   which every account inherits, with snapshots rebuilt on
   `organization_entitlements.entitlement_version` through `infraweave_invalidate`; the
   dequeue check completes a job of a feature outside the entitlement as
   skipped, counted in `infraweave.features.skipped`. Limits are pooled: a
   limit counts its thing across every account of the organization, an
   organization admin may set an account limit below the pool for any
   account, and creating the thing beyond either answers
   `403 limit-reached`, whose `scope` member names the organization or the
   account. `seats` counts an active member once however many accounts
   admit it, and API keys as Spacelift counts them: a key that is not
   personal holds a seat while used in the last 30 days, and its first use
   in the window, the token exchange, is checked against the limit. Strict
   `features.disabled`. Tests: `TestUnitFeatureCatalogue`,
   `TestUnitEntitlement`, `TestUnitPooledLimits`,
   `TestUnitFeaturesConfig`. Records DV-018 and DV-101.
5. The `Organization` tag in `api/src/api/paths-organization.yaml`:
   infraweave-only operations, outside the parity surface, gated by the
   `organization` capability and reached by organization admins (members
   that hold an organization role) and organization keys. They cover the
   organization's display name (its slug is immutable), its accounts
   (create with an immutable slug, list, remove), its members and their
   organization roles, account limits, and usage of every pooled limit
   across its accounts. No operation of the tag reads an account's stacks,
   runs, state or secrets. Organization keys exchange at `POST /auth/token`
   for a token that only the `Organization` tag accepts, and an account
   credential answers `401` there. Features:
   `organization/accounts.feature`, `organization/limits.feature`. Records
   DV-109.
6. The operator API's `features` operations, in the document P3 task 8
   creates, for the installation-level actions `access` does not serve:
   tiers, the billing switch, organization tiers, grants, the queue's dead
   jobs and `POST /operator/v1/secrets/rotate`, which rotates the data key
   as `infraweave secrets rotate` does (decision
   [0013](../research/decisions/0013-secrets-at-rest.md)). Creating an
   organization, which P3 serves, gains its `organization_entitlements`
   row with the default tier, which the billing switch names, in the same
   transaction through
   `featuresapi`, and organizations created before it get theirs from a
   migration. The first account starts unclaimed until an organization
   admin claims it (`accounts.claimed_at`, a second claim answers `409`,
   decision [0007](../research/decisions/0007-authorization-spaces-and-roles.md)).
   `cmd/infraweavectl` starts, its command tree in `internal/ctl` over
   `pkg/sdk` only, with `profile`, `whoami`, `version`, `api` and the
   `operator` group (`tier`, `organization`, `grant`, `billing`). Features:
   `tiers/tiers.feature`, `platform/queue_dead_letters.feature`,
   `cli/operator.feature`.
7. Billing reads per decision 0021's vendor-bound table: `tier` as a tier
   object, `tierFeatures` as the entitlement in infraweave feature names,
   `seats`, `billedExternally`, `billingSubscription`, `onTrialUntil`,
   `availableBillingAddons`, `availableSelfServicePlans`, and the five
   subscription mutations answering `installation-unsupported`;
   `evaluateFeatureFlags` answers an empty set. Features
   `tiers/features.feature`, `tiers/billing.feature`. Records DV-079
   and DV-080.
8. The OAuth authorization server of decision 0006 in
   `internal/access/internal/core/oauth`, for MCP clients of `/mcp` and
   `/flows/mcp`: RFC 8414 metadata, RFC 7591 dynamic client registration,
   and the authorization and token endpoints; PKCE with `S256` only; the
   consent step as an API operation that the console's consent page calls
   on the console session (the page lands in P24c); access tokens of about
   an hour with rotating refresh tokens; the `mcp:read` and `mcp:write`
   scopes, which never reach beyond the member's own permissions; redirect
   URIs limited to loopback and the hosts of `oauthRedirectAllowedHosts`,
   which account admins maintain. Tests: `TestUnitPKCE`,
   `TestUnitRefreshRotation`, `TestUnitRedirectURIs`. Feature:
   `auth/oauth_server.feature`. Records DV-113.
9. The [domain wiring](#adding-a-domain) of `features`,
   which imports no domain and goes first in `domains.go` and the
   migration order, ahead of `access`; its tables carry organization and
   account IDs as plain columns. `access`' edge to `features` lands
   here: `access` checks its features and limits through `featuresapi`
   ([declared graph](repo-layout.md#declared-graph)).

**Exit criteria**
- The operations of tasks 1 to 8 are served and pass their success and
  failure scenarios. P4b's exit holds them to decision 0016's evidence rule
  once the authorizer and bindings exist: Managed Users less its role-binding
  reads (P4b) and group integrations (P18), Personal API Keys, Billing less
  `usage` (P18b), Feature Flags and the `Organization` tag.
- An operator creates an organization with its first account; an
  organization admin creates a second account, sees the usage of both and
  reads no stack, run, state or secret of either; a member of one account
  sees nothing of the other.
- With billing off, `tier` answers the Enterprise tier object and
  `tierFeatures` every feature; `ai-integrations` in `features.disabled`
  answers `403 feature-disabled` on a gated route only; an unknown name,
  `billing` or a Spacelift spelling such as `SCANS` fails startup.
- With billing on, a member admitted to two accounts takes one seat of the
  organization's `seats`; a seat beyond the pool, or beyond an account
  limit while the pool has room, answers `403 limit-reached`; a tier change
  applies without a restart; and an account credential on the operator API
  or the `Organization` tag answers `401`. Each later phase adds the
  `feature-not-in-tier` scenario of the capabilities it serves to
  `tiers/tiers.feature`.
- An MCP client registers, completes the authorization code flow with PKCE
  `S256` and refreshes once; `plain` PKCE, a reused refresh token and a
  redirect URI outside loopback and the allowlist are refused.
- Captures C118, C123, C124 and C125 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P3c: Feature previews

Decisions: [0021](../research/decisions/0021-capability-scope-and-supersession.md#feature-previews), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0006](../research/decisions/0006-authentication-and-tokens.md), [0003](../research/decisions/0003-api-conventions.md), [0022](../research/decisions/0022-api-errors-and-update-semantics.md), [0004](../research/decisions/0004-repository-architecture.md), [0001](../research/decisions/0001-rest-first-spacelift-surface.md), [0016](../research/decisions/0016-testing-and-acceptance.md).

**Depends on:** P3b, P4.

Feature previews over infraweave's own catalogue: a `preview` member on a
catalogue record, an account's opt-in that its account admins set, a
member's personal opt-out, of every preview or of one, that changes only
that member's view, and a gate in the feature lookup that keeps a preview
from every account that has not opted in. The four operations of the
Account Settings tag are served, and the settings are stored, while no
catalogue record carries the marker.

**Tasks**
1. The marker: an optional `preview` member in
   [features.schema.json](../data/schema/features.schema.json) with `name`,
   `description`, `docsUrl` (`https` only) and an optional `imageUrl`,
   allowed on a capability or an option only; `tools/dataview` compiles it
   into `catalogue.gen.go`, `internal/features` exposes it on `Feature` and
   lists the previews in catalogue order, and [tiers.md](tiers.md) marks a
   preview. `TestUnitFeatureCatalogue` refuses a marker on a limit or the
   switch, or one missing a required member; the generator's tests cover a
   marked record, since the register has none yet.
2. The settings and the gate in `internal/features`:
   `account_feature_previews(account_id, enabled, updated_at)` and
   `member_feature_preview_opt_outs(account_id, member_id, updated_at)` in
   the `features` stream's initial migration; `featuresapi` methods that read and set both settings and
   remove a member's row, which `access` calls in the transaction that
   removes the member from the account; the account's rows deleted by the
   `features` purge of `account.deleted`; a write of the account's setting
   notifying `infraweave_invalidate`, so every replica's lookup applies it
   at the next request. `Allow`, the option check and the dequeue check
   take the account and refuse a preview in an account that has not opted
   in with `403 preview-not-enabled`, after `feature-disabled` and
   `feature-not-in-tier`, whether billing is on or off; a skipped job of a
   preview counts in `infraweave.features.skipped`. The slug joins the
   problem register and `internal/platform/httpkit/problem`. Tests:
   `TestUnitPreviewGate` over a test catalogue, `TestAccPreviewSettings`
   on PostgreSQL across two replicas.
3. The operations in `api/src/api/paths-account-settings.yaml`, gated by
   `account-settings` and answered from `features`' HTTP server:
   `featurePreview` (`GET /feature-preview`, `AUTHENTICATED` on `account`),
   `accountSetFeaturePreviewsEnabled`
   (`POST /account/set-feature-previews-enabled`, `ACCOUNT_ADMIN` on
   `account`, with an idempotency key) and
   `featurePreviewSetPersonalEnabled` (`PUT /feature-preview/personal`,
   `AUTHENTICATED` on `account`). Each answers the `FeaturePreview` object:
   every preview `features.disabled` leaves, with `key`, `name`,
   `description`, `docsUrl`, `imageUrl` and `active`; `account` (the
   reference's `organization`, RN-47) with `enabled` and `canManage`;
   `personal` for a principal that names a member; and `visible`. A
   principal that names no member gets `403 forbidden` from the personal
   write. Served descriptions say infraweave, the operations leave
   `api/parity-baseline.deploy.json`, and each carries its
   `x-infraweave-divergence`. Feature:
   `organization/feature_previews.feature`. Records DV-137.
   `featurePreviewSetPersonalFeatureEnabled`
   (`PUT /feature-preview/personal/{key}`, `AUTHENTICATED` on `account`)
   sets the member's setting for one preview, stored in
   `member_preview_feature_opt_outs(account_id, member_id, feature,
   updated_at)` apart from the setting for every preview and removed with
   the member or the account; each listed preview carries it as
   `personalEnabled`, and `active` takes it into account. A principal that
   names no member answers `403 forbidden`, and a key the catalogue does not
   mark in preview `404 not-found`.
4. `infraweavectl preview` over `pkg/sdk`: `show`, `account enable` and
   `account disable`, `personal enable [key]` and `personal disable [key]`,
   each printing the answer; and the command tree hiding a command that a
   preview gates while `featurePreview` reports it inactive for the
   caller. Feature: `cli/feature_previews.feature`.

**Exit criteria**
- The operations meet decision 0016's evidence rule: each has a
  `@case:success`, a `@case:denial` and a `@case:failure` scenario. With no
  preview in the catalogue, every key of
  `featurePreviewSetPersonalFeatureEnabled` answers `404`, so its success
  and its round-trip across replicas are shown on PostgreSQL over a test
  catalogue (`TestAccPreviewFeatureSetting`) until the first real preview
  adds its own scenario.
- With no preview in the catalogue, `featurePreview` answers an empty
  list and `visible: false`, and the account's opt-in and the member's
  opt-out of every preview round-trip across replicas.
- `TestUnitPreviewGate` shows a preview refused with `preview-not-enabled`
  to an account that has not opted in, with billing off and on, and a
  member's opt-out refusing nothing.
- `make gate` passes at 95% in total and 90% per package.

## P4: Spaces and authorization

Decisions: [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0022](../research/decisions/0022-api-errors-and-update-semantics.md), [0005](../research/decisions/0005-persistence-postgresql.md).

**Depends on:** P3.

Spaces and the evaluator decide every route from here on: deny by default,
`404` for what the caller cannot read, `403` for what it can read but not do.

**Tasks**
1. `internal/access/internal/core/space`: `spaces`, the closure table,
   each account's top space, seeded with the account and addressed by its
   immutable slug, and the `legacy` space beneath it; slug rules; moves
   refused when a stack would lose a reachable entity. Nothing sits above an
   account's top space, so no grant reaches from one account into another,
   and no served space is named `root`. The account admin is `space-admin`
   on the account's top space. Operations: `spaces`, `space`,
   `spaceCreate`, `spaceUpdate`, `spaceDelete`, `searchSpaces`,
   `searchSpacesSuggestions`, `allowNonAdminSpaceCreation` and
   `accountToggleAllowNonAdminSpaceCreation` (the reference's
   `allowNonRootAdminSpaceCreation` and
   `accountToggleAllowNonRootAdminSpaceCreation`). Feature:
   `authz/spaces.feature`. Records DV-111.
2. The action catalogue: `specref` generates
   `internal/access/api/actions.gen.go` from the 150-value `Action` enum and
   `internal/access/api/actions.yaml` gives each its subject, fallback and
   flags; `make verify-reference` fails on a mismatch. The `roles`,
   `role_actions` and `role_bindings` tables, with the five system roles
   seeded per account. Claiming an account (P3b's organization admin) and
   creating one write the `space-admin` binding on its top space as a row of
   `role_bindings`, in the same transaction. An API key's `admin` reads
   whether it holds `space-admin` on the account's top space (DV-013).
3. `internal/access/internal/core/authz`: `Authorize` and `Reachable` over
   resident, propagated and inherited grants, the stack self-read, the
   in-run restriction; per-account snapshots rebuilt on `authz:<account>`.
   Tests: table tests from report 14's worked cases;
   `TestUnitClosureProperty`.
4. Enforcement point: `x-infraweave-action` and `x-infraweave-subject` on
   every operation of `api/api.openapi.yaml`, the scaffolder writing them
   from the catalogue, the generated route table and `authz.Require`
   middleware. `api/api_test.go` fails on an operation without both.
   Every resource the API returns carries `allowedActions`, computed by the
   evaluator that enforces them ([0023](../research/decisions/0023-console.md)). Records DV-108.
   The `User` view's `admin` and `actions` join its composition in the
   HTTP adapter as the evaluator's answers, beside the `apikey` service's
   `apiKeys`, `ownedApiKeys` and `canCreatePersonalApiKey` (decision
   0007's grant views).
5. Every list and search filters with `Reachable` as
   `space_id = ANY($n)`.
6. Generic search: `internal/kernel/search` predicate types and
   `internal/platform/sql/search`, which compiles `SearchInput` predicates,
   ordering and cursors to SQL under `Reachable`. Its first users are
   `searchSpaces` and `searchSpacesSuggestions`; `role_actions` data source
   support through `GET` of the catalogue.

**Exit criteria**
- The Spaces operations listed above, and P3's operations with their `403`
  denial scenarios, meet decision 0016's evidence rule; report 26 shows
  Viewer `implemented` and API Keys, Auth and Sessions and Security Keys
  `partial`.
- A route without a route-table entry answers `403`; a hidden space and a
  missing one both answer `404 not found` (`api/errors.feature`).
- A `space-admin` binding on one account's top space grants nothing in
  another account of the same organization.
- Captures C115, C126 and C127 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P4b: Roles and role bindings

Decisions: [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0006](../research/decisions/0006-authentication-and-tokens.md).

**Depends on:** P4, P3b, P5.

Custom roles and every binding kind, with the grant views that explain why a
caller can do something.

**Tasks**
1. `internal/access/internal/core/role`: `roles`, `role`, `roleCreate`,
   `roleUpdate`, `roleDelete`; disabled and deprecated actions refused with
   `422`. Feature: `authz/roles.feature`.
2. `internal/access/internal/core/binding`: user, group, API key and stack
   bindings, single and batch: `userRoleBinding*` (5),
   `userGroupRoleBinding*` (5), `apiKeyRoleBinding*` (5),
   `stackRoleBinding*` (5), `apiKeyApiKeyRoleBindings`,
   `managedUserUserRoleBindings`, `managedUserGroupUserRoleBindings`,
   `stackRoleBindings`, over P4's `role_bindings` table, which already
   holds the `space-admin` binding claiming or creating an account writes.
   Legacy `SpaceAccessRule` inputs stored as bindings
   with `origin = access_rule`. `stacks` imports
   `access` in the [declared graph](repo-layout.md#declared-graph), so a
   stack binding holds the stack's ID as a plain column, `stacks`
   removes a deleted stack's bindings through `accessapi`, and the stack
   binding operations and `stacksWithAccessToSpace`, which name stacks,
   are `stacks`' over `accessapi`. Feature: `authz/bindings.feature`.
3. Grant views with the explaining evaluator: `usersWithAccessToSpace`,
   `userGroupsWithAccessToSpace`, `apiKeysWithAccessToSpace`,
   `apiKeySessionsWithAccessToSpace`, `userSessionsWithAccessToSpace`,
   `stacksWithAccessToSpace` and their suggestion operations.
4. Binding and role changes apply to live sessions at once (decision 0007's
   snapshot invalidation). Records DV-019 to DV-023.

**Exit criteria**
- Roles, the binding and grant-view operations of Spaces, API Keys and
  `stackRoleBindings`, and P3b's operations with their `403` denial
  scenarios, meet decision 0016's evidence rule.
- Captures C116, C117 and C128 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P5: Stacks

Decisions: [0022](../research/decisions/0022-api-errors-and-update-semantics.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0005](../research/decisions/0005-persistence-postgresql.md), [0004](../research/decisions/0004-repository-architecture.md).

**Depends on:** P4.

Stacks are created, configured, locked and searched on PostgreSQL, with the
update semantics, input strictness and search every later family reuses.

**Tasks**
1. `internal/stacks` (flat domain) with its migration stream (`stacks`,
   `stack_hooks`, labels); `api/` with `Stacks.Get`, `ByRepository`,
   `LockForRun`, `Settings` and `StackChanged`. Operations: `stacks`,
   `stack`, `stackCreate`, `stackUpdate`, `stackDelete`, `stackReslug`,
   `stackDisable`, `stackEnable`, `stackLock`, `stackUnlock`, `starSet`.
   Feature: `stacks/crud.feature`.
2. `internal/iac` with `terraform` and `opentofu` settings validation
   (`iac.ValidateSettings`), so vendor configuration is checked at write
   time; `iactest` contract suite. Each vendor is an option on its
   `vendorConfig` member (`vendor-terraform`, `vendor-opentofu`).
3. Update semantics in `internal/platform/httpkit/strict`: `PATCH` with
   `application/merge-patch+json` through the `PUT` path, `ETag` from the
   `version` column, `If-Match` with `412`; every input schema
   `additionalProperties: false`; label rules. Tests:
   `api/updates.feature`, `api/strictness.feature`. Records DV-085 to
   DV-089.
4. Stack search over P4's generic search: `searchStacks` and
   `searchStacksSuggestions`.
5. Version Catalog in `internal/vendors`: `terraformVersions`,
   `terraformEffectiveVersion`, `openTofuVersions`,
   `openTofuEffectiveVersion`, from a release index refreshed by a periodic
   task.
6. Stack reads that later phases fill answer from empty data until then:
   `stackRuns`, `stackRunsInRange`, `stackProposedRuns`, `stackTasks` and
   `stackRun` return empty pages or `404`.
7. The [domain wiring](#adding-a-domain) of `vendors` and
   `stacks`, in that order after `access` in `domains.go` and the migration
   order. `vendors` imports `features` and `access`; `stacks` imports
   `features`, `access` and `vendors`. A stack holds its space's ID through
   `accessapi.Spaces.Hold` and registers a space guard, and holds its VCS
   integration's ID as a plain column, since `vcs` imports `stacks`. The
   `stacks` edge to `workers` lands with P8, and `stacks`'
   `stacksapi.StackStatus` back edge with P7
   ([declared graph](repo-layout.md#declared-graph)).
8. Account and organization deletion becomes
   [decision 0004](../research/decisions/0004-repository-architecture.md#repository-shape-a-modular-monolith)'s
   purge: `access` deletes its rows of the account or organization,
   revoking its sessions and keys so it answers `404`, and appends an
   `account.deleted` event per account in the same transaction. `features`
   and `stacks` consume it, each deleting its rows of the account in
   batches, and the outbox retries a purge stopped part way until it
   finishes. The nightly `integrity.orphans` task counts held IDs whose
   row is gone, per column, logging each column with any at warn until
   P18b makes the counts a metric. Feature: `organization/account_settings.feature`
   gains a deletion that leaves no stack or entitlement row of the
   account, and `platform/operator_organizations.feature` the same of an
   organization.

**Exit criteria**
- The Stacks operations of task 1 and the Version Catalog operations of
  task 5 meet decision 0016's evidence rule; the parity baseline drops them.
- `PUT` without an optional field resets it, `PATCH` keeps it, and a stale
  `If-Match` answers `412`.
- Captures C24, C25 and C26 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P6: Contexts, configuration and expressions

Decisions: [0013](../research/decisions/0013-secrets-at-rest.md), [0022](../research/decisions/0022-api-errors-and-update-semantics.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0024](../research/decisions/0024-expression-language.md).

**Depends on:** P5, P2b.

Environment variables, mounted files and hooks on stacks and contexts, with
auto-attachment by label and one resolver that hands a run its ordered
environment, and the expression engine every later surface uses.

**Tasks**
1. `internal/configuration` (flat domain): `config_elements` with
   `value_sealed` for every element and `checksum`, `write_only`;
   `contexts`, `context_attachments` with priorities and
   `is_autoattached`. Operations: `contexts`, `context`, `contextCreateV2`,
   `contextUpdateV2`, `contextDelete`, `contextAttach`, `contextDetach`,
   `contextAttachedStack`, `contextConfigElement`, `contextConfigAdd`,
   `contextConfigDelete`, `searchContexts`, `searchContextsSuggestions`,
   `attachableContextsInSpace`, `searchSpaceContexts`,
   `searchSpaceContextsSuggestions`, and the item
   `PUT /contexts/{contextId}/configs/{configId}`; `contextConfigAdd`
   answers `201` or `200` as an upsert (decision 0022). Feature:
   `configuration/contexts.feature`.
2. Stack configuration: `stackConfigElement`, `stackConfigAdd`,
   `stackConfigDelete`, `stackAttachableContexts`, and the item
   `PUT /stacks/{stackId}/configs/{configId}` answering `201` then `200`;
   `stackConfigAdd` answers `201` or `200` as an upsert (decision 0022).
   Write-only values are never readable. Feature:
   `configuration/stack_elements.feature`.
3. Auto-attachment: `autoattach:<label>` matching with `text[]` and GIN
   indexes, reaching child spaces by decision 0007's inheritance.
4. `configuration/api.Environment.Resolve(target)`: the ordered elements and
   hooks report 13 defines, with `${{ env.NAME }}` text templates rendered
   in `serve` at the run handover in P8 and `${NAME}` left to the shell;
   `Resolve` hands the templates on unrendered. `configuration` declares
   the `environment` surface
   (`env`, `stack`; `runs` adds `run` in P7), and a value's templates are
   type-checked against it when the value is saved.
   Tests: `TestUnitEnvironmentPrecedence` from report 13's tables. Records
   DV-105.
5. `internal/platform/expr` ([0024](../research/decisions/0024-expression-language.md)): CEL through cel-go and text templates, one
   environment per set of declared types, type-checking against the surface's context,
   the cost limit and timeout, `now` and the random seed fixed per
   evaluation, results masked by decision 0013's masker,
   `internal/platform/mask`, which this phase creates for literal values
   and P9 extends with the well-known patterns. The `expressions` domain,
   `internal/expressions`, serves `POST /expressions/check`, `/complete`
   and `/evaluate` over the surfaces each domain's assembly lists through
   `Surfaces()`, as decision 0024 specifies them. Tests:
   `TestUnitExprLibrary`, `TestUnitExprTemplates`,
   `TestUnitExprDeterminism`, `TestUnitExprCostLimit`,
   `TestUnitExprTimeout`, `TestUnitExprSchemaTypes`, `TestUnitMaskOverlaps`
   and `TestUnitMaskMinimum` (the 4-byte rule, DV-051). Feature:
   `expressions/editor.feature` against a stack, which later phases extend.
   Records DV-103.
6. The [domain wiring](#adding-a-domain) of
   `configuration` and `expressions`. `configuration` follows `stacks` in
   `domains.go` and the migration order and imports `features`, `access`
   and `stacks`; its attachments and stack elements reference `stacks`.
   `runs`' edge to `configuration` lands here if P7 has landed.
   `stacksapi` gains `Stacks.Hold`, a `StackGuard` whose `LostOnMove`
   refuses a stack move that would lose an attachment and whose `Deleting`
   removes the holder's rows in the stack delete's transaction, and
   `Stacks.Find` by space and label; `accessapi.SpaceNode` gains `Inherit`.
   The stack view's `attachedContexts` and `config` come through the back
   edge `stacks` → `configuration`: `stacksapi.StackConfiguration`, which
   `configuration` implements and `internal/app` binds, since an `api/`
   package imports only the standard library, `kernel` and `outbox`.
   `expressions` has no `api/` and no migration stream, imports no domain
   and is constructed last, from every domain's `Surfaces()`
   ([declared graph](repo-layout.md#declared-graph)).

**Exit criteria**
- Contexts and the stack configuration operations meet decision 0016's
  evidence rule; the parity baseline drops them.
- A secret element's value never appears in any response, log line or
  audit entry; its checksum does.
- Captures C97 and C99 replay once recorded. C98 and C101 to C103 need a
  run, and replay with P9.
- `make gate` passes at 95% in total and 90% per package.

## P6b: Sources

Decisions: [0012](../research/decisions/0012-vcs-integration-model.md), [0004](../research/decisions/0004-repository-architecture.md), [0016](../research/decisions/0016-testing-and-acceptance.md).

**Depends on:** P5.

The `vcs` domain begins as the source of a stack's commits: a stack on a
public Git repository shows its branch head and the commit its runs use,
before any VCS integration exists.

**Tasks**
1. The [domain wiring](#adding-a-domain) of `vcs`, a hexagon, after
   `configuration` in `domains.go`; `runs`, `state`, `cloud` and `registry`
   take their places before it as they arrive. Its edges to `features`,
   `access` and `stacks`; its `runs` edge lands with P7, its `policies`
   edge with P13 and its `registry` edge with P17. It has no migration
   stream until P12's integrations. `vcsapi.Sources` resolves a ref of a
   stack's repository and names its source URL.
2. The `@vcs` fixture: a Gitea container with a repository seeded per
   scenario, served over HTTPS with a CA the `infraweave` subprocess trusts,
   and steps that push commits and read a branch head.
3. `internal/vcs/internal/core/port`'s `Source` and the `rawgit` provider
   (public HTTPS, no credential) in `internal/vcs/internal/adapters/rawgit`:
   `ResolveRef`, `ReadFile` and `AffectedFiles`; the `sourcetest` contract
   suite every provider passes.
4. The tracked commit: `trackedCommit`, `trackedBranchHead` and
   `trackedCommitSetBy` in `stacks`' table, which `vcs` writes through
   `stacksapi` when a stack is created or its repository, branch or provider
   changes, and through `stackSyncCommit` and `stackSetCurrentCommit`, which
   `vcs`' partial serves since `stacks` imports no `vcs`. Feature:
   `vcs/sources.feature`.

**Exit criteria**
- `vcs/sources.feature` (`@postgres`, `@vcs`): a `GIT` stack on a Gitea
  repository shows the branch head as `trackedBranchHead` and
  `trackedCommit`; after a push `stackSyncCommit` moves both, and
  `stackSetCurrentCommit` pins `trackedCommit` to an older commit.
- `stackSyncCommit` and `stackSetCurrentCommit` meet decision 0016's
  evidence rule; the parity baseline drops them.
- `rawgit` passes `sourcetest` against Gitea.
- `make gate` passes at 95% in total and 90% per package.

## P7: Run state machine and scheduling

Decisions: [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0011](../research/decisions/0011-persistent-work-queue.md), [0004](../research/decisions/0004-repository-architecture.md), [0015](../research/decisions/0015-events-notifications-webhooks-audit.md), [0024](../research/decisions/0024-expression-language.md).

**Depends on:** P6b, P5, P2c.

The `runs` domain owns every table a run transition writes, and one function
moves a run between states in one transaction. Runs can be created and
queued; nothing executes them until P8.

**Tasks**
1. `internal/runs` (hexagon) with its migration stream: `runs`,
   `run_state_transitions`, `stack_run_locks`, `stack_run_state`,
   `stack_outputs`. Each transition writes the stack's `state` and
   `blocked` through `stacksapi` in its transaction, so stack lists filter,
   sort and count by state from `stacks`' own table, and
   `stacksapi.StackStatus`, which `runs` implements, serves the blocker and the run lock to stack reads
   ([0004](../research/decisions/0004-repository-architecture.md#constraints)).
   `internal/kernel/run.go` holds the 21 `RunState`
   values (`PENDING` absent, `UNKNOWN` never assigned), `RunType`,
   `StackState` and `RunPriority`.
2. `internal/runs/internal/core/machine`: the edges of the
   [run-transitions register](../data/run-transitions.json), report 08's
   T1 to T43 and decision 0008's T44 and T45, as data, with guards. Tests:
   `TestUnitTransitionTable` over every edge and every illegal pair;
   `TestUnitTransitionRegister` reads the register and fails on an edge the
   machine is missing or has beyond it.
3. `internal/runs/internal/core/lifecycle`: `Transition` with
   `state_version` fencing, the stack state update, `outbox.Append` of
   `run_updated`, terminal lock release and the `run.schedule` follow-up;
   `Create` with deduplication on stack, commit and run type.
4. `internal/runs/internal/core/schedule`: `run.schedule`
   with unique key `stack:<id>`, the stack lock for blocking runs, the
   disabled-stack and dependency gates (approval and dependencies are
   no-ops until P13 and P16), the seven priority levels.
5. Run creation and the read and queue operations: `runTrigger`, which
   creates a `TRACKED` or `PROPOSED` run on the commit it names or on the
   stack's tracked commit (P6b), only the lock owner creating runs on a
   locked stack; `run`, `runStack`, `searchRuns`,
   `searchRunsSuggestions`, `runCancel`, `runPrioritySet`, and the stack
   run lists left empty by P5, which `runs`' partial serves, since `stacks`
   imports no `runs` package. Feature: `runs/queue.feature` (a blocking
   run takes the lock, a second waits, cancel releases it). A run's
   `allowedActions` include only the transitions its state allows.
6. The [domain wiring](#adding-a-domain) of `runs`, a
   hexagon, after `configuration` in `domains.go` and the migration order:
   its edges to `features`, `access`, `stacks`, `configuration` and
   `vendors`, with `runs` and `stack_run_locks` referencing `stacks`, and
   `vcs`' edge to `runs`. Its `workers` edge lands with P8 and its
   `policies` edge with P13. `stacks` reads run state through
   `stacksapi.StackStatus`, and `runTrigger` resolves a named commit through
   `vcsapi.Sources`, back edges that `internal/app` sets after
   construction (`SetStackStatus`, `BindSources`), adding no import
   ([declared graph](repo-layout.md#declared-graph)).
7. `runs` adds `run` to the environment surface through its `Surfaces()`
   ([0024](../research/decisions/0024-expression-language.md)), so a
   variable's template naming a run field is checked when the variable is
   saved; P8 renders it at the handover.

**Exit criteria**
- `runs/queue.feature` passes on two `infraweave all` instances; one
  `run.schedule` evaluation per stack burst.
- `runTrigger`, `run`, `runStack`, `searchRuns`, `runCancel` and
  `runPrioritySet` meet decision 0016's evidence rule.
- Captures C25 and C33 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P8: Worker protocol, private pools and the Docker launcher

Decisions: [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0006](../research/decisions/0006-authentication-and-tokens.md), [0013](../research/decisions/0013-secrets-at-rest.md), [0004](../research/decisions/0004-repository-architecture.md), [0020](../research/decisions/0020-reference-deployments-and-packaging.md).

**Depends on:** P7, P6, P4, P2b.

Private worker pools, the `/worker/v1` protocol and `infraweave launcher`, which
claims a run, prepares it and starts a container from the same binary. The
container runs a stub runner until P9. The source and its credential, tool
versions and the encrypted workspace arrive with P9, the state backend with
P8b, the launcher's run and no-log timeouts with P10, and the run's trace
context in the assignment with P18b.

**Tasks**
1. `internal/workers` (hexagon) with `worker_pools`, `workers`,
   `worker_nonces`, `worker_pool_ca`: pool creation from a CSR for a P-256
   key signed by the installation pool CA, the pool token, reset by
   certificate serial; the `private-worker-pools` capability and the
   `private-workers` limit, pooled across the organization's accounts,
   which a worker reconnecting under its registration does not count
   against. Records DV-093.
   Operations: `workerPools`, `workerPool`, `workerPoolCreate`,
   `workerPoolUpdate`, `workerPoolDelete`, `workerPoolReset`,
   `workerPoolCycle`, `workerDrainSet`, `searchWorkerPools`,
   `searchWorkerPoolsSuggestions`, `workerPoolSearchWorkers`,
   `workerPoolSearchWorkersSuggestions`, `attachableWorkerPoolsInSpace`,
   `stackAttachableWorkerPools`, `accountUpdateDefaultWorkerPoolRunnerImages`,
   `defaultPrivateWorkerPoolRunnerImage`, which reads the account's default
   runner images in place of the constant `access` serves until then.
   `access` mints the worker session token, the run token and the in-run
   API token through `accessapi`
   ([0006](../research/decisions/0006-authentication-and-tokens.md#token-kinds)).
   Feature: `workers/pools.feature`.
2. `api/src/worker/` bundled to `api/worker.openapi.yaml`, generated into
   `internal/platform/gen/worker` and `internal/agent/wire`;
   `internal/workers/internal/adapters/protocol` serves `register`, `poll`,
   `deregister`, `runs/{run}/spec`, `reports`, `upload-urls`, `log-chunks`,
   `artifacts` and `workspace`. Held polls woken by `infraweave_runs`; the
   claim with `FOR UPDATE SKIP LOCKED` in
   `internal/runs/internal/core/schedule`, over the columns `runs` gains in
   its `CREATE`: `worker_id`, `worker_pool_id` and `priority_tier`, with
   the claim's partial index. `internal/runs/internal/core/report` takes
   reports through the worker-report edges, with a report one state
   version behind answered again, and a `succeeded` report of `PLANNING`
   answering `501` until P8b task 4's plan decision; it signs uploads under
   `<account>/<run>/<state>-<stateVersion>/<name>`, sealed artifacts under
   the content key `seal.ArtifactKey` derives, and commits them into
   `run_log_chunks` and `run_artifacts`, which the account purge deletes
   with their objects.
   Tests: `TestUnitWorkerRegistration` (foreign chain, reset serial,
   replayed `jti`, skewed `iat`), `TestAccRunClaim` (50 concurrent pollers,
   one claim per run), `TestUnitReport`, `TestAccReportStore`,
   `TestAccRunReports`. Records DV-008, DV-024, DV-027.
3. `internal/runs/internal/core/handover`: the run specification with the
   environment resolved by P6's `configuration/api.Environment`, the run
   token, the in-run API token, and the secret part sealed to the pool key
   with decision 0013's pool envelope (ECDH P-256, HKDF-SHA256,
   AES-256-GCM); the per-run artifact key. `runsassembly.Deps` gains
   `configapi.Environment`, the edge P7 task 6 leaves to P8, and the
   environment's templates are rendered here (P7 task 7).
   `GET /worker/v1/runs/{run}/spec` takes the run token as a `runner`
   principal; `workers` asks `runs` for the handover through
   `workersapi.Scheduler` and seals it to the key of the pool's current
   certificate for the state version the claim answered.
   Tests: `TestUnitHandover`, `TestUnitWorkerRunSpec`, `TestAccRunSpec`
   (the envelope opened with the pool key; another run's token `401`, a run
   off its worker `409`), `expressions/deploy.feature`.
4. `internal/agent`: `config`, `launcher` (register, poll, signals, drain,
   cycle, a session renewed, a restart that resumes its worker and its run
   from `worker.json`, a container's end reported through the next poll's
   `exit`), `handoff` (the opened specification on the runner's standard
   input), `executor/docker` (the launcher's own binary bind-mounted
   read-only as the container's root process, UID 1983, labelled with the
   worker and the run) and `agenttest`. `internal/agent/cli` holds
   `infraweave launcher` and the hidden `infraweave runner` stub, which
   reports `started` and then `failed` with a note that this build's runner
   executes no phase; `cmd/infraweave/agent.go` registers both.
   `infraweave launcher` serves `/livez`, `/startupz` and `/readyz` on an
   admin listener, as `serve` does. Tests: the launcher over `agenttest` in
   virtual time, `TestAccDockerExecutor`.
5. Liveness: `worker.reap` runs every 30 seconds on the `scheduler`
   queue. Through it a worker unseen for `worker.offline_after`
   (3 minutes) is `OFFLINE` and receives no new work; it fails each run
   whose worker stays offline past `run.lost_after` (60 minutes) as a lost
   run with the note `worker lost`, deleting the worker in the same
   transaction; and it fails a claimed run with no `started` report inside
   its pool's preparing timeout (`run.preparing_timeout_default`,
   15 minutes) through T11, T36 or T44 with the note `preparing timeout`. A poll that
   is not busy and names a run fails it, when no report ended it, with a
   note of how its container ended. `runs` fails each through the
   liveness edge, T45 for a test case in `APPLYING`. A poll or a resumed
   registration clears the offline mark; `run.lost_after` not above
   `worker.offline_after`, or `worker.offline_after` not above
   `worker.poll_timeout_max`, fails the start. Drain, cycle and reset as
   decision 0008's table. Records DV-025 and DV-092. Tests:
   `TestUnitWorkerReap` and `TestUnitWorkerPollEnded` in virtual time,
   `TestAccWorkerReap` and `TestAccLiveness*` (two reaps at once fail
   each run once), `TestUnitTransitionLiveness`.
6. `worker.sample`, a periodic task in the `scheduler` process mode that
   runs every minute and writes each pool's busy workers, registered
   workers and queued runs to `worker_pool_samples`, kept for
   `worker.samples.retention` (35 days). `workers/api` serves the samples,
   which P18's `worker_usage` events and P18b's usage read
   ([0008](../research/decisions/0008-run-execution-and-worker-protocol.md),
   [0015](../research/decisions/0015-events-notifications-webhooks-audit.md)).
   The queued count comes through `workersapi.Scheduler`, which `runs`
   implements; `SamplesBetween` takes the account with the pool. Tests:
   `TestUnitWorkerPoolSample` in virtual time with a retention case,
   `TestAccWorkerPoolSamples` (two writers at once write one row per
   pool), `TestAccClaimQueued`.
7. The [domain wiring](#adding-a-domain) of `workers`, a
   hexagon, after `access` in `domains.go` and the migration order: its
   edges to `features` and `access`, and the edges waiting on it, `stacks`
   to `workers` (a stack's worker pool references `worker_pools`) and
   `runs` to `workers` (`runs.worker_id` and `runs.worker_pool_id` hold
   `workers`' IDs).
   The protocol claims, reports and fails lost runs through
   `workersapi.Scheduler`, `workersapi.Reports` and
   `workersapi.Liveness`, which `runs` implements: back edges that
   `internal/app` sets after construction (`BindScheduler`,
   `BindReports`, `BindLiveness`), adding no import
   ([declared graph](repo-layout.md#declared-graph)).

**Exit criteria**
- `workers/protocol.feature` (`@postgres`, `@vcs`, `@docker`): a
  launcher registers, claims a run, receives a sealed specification, starts
  a container that reports and exits; a killed launcher's worker turns
  `OFFLINE` and, with `worker.offline_after` and `run.lost_after` set to
  seconds, its run is lost with the note `worker lost`; a launcher started
  again before then resumes its worker and its run. The scenario's relay
  between the launcher and the server holds the runners' reports, so a
  run is still on its worker when the launcher is killed. Unit tests in
  virtual time cover the default durations.
- The Worker Pools operations of task 1 meet decision 0016's evidence rule.
- Two instances write one `worker_pool_samples` row per pool per minute.
- The interpolation scenario of `expressions/deploy.feature`: a
  `${{ env.NAME }}` value reaches the run's specification rendered, and one
  that reads a secret arrives sealed and write-only.
- Captures C58, C59, C60, C61, C62, C63 and C64 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P8b: Managed state backend

Decisions: [0010](../research/decisions/0010-state-backend.md), [0003](../research/decisions/0003-api-conventions.md), [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0006](../research/decisions/0006-authentication-and-tokens.md), [0013](../research/decisions/0013-secrets-at-rest.md), [0005](../research/decisions/0005-persistence-postgresql.md), [0016](../research/decisions/0016-testing-and-acceptance.md).

**Depends on:** P8.

Terraform and OpenTofu reach infraweave's `http` state backend with the run
token, so the first run stores its state in infraweave rather than in its
workspace. A plan with no policy attached is decided here, so a run reaches
`APPLYING` before P9's runner executes phases. External access, import,
rollback, the signed URLs, Tofu Workspaces and retention are P11's.

**Tasks**
1. `internal/state` (flat domain) with `state_workspaces`, `state_locks` and
   `managed_state_versions`; `api/` with `Versions.Latest` and `Outputs`.
2. `internal/state/internal/backend`: `GET`, `POST`, `LOCK` and `UNLOCK` on
   `/state/v1/stacks/{stack}` and the workspace form, registered with
   `chi.RegisterMethod`, on the API listener behind the shared controls of
   [0003](../research/decisions/0003-api-conventions.md) with the deviations
   it records for the state backend: HTTP Basic, no account action and no
   capability, idempotency keys ignored, the handler's own JSON checks and
   body bounds, deadlines that move with a transfer, and a `423` answering
   the holder's `LockInfo`, every other error being a problem detail. The
   authorization table per run state through `runsapi.StateAccess`; shared
   and exclusive locks with `423` and the holder's `LockInfo`; the
   empty-body `UNLOCK` that force-unlocks for a caller that may take the
   exclusive lock, with its audit entry. Run tokens are the surface's only
   credential until P11's external access. Tests:
   `TestUnitStateAccessTable`, `TestUnitLockConflicts`,
   `TestUnitStateSurface`.
3. Writing a version: `pending` blob row, SHA-256 of the body and the
   `Content-MD5` check, which `fips140=only` accepts without checking
   (DV-094), the size limit,
   sealing into `states`, client-encrypted bodies, no new version for an
   identical body. Reading streams and unseals. `state.indexed` is P22's,
   with the resources view that consumes it.
4. The plan decision with no plan policy attached: a `succeeded` report of
   `PLANNING` carries the plan's `delta`, and the server takes T17, T20 or
   T21 by [0008](../research/decisions/0008-run-execution-and-worker-protocol.md#phases-reports-and-the-plan-decision)'s
   table, so a tracked run on an autodeploy stack reaches `APPLYING`. P13
   adds the plan policies to the same decision.
5. The run specification's `stateBackend.path` for a stack that manages
   state, and the agent's `infraweave_backend.tf` with `TF_HTTP_USERNAME` and
   `TF_HTTP_PASSWORD`, which P9's runner and this phase's acceptance share.
   `state` releases the locks a run still holds when `runs` emits that run's
   terminal event, since a run transition writes only `runs`' tables, and
   `runsapi.StateAccess` refuses a lock to a run that is no longer active
   ([0004](../research/decisions/0004-repository-architecture.md#constraints)).
   Records DV-034 and DV-035.
6. The [domain wiring](#adding-a-domain) of `state`, after
   `runs` in `domains.go` and the migration order: its edges to
   `features`, `access`, `stacks` and `runs`, with `state_workspaces`
   referencing `stacks`. Its `stacksapi.StackGuard` enqueues `state.purge`
   in a stack's delete, and its purge of `account.deleted` deletes a deleted
   account's state, each with its objects. `runs` reads `stateapi.Versions`
   through a back edge bound by its first use at handover, P16's output
   references ([declared graph](repo-layout.md#declared-graph)).

**Exit criteria**
- `state/backend.feature` (`@postgres`, `@objectstore`, `@vcs`, `@docker`,
  with `@terraform` or `@tofu`): the scenario acts as a worker over
  `/worker/v1`, claims a tracked run on an autodeploy stack, checks out its
  commit from Gitea and runs `terraform` and `tofu` in a container with its
  run token; init, plan and apply go through the backend and the run
  reaches `FINISHED`, and a second apply of the same run waits on `423`
  until the first unlocks.
- A state with a known secret output is unreadable in the object store.
- Every shared control of decision 0003 holds on `/state/v1`, but the
  deviations it records for the state backend.
- Deleting the stack, and then its account, leaves no state row or object.
- Captures C105 and C111 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P9: First tracked run end to end

Decisions: [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0010](../research/decisions/0010-state-backend.md), [0013](../research/decisions/0013-secrets-at-rest.md), [0016](../research/decisions/0016-testing-and-acceptance.md), [0012](../research/decisions/0012-vcs-integration-model.md),
[0020](../research/decisions/0020-reference-deployments-and-packaging.md).

**Depends on:** P6, P12, P8b.

A tracked Terraform and OpenTofu run goes from trigger to `FINISHED` on a
private Docker worker: source fetched, phases executed with hooks, logs
masked and stored, plan recorded, confirmation honoured and state written
through the backend.

**Tasks**
1. `internal/agent/exec`: the phases of `runner`, with
   `before_*` and `after_*` hooks in one shell session, reports per phase,
   `pause` and `exit` answers, the lock timeout and
   `INFRAWEAVE_DISABLE_STATE_LOCK` of [0010](../research/decisions/0010-state-backend.md).
   `internal/agent/vendors`, one command set that Terraform and OpenTofu
   share under their own binaries, `launcher.state_lock_timeout` in the
   handoff, and `internal/iac/{terraform,opentofu}` with plan JSON parsing into
   changes and the plan's delta, whose `move`, `forget` and `resources`
   counts `PlanDelta` gains.
2. `internal/agent/tools`: download and verification of Terraform (HashiCorp
   PGP key) and OpenTofu (OpenTofu signing key) per version, the cache and
   `launcher.tool_mirror`; the specification's `tool`, the Version
   Catalog's effective version resolved at handover. Tests:
   `TestUnitToolVerification` with a tampered sum.
3. Log masking through `internal/platform/mask`: secret values, the
   variables `launcher.mask_envs` names,
   `::add-mask` words and the well-known patterns, which this phase adds,
   when the specification's `stack.enableWellKnownSecretMasking` is set;
   log chunks of 1 MiB or two seconds uploaded by pre-signed `PUT`
   and indexed in `run_log_chunks`; sealed `plan.json` and `changes.json`
   artifacts with the run's artifact key; the encrypted workspace saved for
   confirmation, wrapped to the pool's public key the handoff carries, and
   restored by the launcher for `PREPARING_APPLY`. Feature:
   `platform/secrets_run_delivery.feature`.
4. Local workspaces: `uploadLocalWorkspace` and `runProposeLocalWorkspace`
   for local preview, beside the tracked commit P6b's `rawgit` source
   resolves. A run proposed this way sets `runs.local_preview`, so its
   specification's `TF_VAR_infraweave_local_preview` is `true`, and its
   `source` is the upload's archive.
5. Run operations: `runConfirm`, `runDiscard`, `runLogs`,
   `runLogsDownloadURL`, `runChangesV2` and `runChangesV3`, and the run's
   `delta` on every run read. `runChangesV2` and `runChangesV3` read the
   plan's `changes.json` beside the `delta` P8b's plan decision keeps.
   `runLogsDownloadURL` serves each state's log compacted by
   `run.logs.compact` once the run leaves that state
   ([0008](../research/decisions/0008-run-execution-and-worker-protocol.md#logs-and-artifacts)).
   Records DV-117. P7 serves the stack's run lists, `stackRun`, `stackRuns`,
   `stackRunsInRange` and `stackProposedRuns`.
6. Runner images: `deploy/images/runner-terraform` and
   `deploy/images/runner-opentofu` definitions meeting decision 0008's
   contract, with no Terraform or OpenTofu binary; CI builds both for
   `amd64` and `arm64`, and the harness builds them as
   `infraweave-runner-<vendor>:acceptance`. In-run
   `INFRAWEAVE_API_TOKEN` with `sub` `<stack>/<run>`, so the provider's
   `infraweave_current_stack` and `infraweave_current_space` have their
   data.
7. The handover asks `runsapi.RunSources`, the back edge P7 binds and `vcs`
   implements, for the run's source URL and its source credential, which
   travels in the run's sealed secret material; the worker fetches the source itself
   ([declared graph](repo-layout.md#declared-graph)).

**Exit criteria**
- `runs/terraform.feature` and `runs/tofu.feature` (`@postgres`,
  `@objectstore`, `@vcs`, `@docker`, with `@terraform` or `@tofu`): a
  tracked run fetches its commit from Gitea, plans, waits for
  `runConfirm`, applies on its restored workspace and passes through report
  08's states to `FINISHED`; the stored state version matches, the log
  shows five asterisks for each secret, and `run_updated` events are in the
  outbox. A local preview runs on an uploaded archive in each.
- `runs/runner_image.feature`: a Spacelift public runner image runs
  unchanged.
- The operations of tasks 4 and 5 meet decision 0016's evidence rule.
- Captures C17 and C104 replay once recorded.
- Captures C98, C101, C102 and C103, which need a run, replay once
  recorded.
- `make gate` passes at 95% in total and 90% per package.

## P10: Run lifecycle completeness

Decisions: [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0010](../research/decisions/0010-state-backend.md), [0022](../research/decisions/0022-api-errors-and-update-semantics.md).

**Depends on:** P9.

Every run type and run action of report 08, the timers, and the run reads
that depend on them.

**Tasks**
1. Run types: proposed, tracked, task, destroy and testing paths in
   `internal/runs/internal/core/lifecycle`; `taskCreate` with
   `skipInitialization`; `runTriggerBatch`; destroy on delete, where
   `stackDelete` with `destroyResources` creates a `DESTROY` run and the
   stack goes when it finishes; the runner's `PERFORMING` and
   `DESTROYING`. P9 serves `proposeWithOverrides`, and
   [#307](https://github.com/weaveplatform/infraweave/issues/307) serves
   `stackTasks`.
2. Actions: `runRetry`, `runStop`, `runKill` (signals through the poll),
   `runTargetedReplan` with `PREPARING_REPLAN` and T44, `runPromote`,
   `runDiscardAll`, `runComment`, `runLogsDelete`.
3. `internal/runs/internal/core/timers`: `run.timers` every minute for the
   2, 7 and 30 day rules; the run timeout and no-log timeout enforced by the
   launcher; `runLogRetentionDays`.
4. Outputs and diagnostics: `stack_outputs` sealed per output with
   `sensitive`, from the apply's sealed `outputs.json`; OpenTofu CPU
   profiles, one per run state, and `runCpuProfileDownloadURL` from
   `run-observability`. `runWorkerMetrics` is P18b's.
5. Workflow files: `.infraweave/workflow.yml` command templates, checked
   by the runner in `internal/agent/exec` at initialization and rendered
   when each phase runs through `internal/platform/expr`'s shell surface,
   with every interpolated value shell-quoted. `internal/iac/workflow`
   declares the nine keys, the run parameters and the built-in templates;
   `vendors` contributes the templates' editor surface through
   `Surfaces()`
   ([option 5](../research/architecture-options/5-modular-monolith.md#expressions)).
   Tests: `TestUnitWorkflowQuoting`, the workflow scenario of
   `expressions/editor.feature`, and `expressions/workflow.feature`'s
   hostile workspace and type error. Records DV-104.
6. Feature: `runs/lifecycle.feature` (proposed with its retry, tracked
   with confirm, autodeploy, a task and one that skips initialization,
   destroy on delete, targeted replan and one whose handover stalls in
   `PREPARING_REPLAN`, stop, kill, no-log timeout, offline worker, lost
   run, and the timers, on time moved on for one run or worker).

**Exit criteria**
- The Runs operations of tasks 1 to 4 meet decision 0016's evidence rule,
  and report 26 shows `spacelift_run`, `spacelift_task` and
  `spacelift_stack_outputs` with their API `implemented` (the provider
  follows in P24).
- Captures C10, C34, C36, C39, C42 and C44 replay once recorded; until
  then the scenarios assert decision 0008's gap table.
- `make gate` passes at 95% in total and 90% per package.

## P11: State management

Decisions: [0010](../research/decisions/0010-state-backend.md), [0013](../research/decisions/0013-secrets-at-rest.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md).

**Depends on:** P10, P8b.

Everything around the backend: import, history and rollback, external
read-only access, signed URLs, Terragrunt units' workspaces and retention.

**Tasks**
1. `stateUploadUrl` and `stateDownloadUrl` with tokens under
   `DeriveKey("state-upload-url")` and `DeriveKey("state-download-url")`;
   `PUT /state/v1/uploads/{token}`, sealed by `state` as it streams, and
   `GET /state/v1/download/{token}`; `externalStateAccessEnabled` typed in
   the stack's settings and refused without managed state. Records DV-033.
2. Import at creation through a state-import port that `stacksapi` declares
   and `state` implements, inside `stackCreate`'s transaction, and later
   (`stackManagedStateImport`), with decision 0010's checks and `runsapi`'s
   list of a stack's runs that have not ended; rollback
   (`stackManagedStateRollback`) as a new version; `isStateRollback` through
   a read port; `stackSearchManagedStateVersions`.
3. External access with `STACK_STATE_READ` and `STACK_STATE_DOWNLOAD`;
   `terraform_remote_state` through the `http` backend under the Basic
   username `api` with an API key or bearer token, and a run reading another
   stack's state as its stack. No Terraform Cloud service is served or
   listed in discovery ([0010](../research/decisions/0010-state-backend.md)).
   Records DV-032.
4. Tofu Workspaces: `searchTofuWorkspaces`,
   `searchTofuWorkspacesSuggestions`, `tofuWorkspaceUnlock`,
   `tofuWorkspaceUnlockAll`, with a ULID for each workspace; retention with
   `state.noncurrent_retention` (90 days by default) applied by the daily
   `state.retention` task. Records DV-036. `objectstore.retention.states` and
   `objectstore.retention.modules` fail the configuration's load
   ([0005](../research/decisions/0005-persistence-postgresql.md)).
5. A minimal Terragrunt vendor: `internal/iac/terragrunt` with
   `useStateManagement` deciding over `manageState`, Terragrunt's release
   index, a run specification naming Terragrunt and its tool, the launcher's
   verification of Terragrunt's signed sums, and the runner's
   `terragrunt run --all` with a backend file per unit, or `terragrunt run --`
   in the project root's unit alone with its default workspace. The run's
   runtime terragrunt block decides use_run_all when present, false when
   omitted; otherwise the stack's useRunAll decides
   ([0008](../research/decisions/0008-run-execution-and-worker-protocol.md),
   [0010](../research/decisions/0010-state-backend.md)). Gated by
   `vendor-terragrunt`. Feature: `vendors/terragrunt.feature`.

**Exit criteria**
- `state/external_access.feature`, `state/import.feature`,
  `state/rollback.feature` and `state/terragrunt_units.feature` pass with
  real Terraform, OpenTofu and Terragrunt.
- Tofu Workspaces and the state operations of the Stacks tag meet decision
  0016's evidence rule.
- Captures C106, C107, C108, C109, C110, C112, C113 and C114 replay once
  recorded. C106 is asserted by `state/external_access.feature` (no
  Terraform Cloud service), and C112 by a client-encrypted import, which
  the server stores without parsing.
- `make gate` passes at 95% in total and 90% per package.

## P12: VCS integrations

Decisions: [0012](../research/decisions/0012-vcs-integration-model.md), [0013](../research/decisions/0013-secrets-at-rest.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0016](../research/decisions/0016-testing-and-acceptance.md).

**Depends on:** P6b.

GitHub, GitLab, Bitbucket Cloud, Bitbucket Data Center and Azure DevOps
connect through integrations, as peers: a stack on a private repository of
any of them shows its branch head and tracked commit, and each run is handed
a source credential for its repository.

**Tasks**
1. `internal/vcs` gains its migration stream: `vcs_integrations` with sealed
   credentials and webhook secrets, one default per provider in the top
   space, space reach, more than one integration per provider and
   space-level integrations under `multiple-vcs-integrations`, and
   detaching on delete through `stacks.vcs_detached`, which `vcs` writes
   through `stacksapi`; a stack's `vcsIntegrationId` is checked by a guard
   `internal/app` binds. `vcsapi.Sources` resolves a stack's integration at
   use time. Operations: `vcsIntegrations`, `vcsIntegration`,
   `vcsIntegrationTest`, `searchVCSIntegrations`,
   `searchVCSIntegrationsSuggestions`,
   `attachableVCSIntegrationsForProviderInSpace`.
2. `internal/vcs/internal/adapters/github`: `Source`, `Browse` and `Tester`
   over account-owned GitHub App integrations, with the chi
   fake `githubfake`. Operations: `githubIntegration`,
   `githubIntegrationUpdate`, `githubEnterpriseIntegrationCreate`,
   `githubEnterpriseIntegration`, `githubEnterpriseIntegrationUpdate`,
   `githubEnterpriseIntegrationDelete`, `githubEnterpriseIntegrationTest`,
   `githubAppGenerateManifest`, `githubAppCreateFromManifest`.
3. `internal/vcs/internal/adapters/gitlab`: the same capabilities over a
   GitLab access token, with `gitlabfake`. Operations:
   `gitlabIntegrationCreate`, `gitlabIntegration`, `gitlabIntegrationUpdate`,
   `gitlabIntegrationDelete`, `gitlabIntegrationTest`.
4. `internal/vcs/internal/adapters/bitbucketcloud` and `bitbucketdc`: the
   same capabilities over an app password or access token, and over a
   Bitbucket Data Center HTTP access token, with `bitbucketcloudfake` and
   `bitbucketdcfake`. Operations: `bitbucketCloudIntegrationCreateV2`,
   `bitbucketCloudIntegration`, `bitbucketCloudIntegrationUpdateV2`,
   `bitbucketCloudIntegrationDelete`, `bitbucketCloudIntegrationTest`,
   `bitbucketDatacenterIntegrationCreate`,
   `bitbucketDatacenterIntegration`,
   `bitbucketDatacenterIntegrationUpdate`,
   `bitbucketDatacenterIntegrationDelete`,
   `bitbucketDatacenterIntegrationTest`.
5. `internal/vcs/internal/adapters/azuredevops`: the same capabilities over
   a personal access token, with `azuredevopsfake`. Operations:
   `azureDevOpsRepoIntegrationCreate`, `azureDevOpsRepoIntegration`,
   `azureDevOpsRepoIntegrationUpdate`, `azureDevOpsRepoIntegrationDelete`,
   `azureDevOpsRepoIntegrationTest`.
6. `repositories`, `branches`, `vcsIntegrationSearchUsers` and
   `vcsIntegrationSearchUsersSuggestions` through each integration's
   `Browse`.
7. Private stacks and the run's source credential:
   `vcsapi.Sources.Credential` mints a token for the run's one repository
   where the provider can (a GitHub installation token, a GitLab project
   access token, a Bitbucket Data Center repository access token), revoked
   when the run ends, and hands the integration's token otherwise.
   Feature: `vcs/sources.feature` gains a private stack on each provider.
8. The VCS lab: Terraform roots under `test/terraform/hosted-vcs-providers/` that create
   a repository per run on GitHub, GitLab, Bitbucket Cloud and Azure DevOps,
   a Bitbucket Data Center container the job starts with a licence from its
   secrets, and the scheduled `vcs-provider-integration.yml` that applies them, runs
   `sourcetest` and the `@vcs-provider-integration` scenarios against them, and destroys
   them.

**Exit criteria**
- `vcs/integrations.feature` (`@postgres`, `@vcs`): each provider's
  integration is created, read, updated, tested and deleted; deleting one in
  use detaches its stacks; a second default for a provider answers `422`; a
  credential appears in no answer, log line, audit entry or event.
- `vcs/sources.feature`: a private stack on each provider shows its branch
  head through its integration.
- The operations of tasks 1 to 6 meet decision 0016's evidence rule; the
  parity baseline drops them.
- Every provider passes `sourcetest` against its fake, and against a real
  repository in a green `vcs-provider-integration` run.
- `make gate` passes at 95% in total and 90% per package.

## P12b: VCS events and feedback

Decisions: [0003](../research/decisions/0003-api-conventions.md), [0012](../research/decisions/0012-vcs-integration-model.md), [0011](../research/decisions/0011-persistent-work-queue.md), [0013](../research/decisions/0013-secrets-at-rest.md), [0015](../research/decisions/0015-events-notifications-webhooks-audit.md).

**Depends on:** P10, P12.

Every provider of P12, as peers: account-owned GitHub Apps, verified deliveries
stored before acknowledgement, full-diff pushes creating tracked and proposed
runs, and feedback through the `events` domain's Commit checks sink.

**Tasks**
1. Close P12's gaps: retire the shared GitHub App in favour of per-account
   `GITHUB_ENTERPRISE` integrations, with `GITHUB` resolving as the account's
   alias; enforce `multiple-vcs-integrations`; prove every VCS Integrations
   operation under the evidence rule. Rotate every provider's secret,
   including `azureDevOpsRepoIntegrationRegenerateWebhookSecret`, with the
   previous-secret window; answer the five webhook URLs only to integration
   admins; add `WEBHOOK` and `GITHUB_APP_EVENTS` checks and manifest parity.
2. Intake only at `POST /webhooks/vcs/{provider}/{integrationId}`: apply
   0003's shared controls and explicit deviations, the address-keyed
   `expensive` budget, 25 MiB bound, current/previous verification, exact
   consumed-event filter and safe stored headers. Store `vcs_deliveries`
   and `vcs.process_delivery` in one transaction before acknowledgement.
   Add `vcsIntegrationDeliveries` and expensive, idempotent,
   signature-reverifying `vcsIntegrationDeliveryReplay` with the specified
   retention, fields, states and refusals. Records DV-041 to DV-044.
3. Processing: `vcs.process_delivery` and `vcs.evaluate_event` with the
   full before-to-after diff (new branches from the default-branch merge
   base), tracked-branch projection, other-branch proposed runs without a
   pull request, once-per-stack/commit/type event runs under the stack
   lock, and superseded proposals. Pull request events record requests and
   head commits without creating runs. Persist ignored reasons, the
   operator ceiling (500 by default) and nullable account cap owned by
   `vcs`; expose admin-only ignored triggers. Follow stable repository IDs,
   owner renames and installation state without creating accounts, and
   implement the `stacksapi` read port for `Stack.pullRequests`.
4. Feedback: build `internal/events`, `events.fanout`, the sinks consumer,
   `event_deliveries` and the Commit checks sink for `run_updated`, with its
   graph/shared rules, domain wiring and migration order after `vcs`, and
   edges to `runs` and `vcs`. `vcs.report_check` posts the fixed state map,
   individual/aggregate names, options and `AGGREGATED`/`ALL` feature gate,
   one check per run updated in place. GitHub Preview/Deploy buttons follow
   run promotion and bypass event deduplication; all providers store
   comment events for P13 and start no run from them here. Add per-run
   labelled plan comments with crash recovery and GitHub minimization,
   GitHub deployments and GitLab environments for tracked runs. Records
   DV-047 and DV-129 to DV-135; rename RN-46.
5. Features: `vcs/webhooks.feature` and `vcs/feedback.feature` (`@vcs`),
   with every provider's fake sending signed deliveries over HTTP and
   recording feedback. Gitea stays the raw Git host under `sourcetest`.
   Add `@vcs-provider-integration` variants: direct container delivery and short-lived
   tunnels for hosted providers, the account's lab App and added
   permissions, Bitbucket Cloud write scopes, optional Data Center.

**Exit criteria**
- In `vcs/webhooks.feature`, every provider's signed tracked push creates
  one tracked run, another-branch push proposes, bad verification answers
  `401` without storing, duplicate deliveries and re-pushed commits create
  nothing, and another replica finishes acknowledged work after a crash.
- In `vcs/feedback.feature`, eligible runs post checks in state order,
  updated in place through the Commit checks sink, with aggregates and cap
  failures; plan comments and deployments follow the settled rules.
- On GitHub, a check's Deploy action starts a tracked run on the pull
  request's head while the stack allows run promotion, and the check
  carries no actions while it does not. A pull request comment on every
  provider is stored and starts nothing until P13's push policies.
- Every VCS Integrations operation, both account cap operations, ignored
  trigger search and both delivery operations meet 0016's evidence rule.
- Captures C72, C75, C76, C79, C80 and C285 replay once recorded; until
  then scenarios assert the recorded choices. C73, C74 and C269 are
  resolved as observed 2026-11-17.
- `make gate` passes at 95% in total and 90% per package.

## P13: Policy engine and workflow policies

Decisions: [0009](../research/decisions/0009-policy-engine-opa.md), [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0012](../research/decisions/0012-vcs-integration-model.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md).

**Depends on:** P12b.

The [verification ownership audit](policy-verification-ownership.md) maps every
remaining policy requirement to its implementation, real-service proof and phase
gate, with a dated native dependency snapshot. The [delivery evidence audit](policy-workflow-delivery.md)
adds the executed operation/capture/exit tables and exact merged-source CI, while
keeping outstanding real-provider and follow-up evidence visible.

Embedded OPA evaluates plan, approval, push and trigger policies at the run's
state points, with receipts committed in the transition they justify.
Spacelift's console creates approval, push, plan, trigger, notification and
Intent policies, with an `autoattach:<label>` hint on the form, and its
plan policy templates read scanner plugins' results from the policy input
([32](../research/reference/32-spacelift-console-survey.md) section 3).
Driven, the console evaluates approval policies before a run starts, fails
a rejected run, discards an unconfirmed run a push policy cancels, and
triggers on failed and discarded runs; the inputs it evaluated are checked
in as `test/fixtures/policy-inputs`
([32](../research/reference/32-spacelift-console-survey.md) sections 16.1 to 16.3).

**Tasks**
1. `internal/platform/rego`: OPA v1 as a library, `REGO_V0` and `REGO_V1`,
   the capability set with removed built-ins, the compilation cache,
   timeouts and print capture. `policyRuntime` (Infrastructure tag).
   Tests: `TestUnitRegoEngines`, `TestUnitRemovedBuiltins`,
   `TestUnitPolicyTimeout`.
2. `internal/policies` (flat domain): `policies`, attachments and
   auto-attachment by label; `run_policy_receipts` and `run_flags` are in
   `runs`' stream, since a run transition commits them. Operations:
   `policies`, `policy`, `policyCreatev2`, `policyUpdatev2`,
   `policyDelete`, `policyAttach`, `policyDetach`, `policyAttachedStack`,
   `attachablePoliciesInSpace`, `autoattachmentForLabels`, `searchPolicies`,
   `searchPoliciesSuggestions`, `searchSpacePolicies`,
   `searchSpacePoliciesSuggestions`, `stackAttachablePolicies`,
   `stackPolicyAttachment`. `ACCESS` and the superseded aliases are absent
   from `PolicyType`. Records DV-028 to DV-031.
   POL-05 supplies the management and five search operations first, plus their
   REST merge patch: account-qualified ULIDs, bounded compilation before writes,
   the policies gate, space-admin writes, readable-space filtering before
   pagination/facet counts, inherited-space search, conditional versions and
   transactional `policy.changed` events. Its real two-server/PostgreSQL
   acceptance lives in `features/policies/{management,search}.feature`; separate
   PostgreSQL tests cover C9's force-delete boundary, rollback on event/storage
   failure, timestamps, transaction retries and resumable account purge.
   POL-06 adds distinct attachment IDs, the seven attachment operations and
   stack-owned projections. One account-qualified relation per policy/stack
   preserves an explicit promotion across label changes. Policy writes reconcile
   in their transaction; durable stack events and accepted space-version jobs
   reconcile the current tree. Space and stack moves refuse manual reach loss;
   inheritance-only changes fence descendant holds too. Preview filters account,
   inherited reach and readable targets before counting all matches and sampling
   the 100 most recently updated. The real-service matrix includes concurrent
   label writes, one selected-policy evaluation, queue rollback/recovery and C9's
   full REST deletion replay. Run-policy evaluation remains in the later tasks.
3. `internal/policies/internal/{inputs,combine}`: per-type input structs
   matching report 09 section 4 and every key of the recorded inputs in
   `test/fixtures/policy-inputs`, with the reference's `spacelift.*` input
   keys named `infraweave.*`: `reviews.current` and `reviews.older` as
   objects of approvals and rejections, `queued_runs` on each trigger
   `stacks[]` entry, `triggered_by` as `policy/<stack>/<run>` or
   `dependencies/<stack>`; decision structs with the recorded decisions'
   keys, the push decision's `reset_flag` and `priority` among them;
   `GET /.well-known/policy-contract.json`; combination rules, one reject
   among approving policies failing the run. Tests:
   `TestUnitPolicyContract`, which reads every fixture through a relative
   path, maps `spacelift` to `infraweave`, and fails on a key with no field
   or a JSON type that differs; `TestUnitCombination`. `POST /policies/check`, served by `expressions`
   over the surface `policies` lists in `Surfaces()`, compiles a body
   with the preamble and returns diagnostics with ranges ([0024](../research/decisions/0024-expression-language.md)),
   each from OPA's location by decision 0009's rule, since OPA's errors
   name a point ([33 section 8.2](../research/reference/33-vendor-tool-documents.md#82-diagnostics)).
   `TestUnitRecordedDecisions` evaluates the policies of
   `test/fixtures/vendor-documents/opa/policies`, renamed to
   `package infraweave` as the importer renames them, against every
   input of `test/fixtures/policy-inputs`, and compares each decision with
   OPA's result there plus the type's defaults, and with the recorded
   `*.decision.json` where one exists
   ([33 section 8.1](../research/reference/33-vendor-tool-documents.md#81-results)).
   The plan input carries `third_party_metadata.custom.<key>` from the
   project root's `<key>.custom.spacelift.json` files, which hooks and P20b's
   plugins write, and each vendor's block in the shape decision
   0009 records. The `sanitized()` built-in hashes with
   `internal/iac/sanitize`, decision 0009's hash (DV-031), the package
   task 7's runner step uses, so the worker and the built-in never differ.
4. Evaluation points in `internal/runs/internal/core/gates`, with the
   operations `runReview` and `runPolicyReceiptSample`:
   - approval on entering `QUEUED`, before `READY`, then `UNCONFIRMED` and
     `PENDING_REVIEW`, and on each `runReview`, for proposed and tracked runs;
     a review counts in the state it was made in, and a reject fails the
     run with the note `Run rejected by approval policies` (T5, T24, T29);
   - plan after `PLANNING` and each targeted replan, a `warn` or `deny`
     adding a history entry with its messages and a deny failing the run
     with the note `denied by plan policy`;
   - push in `vcs.evaluate_event`: no matching rule ignores the push and
     lists it among the stack's ignored runs; `cancel` moves a queued or ready run to
     `CANCELED` (T4, T9) and an unconfirmed one to `DISCARDED` (T27), noting
     the run that replaces it; T9 and T27 gain the scheduler driver;
   - trigger through the durable `policy.trigger` job when a tracked run or
     task ends, `FAILED` and `DISCARDED` included, each triggered run on its
     stack's tracked commit with `triggered_by` `policy/<stack>/<run>`;
   - flags reach the same run's later evaluations and the next run's
     `previous_run`, never a triggered run.
5. Features, against a real Terraform run:
   - `policy/approval.feature`: approval in `QUEUED` and again in
     `UNCONFIRMED`; a reject fails the run; one reject among approving
     policies fails it; a proposed run waits for approval;
   - `policy/push.feature`: no matching rule ignores the push; `cancel`
     discards an unconfirmed run and cancels a queued one; a pull request
     event and the branch push of one commit make one proposed run;
   - `policy/plan.feature`: a warning's history entry; a deny on a proposed
     run fails it; a plan flag reaches the approval input;
   - `policy/trigger.feature`: a finished run triggers the named stack on
     its tracked commit; failed and discarded runs are evaluated too.
6. The [domain wiring](#adding-a-domain) of `policies`,
   after `configuration` and before `runs` in `domains.go` and the
   migration order: its edges to `features`, `access` and `stacks`, with
   stack attachments referencing `stacks`, and the edges waiting on it,
   `runs` to `policies` (receipt policy IDs validated through policiesapi,
   with no cross-domain SQL foreign key) and
   `vcs` to `policies` (push policies through `policiesapi.Evaluator`),
   and `registry`'s and `intelligence`'s if P17 or P25 has landed.
   `policies` imports none of its callers
   ([declared graph](repo-layout.md#declared-graph)).
7. Plan sanitization on the worker (decision 0009): `internal/iac/sanitize`
   holds the hash (DV-031); the run specification carries the stack's mode
   (`useSmartSanitization`, and the label
   `feature:disable_resource_sanitization` to opt out); and the runner
   sanitizes the Terraform, OpenTofu and Terragrunt plan documents before
   upload, so the plan policy's input and the stored plan hold hashes, never
   sensitive values: every marked path, each sensitive variable's value and
   every `constant_value`, by decision 0009's rule, over the recorded plans
   of `test/fixtures/vendor-documents/{terraform,opentofu,terragrunt}`
   ([33 section 6.5](../research/reference/33-vendor-tool-documents.md#65-secrets-sensitive-ephemeral-and-write-only-values)).
   A Terragrunt stack accepts `useSmartSanitization: true`.
   Feature: `vendors/sanitization.feature`, using the recorded C192 hash: the
   default and smart modes on each of the three vendors, and the opt-out
   label.

**Exit criteria**
- Under DEFAULT and SMART, no Terraform, OpenTofu or Terragrunt plan document
  reaches the object store without its required sanitization (NONE is the
  explicit Terraform-family opt-out): a scenario per vendor finds no sensitive value in the
  uploaded plan, and no dummy secret of the recorded plans in
  `test/fixtures/vendor-documents` survives either mode.
- Option 5's walkthrough holds against each provider's fake: a push opens a
  proposed run, a plan policy warns, and the check and, under
  `feature:add_plan_pr_comment`, the pull request comment appear.
- The operations of task 2 and task 4 meet decision 0016's evidence rule.
- `TestUnitPolicyContract` passes over every document in
  `test/fixtures/policy-inputs`.
- The behaviours C37, C40 and C41 settled hold in acceptance;
  C49, C57 and C192 are recorded with offline checks; their REST replay
  follows the implementation issues in each fixture. C56 and C291 are now
  recorded; C56's request-bound timestamp invariant replays through real REST
  in #645, while C291's replay awaits #650. C51 records successful
  new slug-ID reset, but its unavailable legacy comparison stays open. C50
  remains pending. C55's module-version part belongs to P17.
- `make gate` passes at 95% in total and 90% per package.

### Policy delivery contracts and capture gates

The shared runtime is platform/rego; flat policies owns data/inputs/combination
and tooling; runs owns transition receipts/flags. Access declares LoginEvaluator
and app injects policies' implementation. FIPS capabilities and preamble version
are in cache identity. JSON sanitization keeps structural metadata, hashes only
value strings, preserves non-string types, and fails closed for malformed input.
Terragrunt unit JSON collection/upload belongs P13; full changes/outputs remain P20.
P13 emits durable events and existing checks; P18 owns notification/inbox delivery.
P13b prepares public APIs for the P24c console, while P14 owns worker exec.

| Capture | Required behavior / implementation gate |
|---|---|
| C49/C54/C57/C192 | Recorded by #637; C49's real REST replay checks the approved V1 deviation in #645. Other handoffs remain #664/#640/#663 |
| C9 (policy part), C56 | Recorded by #643. #645 replays C56's Unix-second request bounds through real REST and verifies C9's deletion boundary with a PostgreSQL relation fixture; full C9 REST replay awaits #646's attachment APIs. Context/plugin remainder stays open with its owner |
| C46 | Real refusal recorded; maintainer-approved reason/label inferences in ADR 0009 unblock #652, without resolving the evidence question |
| C48 | Free-tier facts recorded; approved inference maps WORKFLOW_POLICIES to GIT_PUSH/TRIGGER evaluation, without a blanket CRUD gate; entitled-account evidence remains open |
| C51, C291 | New slug-ID reset and both rejection states recorded; approved owner-ID inference unblocks #649 while legacy evidence remains open. C291 replay awaits #650 |
| C47, C50 (LOGIN), C52 | #644 records root ACCESS refusal and server initialization READY → FAILED; LOGIN flag effects and TASK deny-before-creation remain unobserved. The maintainer's 2026-11-20 inference approval in ADR 0009 permits the accepted P13b contracts; evidence questions remain open |
| C53, C273 | #644 records sample independence, resource-value masking, non-admin capture refusal and actual page requests. C273 resolved; C53 cadence/TTL/cross-space/direct sample reads remain unobserved. The 2026-11-20 inference approval permits #661/#662's accepted retention/privacy contracts without claiming vendor parity |
| C55 module-version part | P17 registry triggers, not P13; no module event is fabricated to close the capture |
| C50 NOTIFICATION / INTENT | P18 / P25 execution, not a P13b LOGIN claim |

An inaccessible tier, legacy record or support-only fact leaves its evidence case
open. The maintainer on 2026-11-19 explicitly accepted ADR 0009's labelled
inferences for C46/C48/C51, lifting their implementation gates; other required
captures still block their affected behavior.
The P13 gate requires real PostgreSQL/storage/tools and the existing real-provider
vcs-provider-integration walkthrough; licence-less Bitbucket Data Center is the sole optional peer.
Research may proceed before a product gate. P13b product delivery follows P13 and
completed RBAC epic #235.

## P13b: Login, task and initialization policies, sampling and simulation

Decisions: [0009](../research/decisions/0009-policy-engine-opa.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0006](../research/decisions/0006-authentication-and-tokens.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0016](../research/decisions/0016-testing-and-acceptance.md).

**Depends on:** P13, P4b.

The policy types outside the run workflow, the `LOGIN_POLICIES` scheme, and
the tooling around evaluation: samples, captures, simulation and templates.
In Spacelift's console exactly one management strategy is in effect,
identity access management or login policy, the inactive one's settings
are kept, and login policies are listed on their own settings page; the
policies page creates only approval, push, plan, trigger, notification and
Intent policies. The 2026-11-17 survey listed 59 templates; C54 records
62 matching non-login templates on 2026-11-19
([32](../research/reference/32-spacelift-console-survey.md) section 3).

**Tasks**
1. The scheme: `authorizationScheme` and
   `accountUpdateAuthorizationScheme` (`MANAGED_USERS` or
   `LOGIN_POLICIES`), which revokes every session but the caller's and
   keeps the other scheme's bindings and policies untouched, so switching
   back restores them.
2. Login policies through `internal/access/internal/core/login`:
   authorization per account, after the organization has authenticated the
   member. The account's `LOGIN` policies, evaluated on its top space,
   admit or refuse the member and compute its roles when it enters the
   account, at session creation and API key exchange; `session_grants`,
   `deny_message` aggregation, and revocation of every session but the
   editor's on any change. A `LOGIN` policy outside the top space answers
   `422 validation-failed`. The accounts that admit a member are the
   entries of its account switcher, which is empty when none does. `access`
   evaluates them through `accessapi.LoginEvaluator`, a back edge that policies implements and
   `internal/app` sets after construction (`SetEvaluator`), adding no
   import ([declared graph](repo-layout.md#declared-graph)). Features:
   `policy/login.feature`, `authz/login_policy.feature`.
3. `TASK` and server-side `INITIALIZATION` types: live, evaluated, and
   created only through the API, as Spacelift's console does not offer them,
   each answer carrying a `Deprecation` header; `ACCESS` stays absent
   (C47). Features: `policy/task.feature`,
   `policy/initialization.feature`, `tiers/deprecation.feature`, where
   C52 now records server initialization READY → FAILED before worker
   preparation, with its exact denial note; #660 adds that missing machine edge.
   TASK deny-before-creation remains unobserved on the available account.
4. Sampling and captures: `policy_evaluations`, hourly sample budgets in
   `policy_sample_budgets`, sealed samples in `policy-inputs`. Operations:
   `policyEvaluationSample`, `policySearchEvaluationRecords`,
   `policySearchEvaluationRecordSuggestions`, `policyInputCaptures`,
   `policyInputCapture` (C53). A sample's input is readable by root space
   admins only, as Spacelift's console says, and the samples list filters
   by type: outcome, pull request and branch for push, run type and drift
   for plan, module and run type for notification
   ([32](../research/reference/32-spacelift-console-survey.md) section 16.1).
   Test: a sealing test that finds no input value in the object store.
   Feature: `policy/sampling.feature`.
5. Simulation and templates: `policySimulatev2`, with no receipt and no
   sample; `policyTemplate`, `searchPolicyTemplates` and
   `searchPolicyTemplatesSuggestions` from the MIT example library at a
   pinned commit, imported with decision 0009's rewrite of the package and
   the `spacelift` input paths. Test: `TestUnitPolicyLibrary` runs the
   library's 68 templates and 62 test files at
   `8e8894fbd4cefffa3c261746bcdd70ef9fbb53a8`. C54 records 62 matching
   non-login templates in the complete live catalogue (the earlier console
   survey listed 59), so
   `searchPolicyTemplates` serves the library less its login templates,
   which the corpus test still runs. Simulation takes an edited input and
   answers the whole decision document. Feature:
   `policy/simulation.feature`.
6. A policy's page in the console reads evaluations, samples and
   simulation through these operations alone: body, used-by and samples
   tabs, and a simulation panel; a notification policy has no used-by tab,
   as it is never attached. C273's 2026-11-19/20 browser traffic records
   GetPolicyForDetails for body/attachments, the evaluation/sample/search reads,
   and SimulatePolicyV2; no separate used-by query is invented.

**Exit criteria**
- The Policies tag (less its Intent attachments) meets decision 0016's
  evidence rule: every operation of tasks 1 and 3 to 5 has a
  `@case:success`, a `@case:denial` and a `@case:failure` scenario.
- A member whom one account's login policy admits and another's refuses
  enters only the first; a member no account admits gets a session that
  lists no account; switching the scheme back restores the bindings.
- C54 is recorded, with offline body/hash comparison and complete served-catalogue
  REST replay. Captures C47, C50, C52, C53 and C273 execute their implemented
  behavior through real services; the [P13b delivery audit](policy-workbench-delivery.md)
  retains upstream observations, approved inferences and intentional deviations. C48 executes its implemented management/attachment subset
  through real services; its [assertion handoff](../../test/fixtures/captures/policy-free-tier-management/README.md)
  retains the #650/#651/#654 workflow proof and unresolved entitled-account
  comparison. A passing subset does not satisfy the remaining workflow gate.
- `make gate` passes at 95% in total and 90% per package.

Both policy phase delivery gates require the maintainer's 2026-11-20 real
OPA/Rego acceptance matrix (#654 and #666): supported v0/v1 language forms,
recorded decisions and pinned corpus, defaults/conflicts, timeouts and limits,
isolated concurrent inputs/helpers/print, FIPS and forbidden built-ins. Assert
the committed workflow result, receipt/flag ownership and rollback through each
phase's actual APIs/workers and real services. The real-provider vcs-provider-integration remains
#655's independent requirement. Unit compilation or evaluator stubs do not
complete this gate; retain exact revision and passing CI evidence for the matrix.

## P14: Public worker pool, Kubernetes workers and signed runs

Decisions: [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0009](../research/decisions/0009-policy-engine-opa.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0016](../research/decisions/0016-testing-and-acceptance.md), [0020](../research/decisions/0020-reference-deployments-and-packaging.md).

**Depends on:** P13.

The optional operator-run public worker pool, managed Kubernetes workers and
signed-run admission retain the scope below. The complete [worker pool contract](worker-pool-contracts.md) and
[requirement/ownership matrix](worker-pool-contracts.json) specify every P14
behavior and the worker-hosting extension. [Reference observations](worker-pool-reference-observations.md)
contain nine actual read-only exchanges; they prove neither private execution
nor managed-cloud execution. The six named capture questions remain open.
The [delivery audit](worker-pool-delivery.md) records which requirements the
local real-dependency evidence delivers; the managed-cloud requirements stay
unproven until their hosting proof.

**Tasks**
1. Optional installation public worker pool with operator-only CSR/token lifecycle,
   stable ULID and the existing `/worker/v1` protocol. Runs fences organization
   `public-worker-slots` and lower account limits transactionally; excess waits.
   `publicWorkerPool.parallelism` is the account's effective nullable int64
   quota, null when unbounded, independently of physical worker capacity.
   Preserve public no-priority/no-scheduled/no-drift and final-image allowlist.
   Records DV-078. Workers owns pool/usage/default-image/configured-egress
   projections; runs owns visible queue/user search and suggestions. Explicit
   public selector read paths permit Free; private paths keep Business controls.
   Add the missing `defaultPublicWorkerPoolRunnerImage` and `outgoingIPAddresses`
   REST reads: the old claim that every operation already had a stub was false.
   Every served operation gets normal API/SDK success, 403 denial and failure,
   with operator/protocol credential classification. Feature:
   `workers/public_pool.feature`.
2. Agent-only `infraweave worker-controller` watches strict namespaced WorkerPool
   and Worker resources, owns deterministic slots/Pods with durable management
   identity, Lease leadership, resourceVersion fencing and finalizers. The
   `worker-pool-controller` role retains only SPACE_READ and pool create/update/
   delete; key reset is separately authorized. Preserve Docker and introduce
   streamed bounded workspace/verified-tool assets into Pod-local volumes,
   same-version bootstrap binary and separate 64-MiB in-memory stdin handoff.
   Runner images retain baked CLIs and signed explicit tool-version overrides.
   Define shared server-issued preparation deadlines, exact Pod recovery and
   signals; no privileged DinD, controller-host mounts or automatic re-execution.
   Ship `deploy/helm/infraweave-workers` and its CRDs. Feature:
   `workers/kubernetes.feature` (`@kubernetes`, real digest-pinned k3s).
3. `internal/agent/initpolicy`: complete versioned worker input, compile at
   startup, evaluate before source/restore and override tools, isolated bounded
   `exec` helpers using private argument/output frames, fail closed in the
   assignment's preparing state. Only worker initialization admits exec;
   server policies/simulation remain forbidden. Verify the bare server run JWT
   with its actual run subject/audience, independently of optional user-metadata
   signatures and stack/commit validation. Features: `runs/signed.feature` and
   `policy/worker_initialization.feature`.
4. Reuse existing workers `availableAt`, busy/drained/offline state and minute
   samples; complete authorized pool worker/busy/queue projections through
   domain API ports. Capacity is configured per pool; this adds no queue-driven
   cross-cloud autoscaler.
5. Implement the contract's exact ro_/wo_ phase exposures and typed portable
   mounts, including TASK and after_run, and vendor/runtime reporting only for
   implemented collectors. C66/C69 remain reference uncertainties rather than
   inferred parity. Preserve all operation evidence and secret-negative cases.
6. Pull only worker hosting forward from 0020: Terraform-managed EKS Auto Mode,
   AKS and GKE Standard, one worker chart, concurrent distinct stable pools
   across clusters/clouds, no cloud tier gate or silent fallback. Preserve
   worker-pools Free/private-worker-pools Business, private-workers 0/0/3 and
   public slots 1/2/2; a four-worker lab uses an explicit grant. Terraform
   provisioner, scoped controller management, pool protocol and run credentials
   stay distinct. The launchers' and the server's cloud identities wait for
   P27 task 1, the installation identities, and full server deployment for
   P27 task 4.
   Acceptance roots are `test/terraform/cloud/workers/{aws,azure,gcp}` using
   `infraweave-lab`'s ownership, evidence and cleanup lifecycle.

**Exit criteria**
- Every requirement in the ownership matrix has its executed proof, exact tested
  revision and owning domain; documenting the contract alone does not deliver it.
- An organization's full public quota waits across accounts while another
  organization proceeds; lower account ceilings and unbounded Enterprise/grant/
  billing-off projections retain catalogue semantics.
- Real Docker and k3s execution, recovery, policy deny/exec isolation, private
  argument/secret transport and every authenticated API classification pass.
- EKS/AKS/GKE hosting and simultaneous selected-pool execution pass with isolated
  Terraform state/owners and verified cloud teardown; a second owner survives.
- C21, C66, C67, C68, C69 and C292 replay to their actual recorded extent. Their
  unresolved reference-only portions remain explicit and cannot be replaced by
  synthetic fixtures or claimed as observed compatibility.
- Native/OS/configured lint/certified-FIPS checks remain; `make gate` passes at
  95% total and 90% per gated package. Skips/missing credentials are not proof.

## P15: Cloud integrations and OIDC federation

Decisions: [0006](../research/decisions/0006-authentication-and-tokens.md), [0013](../research/decisions/0013-secrets-at-rest.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md).

**Depends on:** P9.

AWS, Azure and GCP credentials for runs, the OIDC federation token in every
run and the discovery document cloud providers verify it against. Spacelift's
console takes one role ARN per AWS integration with a duration of 15
minutes up to the role's maximum (1 hour when the server assumes the role),
an optional region and session tagging; records Azure admin consent as an
explicit confirmation it does not verify; offers GCP as documentation only;
and shows the subject template's default
([32](../research/reference/32-spacelift-console-survey.md) section 5).

**Tasks**
1. Federation: the `federation` signing key, `GET
   /.well-known/openid-configuration` and `GET /.well-known/jwks`; the token
   with report 12's claims and scope table, injected as
   `INFRAWEAVE_OIDC_TOKEN` and `/mnt/workspace/infraweave.oidc` and refreshed
   in long runs; the subject template with `accountSetOIDCSubjectTemplate`
   and its validation, which is built ahead of the rest of this phase
   because P23's `oidcSubjectTemplate` reads it. Tests: golden claims and placeholders. Feature:
   `auth/oidc_federation.feature` (a Vault container's `jwt` auth accepts the
   token with `bound_claims` on `spacePath`). Records DV-016.
2. `internal/cloud` (flat domain): AWS integrations and attachments with the
   fixed external ID and `RoleSessionName` formats, the role trust check
   with decision 0022's matched text, and credentials either assumed by the
   server and handed over through `cloudapi.Credentials` or, when the
   integration says so, assumed on the worker by `internal/agent/cloudauth`
   with the run's OIDC token. Operations: `awsIntegrations`, `awsIntegration`,
   `awsIntegrationByName`, `awsIntegrationCreate`, `awsIntegrationUpdate`,
   `awsIntegrationDelete`, `awsIntegrationAttach`, `awsIntegrationDetach`,
   `awsIntegrationAttachmentUpdate`, `awsIntegrationAttachedStack`,
   `awsIntegrationExternalIdForStack`, `awsIntegrationsEnabled`,
   `attachableAwsIntegrationsInSpace`, `stackAttachableAwsIntegrations`,
   `installationAwsAccountId` (the reference's `spaceliftAwsAccountId`);
   the legacy
   `stackIntegrationAwsCreate` and `stackIntegrationAwsDelete` served and
   deprecated. STS fake in `internal/cloud/internal/aws/awsfake`.
3. Wiring ([domain wiring](#adding-a-domain)): `cloud`'s
   graph rule and shared-rule entries, its place after `state` in
   `domains.go` and the migration order, and its edges to `features`,
   `access` and `stacks`; attachments hold their stacks through
   `stacksapi`, with a stack guard and a purge.
   `internal/app` binds the `cloudapi.Credentials` back edge after
   construction for `runs` to read at handover
   ([declared graph](repo-layout.md#declared-graph)).
4. Azure and GCP: `azureIntegrations`, `azureIntegration`,
   `azureIntegrationByName`, `azureIntegrationCreate`,
   `azureIntegrationUpdate`, `azureIntegrationDelete`,
   `azureIntegrationAttach`, `azureIntegrationDetach`,
   `azureIntegrationAttachmentUpdate`, `azureIntegrationAttachedStack`,
   `azureIntegrationsEnabled`, `attachableAzureIntegrationsInSpace`,
   `stackAttachableAzureIntegrations` (the module reads land in P17), with
   the Entra applications created through the installation's one
   operator-registered application in `cloud.azure`, which owns them on
   every host, or `installation-unsupported` without one.
   The operator's application needs Microsoft Graph's
   `Application.ReadWrite.OwnedBy` application permission, granted by an
   admin of its tenant; azidentity's default credential chain finds its
   credential. GCP through the OIDC token only. `integrationsCount` is
   composed in `internal/app` from each domain's counter: `cloud` counts
   `aws` and `azure`, `vcs` counts `github`, `gitlab`, `bitbucketCloud`,
   `bitbucketDatacenter` and `azureDevOps`, and a kind no domain serves yet
   answers 0.
   `azureIntegrationConsentConfirm` and `azureIntegrationConsentClear`
   record and clear an admin's statement that consent was granted, which
   infraweave stores with its actor and time and never checks against
   Entra; both are audited.
5. Feature: `integrations/cloud.feature` (`@postgres`, `@tofu`, `@oidc`) with
   read and write attachments and the external ID suffix per run type.

Every credential path is built and proven here on the fakes and the
process target. Its live proofs on the `aws`, `azure` and `gcp` hosting
environments need the server's and the launchers' cloud identities and
one owner for the principals an installation creates, which
[P27 task 1](#p27-reference-deployments-and-packaging) builds; they run
once it lands, and the phase's delivery record follows them.

**Exit criteria**
- Cloud Integrations (less its Intent attachments) meets decision 0016's
  evidence rule.
- Captures C81 to C96 replay once recorded; until then the scenarios assert
  decision 0006's formats.
- `make gate` passes at 95% in total and 90% per package.

## P16: Scheduling, drift detection and stack dependencies

Decisions: [0011](../research/decisions/0011-persistent-work-queue.md), [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0022](../research/decisions/0022-api-errors-and-update-semantics.md).

**Depends on:** P10, P2c.

Scheduled runs, tasks and deletes, drift detection, and stack dependencies
with output references and external dependencies. In Spacelift's console,
schedules and dependencies are tabs of a stack rather than settings, every
schedule kind works on private workers only, and a dependant's run exists
from the moment its upstream run is created
([32](../research/reference/32-spacelift-console-survey.md) sections 16.4 and 16.5).

**Tasks**
1. `internal/schedules` (flat domain): `scheduled_jobs` with `next_fire_at`
   claimed by the cron ticker; missed firings coalesced. Operations:
   `stackScheduledRun`, `stackScheduledRunCreate`,
   `stackScheduledRunUpdate`, `stackScheduledRunDelete`,
   `stackScheduledTask`, `stackScheduledTaskCreate`,
   `stackScheduledTaskUpdate`, `stackScheduledTaskDelete`,
   `stackScheduledDelete`, `stackScheduledDeleteCreate`,
   `stackScheduledDeleteUpdate`, `stackScheduledDeleteDelete`. Tasks and
   runs fire on cron expressions with a timezone or once at a timestamp; a
   scheduled run takes an optional name and custom runtime configuration;
   a scheduled delete takes a timestamp and deletes or keeps resources,
   keeping them by default. A schedule on a stack of the public worker pool is
   accepted, and its firings create no run while the stack stays there.
   Records DV-090.
2. Wiring ([domain wiring](#adding-a-domain)):
   `schedules`' graph rule and shared-rule entries, its place after `vcs`
   in `domains.go` and the migration order, and its edges to `features`,
   `access`, `stacks` and `runs`, holding their stacks through `stacksapi`
   with a stack guard and a purge; scheduled
   and drift runs start through `runsapi.Runs`
   ([declared graph](repo-layout.md#declared-graph)).
3. Drift detection: `drift_detection` rows, drift runs at priority levels 6 and 7 on
   private pools, each pool's drift run limits enforced in the claim
   (the console's pool form reveals the limit behind a switch, C274); one
   or more cron expressions and a timezone; reconcile and ignore state,
   both off by default. A drift run plans as a proposed run does, and
   `internal/iac/plan` reads its plan's `resource_drift`, each resource
   changed outside the tool, beside `resource_changes`; a refresh-only
   plan, which has no `resource_changes`, is never run
   ([33 section 6.3](../research/reference/33-vendor-tool-documents.md#63-drift-refresh-only-targeted-and-destroy-plans)).
   Its `iactest` cases read `plan-drift.json` and `plan-refresh-only.json`
   of `test/fixtures/vendor-documents/{terraform,opentofu}`. Drift flags:
   a drift run's finish records, in `runs`' `stack_drift` and
   `stack_drifted_resources`, the stack's detecting run and each address
   its plan's `resource_changes` would change, anything but a no-op or a
   read, with the time drift was first detected on it (C307, C315); a
   drift run whose plan changes nothing, a tracked run that finishes,
   a reconciliation run among them, and a destroy run each clear every
   mark (C314, C319), and a drift run that fails or leaves no readable
   plan keeps them (C317). `Stack.isDrifted` and `driftDetectedBy` read
   them through `stacksapi.StackStatus`, the run changes view lists a
   drift run's planned changes in the `DRIFT` phase alone and sets
   `ManagedEntityV2.drifted` (C316), and `runsapi.DriftedResources`
   serves the marks to P22. The same set decides `drift_detected` and
   the reconciliation run: a drift run that marks anything raises the
   event, naming those resources, and with reconcile creates the run
   (C320). A schedule on a stack that uses the public
   worker pool creates no run on Spacelift (C318).
   Operations:
   `stackIntegrationDriftDetectionCreate`,
   `stackIntegrationDriftDetectionUpdate`,
   `stackIntegrationDriftDetectionDelete`.
4. `internal/stacks/internal/dependency`: the dependency DAG with cycle
   rejection and references to outputs. Operations: `stackDependency`,
   `stackDependencyCreate`, `stackDependencyUpdate`,
   `stackDependencyDelete`, `stackDependenciesCreateInBatch`,
   `stackDependenciesAddReference`, `stackDependenciesAddReferences`,
   `stackDependenciesUpdateReference`, `stackDependenciesUpdateReferences`,
   `stackDependenciesDeleteReference`,
   `stackDependenciesDeleteReferences`. A dependency triggers always or only
   when a referenced output changes, and each reference has its own
   trigger-always switch; a referenced value reaches the dependant's
   environment at handover, shown as computed with its source stack, and
   not the plan policy input's `runtime_config.environment`. An output
   reference may carry an
   expression over `value` and `outputs`, evaluated in `serve` at the
   downstream run's handover, which reads the upstream outputs through
   `stateapi.Versions`, a back edge that `internal/app` sets after
   construction (`SetVersions`); its scenario joins
   `expressions/deploy.feature`. Records DV-107.
5. `internal/runs/internal/core/dependencies`: a dependant's run is created
   in the transaction that creates its upstream's run, on the dependant's
   tracked commit, with `triggered_by` `dependencies/<stack>` and `trigger`
   naming the upstream run and stack; it waits in `QUEUED` with a history
   entry naming the upstream run and its state, and plans once the upstream
   finishes, with the new output values. Skipping on unchanged outputs,
   `SKIPPED` on upstream failure; external dependencies with
   `runExternalDependencyMarkAsCompleted`.
6. Features:
   - `runs/scheduled_runs.feature`: each schedule kind fires on a private
     pool, and a public-pool stack's schedule creates no run;
   - `runs/missed_firings.feature`;
   - `runs/drift_detection.feature`: drift found, reconciled and ignored
     by state; the stack and the drifted resource marked, and the marks
     cleared by a reconciliation and by a drift run that finds none;
   - `stacks/dependencies.feature`: one commit to both stacks runs the
     dependant after the upstream with the new output; a commit to the
     upstream alone creates the dependant's run with the upstream's.

**Exit criteria**
- Drift Detection and the schedule and dependency operations of the Stacks
  tag meet decision 0016's evidence rule.
- Two instances fire each scheduled time once.
- Captures C38, C151, C153 to C168, C274, C288, C290 and C307 replay once
  recorded; C278, the stack pages Spacelift's console shows for schedules,
  drift detection and dependencies, is settled
  ([32](../research/reference/32-spacelift-console-survey.md) section 16.5).
- `make gate` passes at 95% in total and 90% per package.

## P17: Module registry

Decisions: [0014](../research/decisions/0014-module-and-provider-registry.md), [0012](../research/decisions/0012-vcs-integration-model.md), [0006](../research/decisions/0006-authentication-and-tokens.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0009](../research/decisions/0009-policy-engine-opa.md).

**Depends on:** P13, P15.

Private modules from VCS, versioned and tested by runs, served through the
Terraform module registry protocol and `terraform login`. Spacelift's
console creates a module at the wizard's details step, numbers versions
from `module_version` in `.spacelift/config.yml`, which infraweave reads as
`.infraweave/config.yml` (DV-102), and tests each with runs that need no
confirmation
([32](../research/reference/32-spacelift-console-survey.md) section 16.6).

**Tasks**
1. `internal/registry` (hexagon) with modules, versions and test cases;
   archives built once per version into `modules`, from a server-side Git
   fetch of the version's commit
   ([0014](../research/decisions/0014-module-and-provider-registry.md#module-protocol)).
   Operations: `modules`,
   `module`, `moduleCreate`, `moduleUpdateV2`, `moduleDelete`,
   `moduleDisable`, `moduleEnable`, `modulePublish`, `moduleRun`,
   `moduleRunsInRange`, `moduleVersion`, `moduleVersionFind`,
   `moduleVersions`, `moduleVersionsCount`, `moduleSearchModuleVersions`,
   `moduleSearchModuleVersionsSuggestions`, `versionCreate`,
   `versionDelete`, `versionAnnotate`, `versionTrigger`, `versionYank`,
   `versionProposeLocalWorkspace`, `versionPush`, `searchModules`,
   `searchModulesSuggestions`, `moduleConfigElement`,
   `moduleAttachableContexts`, `moduleAttachablePolicies`,
   `moduleAttachableVcsIntegrations`, `moduleAttachableWorkerPools`,
   `modulePolicyAttachment`, `moduleAttachableAwsIntegrations`,
   `moduleAttachableAzureIntegrations`. A module's source takes the
   fields Spacelift's console asks first: space, provider, repository,
   branch, project root and sparse checkout paths
   ([32](../research/reference/32-spacelift-console-survey.md) section 8),
   then a name whose ID is `terraform-<provider>-<name>`, the provider
   inferred from a `terraform-<provider>-<name>` repository, given, or
   `default` when only the name is given; the API's defaults are
   `TERRAFORM_FOSS` as the workflow tool and no deletion protection, and the
   console's wizard presets OpenTofu and deletion protection; `versionYank` is the console's "mark as bad".
2. Wiring ([domain wiring](#adding-a-domain)): `registry`'s
   graph rule and shared-rule entries, `core-not-adapters` included, its
   place after `cloud` in `domains.go` and the migration order, and its
   edges to `features`, `access`, `workers`, `stacks`, `configuration`,
   `policies`, `runs` and `cloud`. A module's configuration elements and its
   context, policy and cloud integration attachments are `registry`'s rows,
   with foreign keys to `modules`. An attach, a detach or a configuration
   write that names a module reaches `configuration`, `policies` or `cloud`,
   which hands it to `registry` through `configurationapi.ModuleAttachments`,
   `policiesapi.ModuleAttachments` or `cloudapi.ModuleAttachments`, back
   edges `registry` implements; the owning domain holds the context, policy
   or integration locked in that transaction, and its delete removes the
   module's rows through the same port. A module holds its VCS
   integration's ID as a plain column, as a stack does, and `vcs` serves
   `moduleAttachableVcsIntegrations` over `registryapi`. The waiting
   `vcs`→`registry` edge lands here too: `vcs` routes pushes on a module's
   repository to `registryapi.Modules`, and implements
   `registryapi.ModuleSources`, the back edge through which `registry`
   resolves a ref, reads a file and fetches a commit's tree with Git on the
   server ([declared graph](repo-layout.md#declared-graph)).
3. Sharing: `moduleShare`, `sharedModulesV2`, reads through shared spaces.
   A share is the one exception to account isolation, and only between
   accounts of the same organization: a share naming an account of another
   organization answers `422 validation-failed`. It exposes the module's
   fields and version downloads only, needs `module-sharing` in both
   accounts' entitlement, and its revocation hides the module while runs in
   flight finish. Records DV-112.
4. Protocol in `internal/registry/internal/adapters/protocol`:
   `/.well-known/terraform.json`, `/registry/modules/v1/...` versions and
   download with signed `X-Terraform-Get`, lenient version segments, the
   documented answers for unauthenticated callers, as hand-written chi
   routes ([0004](../research/decisions/0004-repository-architecture.md))
   described by `api/src/registry/` bundled to `api/registry.openapi.yaml`
   for the contract tests ([0014](../research/decisions/0014-module-and-provider-registry.md));
   `internal/app/discovery.go` assembles the discovery document from each
   domain's contribution. `login.v1` (`/terraform-login`,
   `POST /terraform/token`) in `access`, with a page that asks the member
   ([0006](../research/decisions/0006-authentication-and-tokens.md#terraform-login)). Tests:
   `TestUnitVersionNumberRules`, `TestUnitVersionSegmentParse`. Records
   DV-052. The runner merges the in-run token, live from
   `INITIALIZING`, into the run's `~/.terraformrc` and sets
   `TG_TF_REGISTRY_TOKEN` to it on every run, so `tfr://` sources resolve
   ([20 section 6.4](../research/reference/20-vendors.md#64-state-workspaces-and-caching)).
5. Versions from the tracked branch: a push creates the version that
   `module_version` in the commit's `.infraweave/config.yml` names, or
   `0.1.0` when the file names none, whenever no `PENDING` or `ACTIVE`
   version holds that number, and creates nothing and reports nothing when
   one does; a push that changes only files outside the module's project
   root creates none; a tag push creates none unless a push policy releases
   one (C293, C352); `versionCreate` without a number
   takes it the same way from the file at the branch head; a number that a
   `PENDING` or `ACTIVE` version holds is refused, naming the number and
   the request's commit, and no other ordering rule applies. Test cases as `TESTING` runs created through
   `runsapi`. A run belongs to a stack or a module, so `runs` holds
   `module_id` beside an optional `stack_id`, exactly one set, and
   `runsapi.CreateRequest` names the module. The runs carry the module's
   configuration elements, since `runs` cannot read `registry`: `QUEUED`, `INITIALIZING`, `PLANNING`, `APPLYING`,
   `DESTROYING`, `FINISHED`, with no confirmation; the module's plan,
   approval and initialization policies are evaluated on them, and a plan
   policy's warning does not hold one; negative cases included. A test case runs the module's code through
   plan, apply and destroy, as Spacelift's do; the tools' own `test -json`
   stream, `test_run` statuses and a closing `test_summary`, is recorded
   in `test/fixtures/vendor-documents/{terraform,opentofu}/test.jsonl`
   ([33 section 6.7](../research/reference/33-vendor-tool-documents.md#67-validation-and-tests)) for a step that
   runs a module's `*.tftest.hcl`. Each version state change appends a
   typed `module_version` event to the outbox, and a version that becomes
   `ACTIVE` evaluates the module's trigger policies; P18 adds the
   notification kind that reads the event.
6. Features: `registry/protocol.feature`, `registry/modules.feature`
   (`@vcs`, `@terraform`, `@tofu`): a push creates the version its file
   names and runs its test case, a push whose number is held creates none,
   and a number that a `PENDING` or `ACTIVE` version holds is refused.

**Exit criteria**
- Modules meets decision 0016's evidence rule; `terraform init` and
  `tofu init` resolve a module through an API key token.
- A module shared with another account of the organization resolves there,
  a share to an account of another organization answers
  `422 validation-failed`, and a revoked share stops new downloads.
- Captures C130, C132 and C133 are answered by observation of live
  Spacelift, C33 by observation for a module that names a runner image,
  C129 by Spacelift's documentation, and C277, the wizard's steps, is
  settled. C131 (`versionPush`) is observed, C134 (a US account's host) is
  decision 0014's rule, and a push policy on a module (C352) is accepted as
  unobtainable. C293 (a tag releases no version) is observed. C55
  (a trigger policy's evaluation on a release) is an open observation of live
  Spacelift: it is recorded, or accepted by the maintainer as
  unobtainable, before the work it gates merges. The input C55 asks about,
  `queued_runs` included, is documented.
- `make gate` passes at 95% in total and 90% per package.

C55's module-version capture belongs to P17's trigger input, which follows
Spacelift's documentation; run-only P13 captures do not resolve it.

## P17b: Provider registry and GPG keys

Decisions: [0014](../research/decisions/0014-module-and-provider-registry.md), [0005](../research/decisions/0005-persistence-postgresql.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0016](../research/decisions/0016-testing-and-acceptance.md).

**Depends on:** P17.

Private Terraform providers published from GoReleaser-shaped archives,
signed with the account's registered GPG keys and served through the
provider registry protocol. Spacelift's console creates a provider and
registers a key, and leaves every version operation to the API and its
clients ([32](../research/reference/32-spacelift-console-survey.md)
section 8), so the version flow is proven through `pkg/sdk` and
`terraform init`.

**Tasks**
1. Providers in `internal/registry/internal/core/provider`: `type` is the
   provider's ID, unique in the account and matching `^[a-z0-9]+$`, as the
   console requires (report 15 says letters only; report 32 shows digits
   too); a provider belongs to a space and starts private, and only
   `terraformProviderSetVisibility` makes it public or private again.
   Operations: `terraformProviders`, `terraformProvider`,
   `terraformProviderCreate`, `terraformProviderUpdate`,
   `terraformProviderDelete`, `terraformProviderSetVisibility`,
   `providers`, `providersInSpace` (the VCS providers usable in the account
   or a space). They belong to the feature `terraform-providers`, at Free.
   Records DV-053.
2. Versions with decision 0014's state machine and checksums:
   `terraformProviderVersion`, `terraformProviderVersionCreate` (gated by
   `terraform-provider-registry` before any lookup or validation; presigned
   `SHA256SUMS` and `SHA256SUMS.sig` uploads bound to their declared sizes
   and checksums, DV-147), `terraformProviderVersionRegisterPlatformV2` (idempotent per
   OS and architecture), `terraformProviderVersionPublish` (`409
   invalid-state` while a file is missing or mismatched),
   `terraformProviderVersionRevoke`, `terraformProviderVersionDelete`,
   `terraformProviderVersionUpdate`, `terraformProviderVersionVerify`
   (`verifiedAt` or `verificationFailure`, never a status change) and
   `terraformProviderVersionUploadDocs` (decision 0014's path table,
   C137). Tests: `TestUnitVerifyProviderVersion`,
   `TestUnitProviderVersionTransitions`, `TestUnitDocsClassification`.
3. GPG keys, account-wide with no space, managed by account admins only:
   `gpgKeys`, `gpgKeyCreate` (an armoured private key answers `422
   validation-failed`, DV-146; a key already registered, revoked or not,
   and a name in use answer `409 already-exists`), `gpgKeyUpdate`
   (replaces the description, clearing it when none is given),
   `gpgKeyRevoke` (refused for a revoked key); a key is never deleted, and
   the GPG key operations belong to the feature `gpg-keys`, at Free.
   Test: `TestUnitGPGKeyRejectsPrivateKey`.
4. Provider protocol in `internal/registry/internal/adapters/protocol`:
   `providers.v1` in the discovery document,
   `/registry/providers/v1/<namespace>/<type>/versions` and the download
   metadata with `signing_keys`, public providers answered without
   credentials (C135), and `/registry/files/{token}/{name}` in `proxy` mode,
   described in `api/src/registry/`.
5. Features: `registry/providers.feature` (`@terraform`, `@tofu`): a
   provider built and signed with a test key in the scenario is created,
   versioned, uploaded through `pkg/sdk`, published, installed by
   `terraform init` and `tofu init` with an API key token, made public and
   installed without one, revoked and refused afterwards; and
   `registry/gpg_keys.feature`.

**Exit criteria**
- Terraform Providers and GPG Keys meet decision 0016's evidence rule:
  every operation of tasks 1 to 3 has a `@case:success`, a `@case:denial`
  and a `@case:failure` scenario.
- `terraform init` and `tofu init` install a published provider and refuse
  a revoked version.
- C135 is observed on live Spacelift. C136 to C138 need a tier that creates
  a provider version, and the maintainer accepts them as unobtainable:
  decision 0014's own choices stand.
- `make gate` passes at 95% in total and 90% per package.

## API completeness of finished phases

A finished phase serves every endpoint, field, enum value and permission
Spacelift has for it. `make verify-parity` holds that: it compares members
as well as routes, and refuses an endpoint without a handler and a response
field no code fills. A gap it accepts names a later phase, a deviation, a
supersession or Spacelift's own deprecation in
[`api/parity-baseline.deploy.json`](../../api/parity-baseline.deploy.json)
([0016](../research/decisions/0016-testing-and-acceptance.md)).
Marking a phase Done therefore needs its gaps closed. A schema change edits the
table's `CREATE TABLE`, as no installation has data to keep
([0005](../research/decisions/0005-persistence-postgresql.md)).

| Ticket | Phases | What it covers |
|---|---|---|
| [#1984](https://github.com/weaveplatform/infraweave/issues/1984) | P5, P15, P17 | A stack's and a module's attached cloud integrations, state times, destroy runs, resolved versions and features |
| [#1985](https://github.com/weaveplatform/infraweave/issues/1985) | P7, P10 | A run's neighbours, commits, expiry, confirm blocker and `deletesStack` |
| [#1986](https://github.com/weaveplatform/infraweave/issues/1986) | P3b | The person, managed user and group fields |
| [#1987](https://github.com/weaveplatform/infraweave/issues/1987) | P4b, P6, P15, P16 | The narrow dependency, configuration and Azure consent actions |
| [#1988](https://github.com/weaveplatform/infraweave/issues/1988) | P12b, P13 | Plan policies' `info`, a policy's template, and the policies that decided an ignored trigger |
| [#1989](https://github.com/weaveplatform/infraweave/issues/1989) | P12, P14 | GitHub's `triggerRunPerCommit`, a created App's `customInput`, and `outgoingIPv6CIDRs` |
| [#1990](https://github.com/weaveplatform/infraweave/issues/1990) | P3c, P4b, P5, P13, P17 | The policy actions, OpenTofu's `lockfileReadonly`, and why a preview is unavailable |
| [#1991](https://github.com/weaveplatform/infraweave/issues/1991) | P1c | The parity check over fields, enum values and handlers |

## P18: Notifications, webhooks, Slack and event streams

Decisions: [0015](../research/decisions/0015-events-notifications-webhooks-audit.md), [0009](../research/decisions/0009-policy-engine-opa.md), [0013](../research/decisions/0013-secrets-at-rest.md), [0011](../research/decisions/0011-persistent-work-queue.md).

**Depends on:** P13.

P12b builds `internal/events`, its `run_updated` fan-out, `event_deliveries`
and Commit checks sink. P18 extends that foundation to inbox, notification
policy routes, HTTP webhooks, Slack, Teams, pull request notifications and
server-sent-event streams. The audit trail's search and shipper follow in
P18b; every domain already writes audit entries through
`internal/platform/audit` in its change's transaction. The Flows engine
(P18c) adds its own consumer of the same fan-out.

ref: [0015](../research/decisions/0015-events-notifications-webhooks-audit.md).

**Tasks**
1. Extend P12b's `internal/events` hexagon with `events.deliver`, the other
   sinks and event kinds, and notification-policy selection by space.
   Add `internal_error` and `worker_usage`, the last computed from P8's
   `worker_pool_samples` through `workers/api`, and the notification input
   for P17's `module_version` event. An `internal_error` that a delivery
   or a notification policy caused reaches the inbox only. Records DV-059,
   DV-156 and DV-157.
   Tests: `TestUnitPolicySelection`, `TestUnitGroupingKey`,
   `TestUnitNotificationInputConformsToContract`.
2. Extend P12b's graph rule, shared rules, domain wiring and migration
   order with edges to `features`, `access`, `workers`, `stacks`,
   `policies` and `registry`; retain its edges to `runs` and `vcs`. P12b places `events`
   after `vcs`; P16 keeps `schedules` after `vcs`, between `vcs` and
   `events`. Stack webhooks hold their stacks through `stacksapi`, and
   `worker_usage` reads samples through `workersapi`.

   ref: [domain wiring](#adding-a-domain), [declared graph](repo-layout.md#declared-graph).
3. HTTP delivery: signatures, secret headers, rule headers, timeouts, no
   redirects, retries with `retryOnFailure`, auto-disable after ten
   failures, the egress guard, delivery bodies in `deliveries`. Operations:
   `namedWebhooksIntegrationCreate`, `namedWebhooksIntegration`,
   `namedWebhooksIntegrationUpdate`, `namedWebhooksIntegrationDelete`,
   `namedWebhooksIntegrationSetHeaders`,
   `namedWebhooksIntegrationDeleteHeaders`,
   `namedWebhooksIntegrationDeliveries`,
   `namedWebhooksIntegrationDeliveryDetails`,
   `searchNamedWebhooksIntegrations`,
   `searchNamedWebhooksIntegrationsSuggestions`, and per-stack
   `webhooksIntegrationCreate`, `webhooksIntegrationUpdate`,
   `webhooksIntegrationPatch`, `webhooksIntegrationDelete`, and a stack's
   `integrations.webhook` with its deliveries and their details. Tests: `TestUnitSignature`,
   `TestUnitHeaderPrecedence`, `TestUnitRetrySchedule`,
   `TestUnitAutoDisable`. The SHA-1 header is left out with
   `events.webhooks.fips: true` and under `fips140=only`. Records DV-056
   to DV-058, DV-155, DV-160 and DV-161.
4. Inbox: `searchNotifications`, `searchNotificationsSuggestions`,
   `notificationCount`, `dismissNotifications`,
   `dismissNotificationGroup`, `dismissAllNotifications`.
5. Slack and Teams, each with an app per account and an optional
   installation default: `slackAppConfig`, `slackAppConfigSet`,
   `slackAppConfigDelete`, `slackAppManifest`, `slackIntegration`,
   `slackOauthRedirect`, `isGovSlackAvailable` (whether the
   installation holds GovSlack app credentials, report 19);
   `teamsAppConfig`, `teamsAppConfigSet`, `teamsAppConfigDelete`,
   `teamsAppPackage`, `teamsIntegration`, `teamsConnectCodeCreate`. One run
   message model that both render, edited per run with
   `last_state_version`; one chat action service for the commands and
   buttons of both; the `teams` notification rule and login input; a chi
   fake of each service. Channel access rules for both on managed user
   groups: `managedUserGroupIntegrations`,
   `managedUserGroupIntegration`, `managedUserGroupIntegrationCreate`,
   `managedUserGroupIntegrationUpdate`,
   `managedUserGroupIntegrationDelete`; a managed user's `teamsUserID`.
   Records DV-151 to DV-154, DV-158, DV-159, DV-162 and DV-163. Pull request comments from
   notification policy `pull_request` rules through P12b's `Comments`.
6. Notification text: every string a notification policy returns, and
   every default message, is a text template over `event` and
   `logs(phase)` ([0024](../research/decisions/0024-expression-language.md)), rendered in the delivery job. Tests:
   `TestUnitMessageTemplates`. The option `notification-policies` gates
   policy `type: NOTIFICATION`. Records DV-097.
7. Streams ([0015](../research/decisions/0015-events-notifications-webhooks-audit.md)): run logs, run state and worker pool queue
   streams with `Last-Event-ID` resume, `reset` past retention, the
   per-identity limit and `end` on shutdown, woken by `infraweave_events`
   and `infraweave_logs`; polling stays. Records DV-095.
8. Features: `events/webhooks.feature`, `events/notifications.feature`,
   `events/slack.feature`, `events/teams.feature`,
   `events/chat_access.feature`, `events/streams.feature`, and the notification
   scenario of `expressions/deploy.feature`.

**Exit criteria**
- Notifications, Webhooks, Slack, OAuth and the group integrations of
  Managed Users meet decision 0016's evidence rule.
- A delivery survives a node stopped mid-delivery and arrives at least once
  with a stable `X-Infraweave-Delivery`.
- One scenario passes on Slack and on Teams: connect, grant a channel,
  subscribe, follow a run in one message, confirm, and be refused once the
  grant is gone.
- `make gate` passes at 95% in total and 90% per package.

## P18b: Audit trail and observability

Decisions: [0015](../research/decisions/0015-events-notifications-webhooks-audit.md), [0017](../research/decisions/0017-observability-and-health.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md).

**Depends on:** P18.

The audit trail with its ordered webhook, usage reporting from infraweave's
own records, and the metrics and traces operators run infraweave with.

**Tasks**
1. Audit: `x-infraweave-audit-action` on every mutating operation and an
   `internal/platform/audit` `Record` call in each, in the change's own
   transaction, write-only fields as `SecretSHA` under
   `DeriveKey("audit-secret-sha")`; the trail's search, retention and
   ordered shipper in the events domain; the
   organization's trail in `organization_audit_trail_entries`, keyed by
   organization
   ([0015](../research/decisions/0015-events-notifications-webhooks-audit.md)).
   Operations: `searchAuditTrailEntries`, `searchAuditTrailEntriesSuggestions`,
   `auditTrailSetWebhook` (with `webhook-verification-failed`),
   `auditTrailWebhook`, `auditTrailDeleteWebhook`,
   `auditTrailWebhookSetHeaders`, `auditTrailWebhookDeleteHeaders`,
   `auditTrailRetentionDays`, and the audit trail destinations:
   `auditTrailDestinations`, `auditTrailDestinationCreate`,
   `auditTrailDestinationUpdate`, `auditTrailDestinationDelete`,
   `auditTrailDestinationPause`, `auditTrailDestinationResume` and
   `auditTrailDestinationTest`. Entries record callers' mutations only, with
   `actor.username` `<source>::<identity>`: runs that a push, dependency,
   trigger policy or schedule creates, state changes, policy evaluations,
   versions a push creates and attachments removed with their stack record
   none. The search pages 50 entries by
   cursor, newest first, filtered by action, affected and related resource
   type and ID, event type, username and time range; retention defaults to
   30 days, which C279 settles, the console's 14 days being its default
   range ([32](../research/reference/32-spacelift-console-survey.md) sections 9 and 16.9).
   Destinations follow decision 0015's own section on them (C402). Organization
   admins list their trail with `organizationAuditTrailEntries`.
   Test: `TestUnitAuditActionsCoverMutations`. Features:
   `events/audit_search.feature`; `events/audit_webhook.feature`: ordered
   shipping across a receiver that fails three times, and `includeRuns`
   adding run state changes to the webhook and never to the search (C182);
   `events/audit_destinations.feature`; and in the `runs` features a run's
   trigger, confirm, review, discard, retry and targeted replan recorded and
   a push-created run recording none. Records DV-164.
2. Usage: `usage` and the usage CSV from a trailing 30-day window of run
   records and P8's `worker_pool_samples`, private workers only for the
   worker aspect, run minutes split by private and public workers and
   grouped by run type or state (C280); `runMinutesUsage`; the
   `worker_usage` event at 60% of the configured limit. The `Organization`
   tag's usage gains the same figures per account, so organization admins
   see run and worker usage across accounts without any account's data.
   `billableUsage` and `billableLimit` answer `installation-unsupported`, and
   `WorkerUsage` gains its daily points and concurrency percentiles. Feature:
   `platform/usage.feature`. Test: `TestUnitRunMinutes`.
   Records DV-059.
3. Metrics in `internal/platform/observe`: the OpenTelemetry metric API,
   `/metrics` on the admin listener, infraweave's own instruments, among
   them `integrity.orphans`' counts per held column as a gauge, and
   `/metrics/accounts` with the exporter's series under the `infraweave_`
   prefix and with `account` and `organization` labels.
   Tests: `TestUnitAccountCollectors`, `TestUnitAccountMetricNames`.
   Feature: `platform/observability_metrics.feature`. Records DV-060, DV-061.
4. Traces: OTLP export, sampling, spans for HTTP, pgx, object storage,
   jobs and policy evaluations; trace context carried into runs and the
   runner's state and hook spans; `runTraceSpans` reads a run's spans.
   Features: `platform/observability_tracing.feature`,
   `runs/trace_spans.feature`.
   Records DV-063, DV-064.
5. Run diagnostics from the run's traces: `runWorkerMetrics`, each
   state's, hook's, resource's and provider's duration against the
   stack's finished tracked runs, with the run's `workerFindings` and
   `observabilityStatus`. Test: `TestUnitRunWorkerMetrics`.
   Feature: `runs/run_diagnostics.feature`. Records DV-166.
6. Platform health
   ([0017](../research/decisions/0017-observability-and-health.md#platform-health)):
   every outgoing dependency measured through one client layer; `health` on
   each integration and one inbox notice when it starts failing; workers'
   versions, hosts and resources on the API, and metrics from the launcher
   and the worker controller; runtime, database, object storage and job
   metrics; the missing health checks and `installationStatus` on the
   operator API; logs over OTLP, exemplars and profiling; and a dashboard,
   alert rules and a collector configuration in
   [`deploy/monitoring`](monitoring.md). Delivered by #2121 to
   #2132. Test: `TestUnitMonitoringFilesMatchInstruments`.
   Features: `platform/observability_dependencies.feature`,
   `platform/integration_health.feature`, `workers/worker_health.feature`,
   `workers/worker_metrics.feature`,
   `workers/worker_controller_metrics.feature`,
   `platform/installation_status.feature` and `platform/observability_logs.feature`. Records DV-165.

**Exit criteria**
- Audit Trail meets decision 0016's evidence rule, and every mutating
  operation in `api/api.openapi.yaml` carries an audit action.
- One trace ID spans a run's API request, its job, the runner's states and
  its commands' environment.
- `runWorkerMetrics` meets decision 0016's evidence rule.
- With one VCS provider failing, the metrics, the integration's `health`, the
  account's inbox and the shipped alert all say so, and all but the inbox
  entry clear when it recovers.
- `installationStatus` names every running process, its version and its
  failing checks.
- Captures C180 to C183 and C280 replay once recorded; C184 and C279 are
  settled.
- `make gate` passes at 95% in total and 90% per package.

## P18c: Flows engine and API

Decisions: [0018](../research/decisions/0018-flows-runtime.md), [0015](../research/decisions/0015-events-notifications-webhooks-audit.md), [0024](../research/decisions/0024-expression-language.md), [0011](../research/decisions/0011-persistent-work-queue.md), [0005](../research/decisions/0005-persistence-postgresql.md), [0013](../research/decisions/0013-secrets-at-rest.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md).

**Depends on:** P18, P4b, P10, P1d.

Flows, built on Deploy's events and belonging to the account: projects,
flows, blocks, events, invocations and timers on the work queue, with
Deploy events reaching trigger blocks through the fan-out of P18 and every
expression in CEL.

**Tasks**
1. `internal/flows` (hexagon) with the `flows` PostgreSQL schema and its
   own migration stream, UUIDv7 identifiers; Flows belongs to the account,
   which takes the place of Spacelift Flows' organization, so projects,
   apps and agent pools are the account's; `flows_memberships`, a personal
   sandbox per member on
   first request, sealed `flows_secrets`, named expressions, data tables
   and KV with locks; event bodies above 256 KiB in object storage under
   `flows/events/`. Records DV-065.
2. Wiring ([domain wiring](#adding-a-domain)): `flows`'
   graph rule and shared-rule entries, `core-not-adapters` included, its
   place last before `expressions` in `domains.go` and the migration order,
   and its edges to `features`, `access`, `stacks` and `runs`, with
   `flows_projects.account_id` referencing `access`' accounts. The
   `templates` edge lands here if P21 has landed, and with P21 otherwise
   ([declared graph](repo-layout.md#declared-graph)).
3. The Flows reference, `api/reference/spacelift-flows/`, comes from
   [P1d](#p1d-flows-specification-reference); the Flows families are
   scaffolded from its tags.
4. The Flows operations in the served document: `api/src/api/` fragments
   under `/api/v1/flows/...`, tagged `Flows Projects`, `Flows Apps`,
   `Flows Data Tables` and the other `Flows `-prefixed tags, bundled into
   `api/api.openapi.yaml` and served through `internal/platform/gen/api`
   and `pkg/client/api`, which `pkg/sdk` wraps; the operations of report 23
   and the Flows reference, each carrying the feature
   (`flows-engine`, `flows-data-tables`, `flows-forms` or
   `flows-mcp-tools`) that gates it. The operations no public client
   reaches (invocations and event trees, retry and re-emit, members, teams,
   service accounts and API keys, agent pools, registry subscriptions,
   OIDC, audit and OTLP export) are designed from the docs and decision
   0018's data model and carry `x-upstream: none`. The four project roles,
   and the account admin in place of Spacelift Flows' organization admin,
   are enforced in the handlers. Each operation that lands leaves
   `api/parity-baseline.flows.json` in the same pull request, so
   `TestUnitFlowsParity` holds the baseline to what is still missing; the
   five test-scenario operations stay in it until PD-16 is decided.
   Records DV-069.
5. The engine on the `flows` logical queue: `flows.deliver`, `flows.timer`,
   `flows.lifecycle` and `flows.invocation.status` jobs, effects committed
   with the delivery, schedules through the cron ticker, limits and
   retention. Tests: `TestUnitFlowsDelivery`,
   `TestUnitFlowsInvocationStatus`, `TestUnitFlowsLimits`,
   `TestUnitFlowsDefinitionParse`.
6. One event model: a fan-out consumer inside `internal/flows` treats
   every enabled Deploy trigger block whose filter matches as a target and
   inserts the root `flow_events` row in the fan-out's transaction, so
   `events` never imports `flows`; `flows.event` feeds the
   `GET /api/v1/flows/flows/{flowId}/events/stream` stream and the audit trail
   under the `flows.` prefix. Input and static configuration, output
   customization and Transform are CEL, checked at save with the
   expression endpoints of P6. Feature: `expressions/flows.feature`.
   Records DV-096 and DV-103.
7. Core blocks in Go in the `scheduler` process mode, with Transform's
   steps form and no Script block; HTTP Endpoint blocks, forms at
   `/flows/forms/<block>`, and the flow and platform Flows MCP servers at
   `/flows/mcp/<flow>` and `/flows/mcp` (DV-066), authorized by P3b's
   OAuth authorization server. Deploy-side reads:
   `flowsIntegration`, `flowsProjects`, `flowsInstances`,
   `flowsProjectRoleBinding`, `flowsProjectRoleBindingBatchCreate`,
   `flowsProjectRoleBindingDelete`, `flowsIntegrationUnlink`.
8. Feature: `flows/engine.feature` (`@postgres`, `@flows-agent`: fan-out
   and merge, echo, pending events, Sleep across a restart, manual retry
   and re-emit, limits, retention).

**Exit criteria**
- The Deploy-side `Flows` tag and every `Flows `-prefixed tag of
  `api/api.openapi.yaml` meet decision 0016's evidence rule, and every
  Flows operation the engine serves passes its scenarios.
- `TestUnitFlowsParity` passes, and every reference operation outside
  `api/parity-baseline.flows.json` is served.
- A Deploy `run_updated` event and the Flows event it starts share one
  envelope, and the flow's event stream shows it.
- `flows-engine` in `features.disabled` answers `403 feature-disabled` on
  every Flows route and pauses the flows' schedules and timers without
  deleting them.
- Captures C228, C230, C240 and C241 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P18d: Flows apps, agents and Deploy blocks

Decisions: [0018](../research/decisions/0018-flows-runtime.md), [0020](../research/decisions/0020-reference-deployments-and-packaging.md), [0016](../research/decisions/0016-testing-and-acceptance.md), [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0013](../research/decisions/0013-secrets-at-rest.md).

**Depends on:** P18c, P21.

App blocks run in containers on Flows agents, apps are OCI images built on
the Go app SDK, and Deploy blocks act on runs, templates and blueprints.

**Tasks**
1. The `App` and `Host` gRPC services in `api/proto/flows/app/v1/`,
   generated into `pkg/flows/app/v1`, with `buf breaking` against the last
   release in CI (`TestUnitAppContractCompatible`); `pkg/flows/appsdk` with
   `appsdk.Serve`, schemas from Go types, KV, locks, timers, messages and
   widgets, and `appsdk/apptest`.
2. The agent gateway in `internal/flows/internal/adapters/gateway`:
   WebSocket at `wss://<host>/flows/agent/v1/connect` on every `serve`
   replica, `flows.agent_task` jobs partitioned by pool and claimed up to
   each agent's capacity, the one queue `serve` consumes
   ([0004](../research/decisions/0004-repository-architecture.md#process-topology-one-binary-several-process-modes));
   agent pools with SHA-256 hashed tokens, rotation and the default pool.
   `internal/agent/flowsagent`, which calls apps through `pkg/flows/app/v1`,
   the one package outside `internal/` on the agent's allow list
   ([0004](../research/decisions/0004-repository-architecture.md)), and
   `infraweave flows-agent` with the `docker` (gVisor when configured),
   `kubernetes` and `process` executors and their isolation rules. Feature:
   `flows/agents.feature` (two `serve` replicas, an agent killed mid-task,
   token rotation, a container never reused for another installation).
3. Apps: an app version is an OCI image plus a manifest captured at
   publish; registries fetched hourly, with the digest checked by the agent;
   custom apps from image references, and a JavaScript bundle refused with
   `422 validation-failed`; declarative widgets validated against their
   type's schema. The `flows-apps` and `flows-agents` features gate them.
   Feature: `flows/apps.feature`, with a fixture app built from the SDK and
   a registry served by a chi test server. Records DV-098 and DV-099.
4. Deploy blocks: trigger blocks on decision 0015's kinds, Trigger Run,
   Trigger Task, Confirm Run, Review Run, Deploy Template, Deploy Blueprint
   and the API Request kind that calls a REST operation by `operationId`
   through `internal/platform/httpkit/dispatch`, which `internal/app` binds
   to the composed router after construction, so the call passes the
   middleware, authorization and feature gate of an external request
   ([0004](../research/decisions/0004-repository-architecture.md)); each
   block acts with the Deploy role bindings of its Flows project. Feature:
   `flows/deploy.feature` (`@tofu`). Records DV-067 and DV-068.

**Exit criteria**
- A Run Events block reacts to a real run's state change and to a drift
  result, and a Trigger Run block starts another run.
- A fixture app built on `pkg/flows/appsdk` passes `apptest` and runs on a
  Flows agent under the `docker` and `kubernetes` executors.
- Captures C229, C231 to C237, C239 and C242 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P19b: VCS agent pools and other source providers

Decisions: [0012](../research/decisions/0012-vcs-integration-model.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0013](../research/decisions/0013-secrets-at-rest.md), [0005](../research/decisions/0005-persistence-postgresql.md), [0016](../research/decisions/0016-testing-and-acceptance.md).

**Depends on:** P12b.

VCS systems the internet cannot reach, through `infraweave vcs-agent`, and
the `BLOB`, `ORIGIN` and `INFRAWEAVE` source providers. In Spacelift's
console an agent pool has only a name and a description, no integration
form names a pool, Origin is Cursor's Git platform, and Repos are Git
repositories Spacelift hosts, an Enterprise feature
([32](../research/reference/32-spacelift-console-survey.md) section 11).

**Tasks**
1. `internal/vcs/internal/adapters/agentgateway`: `vcs_agent_pools`
   (name, description, a sealed pool credential shown once at creation and
   at reset), connections and the `UNLOGGED` `vcs_agent_requests`, the
   long-poll `POST /vcs-agent/v1/poll` and `/responses/{id}`, routing
   across replicas on `infraweave_vcs_agent`, and decision 0012's
   `private://<pool>` addressing in either host field of an integration,
   which covers both answers to C77, since no form names a pool.
   Operations: `vcsAgentPools`,
   `vcsAgentPool`, `vcsAgentPoolCreate`, `vcsAgentPoolUpdate`,
   `vcsAgentPoolDelete`, `vcsAgentPoolReset`, which ends the old
   credential's connections at once (C12). Gated by `vcs-agent-pools`.
2. `internal/kernel/vcsroutes`, each provider's API route table, which
   `vcs` and the agent share; `internal/agent/vcsagent` and
   `infraweave vcs-agent` with the allowlist compiled from it,
   `--validation` and `--allowed-projects` (C78). The agent also carries
   the server's Git smart-HTTP requests (`GET .../info/refs?service=git-upload-pack`
   and `POST .../git-upload-pack`), since the server, not a worker,
   fetches each run's source and each module version's commit
   ([0012](../research/decisions/0012-vcs-integration-model.md#source-access-for-runs)). Test:
   `allowlist_test.go`. Feature: `vcs/agent.feature` (`@vcs`): a
   Bitbucket Data Center fake reachable only from the agent's network
   serves a stack's source through the pool. Records DV-045, DV-046.
3. `BLOB` provider, with `x-infraweave-basis: schema-only` since no
   console surface shows it (C11): `blobStorageIntegrationCreate`,
   `blobStorageIntegration`, `blobStorageIntegrationUpdate`,
   `blobStorageIntegrationDelete`, `blobStorageFolders`. Feature: `vcs/blob.feature`. `ORIGIN`
   provider from `vcs.origin`: `originIntegration`,
   `originIntegrationUpdate`, `originIntegrationDelete`,
   `originIntegrationInstallURL`, with a chi fake of Origin's API. Feature:
   `vcs/origin.feature`.
4. The Repos tag, the `INFRAWEAVE` source provider (the reference's
   `SPACELIFT`), stored in object storage under decision 0005's classes:
   `repos`, `repo`, `repoCreate`, `repoUpdate`, `repoDelete`,
   `repoCommit`, `repoCommitCreate`, `repoCommits`, `searchRepoCommits`,
   `searchRepoCommitsSuggestions`, `repoFileHistory`, `searchRepoFiles`,
   `searchRepoFilesSuggestions`, `searchRepos`, `searchReposSuggestions`;
   a stack on a repo runs from its commit like any other source. Gated by
   `repos`, which starts at Enterprise. Feature: `vcs/repos.feature`.

**Exit criteria**
- VCS Agent Pools, Blob Storage, Origin Integration and Repos meet decision
  0016's evidence rule: every operation of tasks 1, 3 and 4 has a
  `@case:success`, a `@case:denial` and a `@case:failure` scenario.
- A request outside the allowlist is refused on every provider, Azure DevOps
  included.
- Captures C11, C12, C77 and C78 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P20: Other vendors

Decisions: [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0009](../research/decisions/0009-policy-engine-opa.md), [0010](../research/decisions/0010-state-backend.md), [0016](../research/decisions/0016-testing-and-acceptance.md), [0024](../research/decisions/0024-expression-language.md), [0004](../research/decisions/0004-repository-architecture.md).

**Depends on:** P11, P13.

Pulumi, CloudFormation and Kubernetes, each an `iac` package with built-in
command templates and a runner step behind one contract, the rest of
Terragrunt, whose runs and units P11 delivers, and sanitization of each
new vendor's plan, on the package and runner step P13 adds. Each vendor's
plan document is what its tool writes for a machine, recorded in
`test/fixtures/vendor-documents`
([33](../research/reference/33-vendor-tool-documents.md)), and decision
0008's "Vendors' runs" states each vendor's commands, documents, outputs,
image and tool.

**Tasks**
1. The vendors' contracts in decisions 0008, 0009, 0010, 0016 and 0024,
   from what Terraform, OpenTofu, Terragrunt, Pulumi, kubectl and
   ansible-core write when driven, what Open Policy Agent answers, and
   AWS's CloudFormation reference
   ([33](../research/reference/33-vendor-tool-documents.md)), with the
   deviation records DV-120 to DV-128 and the rename records RN-43 and
   RN-44. Done by #558.
2. The vendor contract on main: `iactest`'s plan cases become each
   vendor's own (empty, malformed, another format, and its recorded
   documents), with the size bound for any document; `Vendor.ReadOutputs`;
   the runner reads plans and outputs through the stack's vendor, not
   through `plan.Parse` and `plan.ReadOutputs` directly, and uploads
   `changes.json` for every vendor, which `changesV2`, `changesV3` and
   `searchEntityChanges` read alike (DV-121). The runner sanitizes each
   new vendor's plan document before upload with P13's
   `internal/iac/sanitize` and the mode the run specification carries, by
   decision 0009's table. Built-in command templates live in
   `internal/iac/workflow` beside Terraform's and each vendor's phase map
   in `internal/agent/vendors`, so every command renders through one
   quoting path (0024); extra arguments are split as `sh` splits words and
   quoted one word each. Pulumi, CloudFormation and Kubernetes register
   state of their own, so `manageState` is accepted and ignored and their
   stacks read `managesStateFile: false` (0010).
3. Images and tools: `deploy/images/runner-pulumi` on the runner base,
   with the Pulumi CLI from its release archive pinned by SHA-256 and moved
   by `deps-refresh.yml`, and Node.js, npm, Python and pip from Alpine,
   published with the other runner images; the launcher's default image
   for Pulumi (`-pulumi`), extending the OpenTofu and Terraform vendor
   defaults delivered by #554, and keeping a configured
   `launcher.default_runner_image` above it (DV-122); kubectl downloaded by
   the launcher at the run's `tool`, checked against the SHA-256
   `dl.k8s.io` publishes, cached and mirrored under `kubectl/<version>/`,
   and its release index from `kubernetes/kubernetes` releases. Operation:
   `kubectlVersions`, from the `vendors` catalogue. The suite's
   `accept-vendors` partition takes `@pulumi`, `@aws`, `@kubernetes` and
   `@ansible` ahead of `accept-runs`, which drops `@kubernetes`, with k3s
   pinned at its newest release tag (0016).
4. Terragrunt beyond P11's single-unit and run-all modes: `skipReplan` and its
   deprecated alias `skipReplanWhenRunAll`, applying each unit's saved plan
   (C188); `prefixResourceNamesWithModuleName`; `MANUALLY_PROVISIONED`,
   with Terragrunt still downloaded, the image's own tool and a
   `terraformVersion` refused (DV-123), OpenTofu the default tool, the
   latest Terragrunt release the default version and managed state off by
   default, as Spacelift's wizard has them; explicit stacks under run-all
   through `terragrunt stack generate` and `--no-stack-generate`, refused
   without run-all, as Terragrunt behaves
   ([33 section 7.3](../research/reference/33-vendor-tool-documents.md#73-explicit-stacks)); each unit's changes with the unit in a field of
   its own, its outputs named `<unit>/<output>` and `plan.json` as
   `{"units": [...]}`, which the plan policy input's `terragrunt` block
   reads. Operations: `terragruntVersions` and `terragruntEffectiveVersion`,
   from the `vendors` domain's release catalogue, each constraint resolved
   on its own (DV-124). Feature: `vendors/terragrunt.feature`
   (`@terragrunt`), where C185, C188 and C189 are awaited.
5. Pulumi: `internal/iac/pulumi` with `loginURL` and `stackName`, and its
   phase map: `before_init` hooks, then `pulumi login` and
   `pulumi stack select --create`, then `after_init` hooks (C190 settled);
   `pulumi preview` with `--event-log` under `PULUMI_DEBUG_COMMANDS=true`,
   whose `resOutputsEvent`s are `plan.json`'s steps and the plan policy
   input's `pulumi.steps`, with changes keyed by URN and a replacement by
   the order of its steps; `pulumi up --yes` without `--skip-preview`;
   outputs from `pulumi stack export`, a secret signature object marking a
   sensitive one; `pulumi destroy --yes`, which a protected resource stops
   before anything is deleted; no passphrase of the runner's own (DV-128).
   The plan cases parse `test/fixtures/vendor-documents/pulumi`. Gated by `vendor-pulumi`.
   Feature: `vendors/pulumi.feature` (`@docker`, `@pulumi`: a program
   with no provider plugin and a file backend, so the scenario needs no
   network), whose log shows a `before_init` hook's output before the
   login, and where C295, C299 and C300 are awaited.
6. CloudFormation: `internal/iac/cloudformation` with `entryTemplateFile`,
   `region`, `stackName` and `templateBucket`, and
   `internal/agent/cloudformation`, run as
   `infraweave runner cloudformation <step>` over aws-sdk-go-v2: templates
   and local nested templates uploaded under the run's ID; a change set
   named for the run, `CREATE` or `UPDATE` by the stack's status, with
   `CF_PARAM_*` and `CF_CAPABILITY_*`, and every page of it and its nested
   change sets read into `plan.json`; `ExecuteChangeSet` of exactly what
   was confirmed, a change set another run's apply deleted failing with a
   note; stack events streamed into the log; outputs from the stack; and
   `DeleteStack` on destroy (DV-120). Parameter values are always hashed
   (DV-125). CDK, SAM and Serverless are hook recipes, as report 20
   section 8 describes, not images. Gated by `vendor-cloudformation`.
   Feature: `vendors/cloudformation.feature` (`@docker`, `@aws`: moto's
   CloudFormation and S3, plain and nested templates and an entry
   template a hook writes), where C296 is awaited; C303 stays open until
   an AWS account records an empty change set and a `NoEcho` parameter.
7. Kubernetes: `internal/iac/kubernetes` with `namespace`, `""` read as
   absent (C32), `kubectlVersion` a constraint resolved at each handover,
   the latest release when null, and `kubernetesWorkflowTool` `KUBECTL`
   and `CUSTOM` over decision 0024's seven keys; `internal/agent/kubernetes`
   composing `plan.json` from `get` and the dry-run stream, a pruned object
   with `after` null; the kustomization's `labels` transformer with
   `infraweave-stack` and `app.kubernetes.io/managed-by` (RN-43, RN-44,
   DV-126); a client dry run when nothing is labelled yet, else a server
   one; the prune flag by kubectl release (DV-127); rollout status after
   apply; delete by label to destroy; a Secret's values always hashed
   (DV-125); no `kubectl diff`. Helm is a `helm template` hook recipe
   (C298). The plan cases parse `test/fixtures/vendor-documents/kubernetes`.
   Gated by `vendor-kubernetes`. Feature: `vendors/kubernetes.feature`
   (`@docker`, `@kubernetes`, k3s), with a `CUSTOM` workflow and a Helm hook
   on a Helm pinned in `test/deps`, where C32 and C297 are awaited.
8. `vendors/sanitization.feature`, which P13 adds, gains each new vendor's
   rule, using C192's captured hash vectors.

**Exit criteria**
- Pulumi, CloudFormation and Kubernetes each run a tracked run to
  `FINISHED` in acceptance, and a proposed run, a task and a destroy run;
  every vendor passes `iactest`, its recorded documents among the plan
  cases.
- `terragruntVersions`, `terragruntEffectiveVersion` and `kubectlVersions`
  meet decision 0016's evidence rule, each with a `@case:success`, a
  `@case:denial` and a `@case:failure` scenario, and
  `vendors/terragrunt.feature` covers every setting of task 4.
- Every vendor plan follows its sanitization contract, with the explicit
  Terraform-family NONE opt-out outside DEFAULT/SMART secret-exclusion assertions: a
  scenario per vendor finds no sensitive value in the uploaded plan.
- Captures C32, C185, C188, C189, C295, C296, C297 and C300 replay
  once recorded; C299 and C304 hold on the pinned releases; C190 and C193
  are settled.
- `make gate` passes at 95% in total and 90% per package.

## P20b: Ansible, OpenTofu migration and plugins

Decisions: [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0009](../research/decisions/0009-policy-engine-opa.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0024](../research/decisions/0024-expression-language.md), [0016](../research/decisions/0016-testing-and-acceptance.md).

**Depends on:** P20.

Ansible with its inventory views, the OpenTofu migration tooling, and
plugins: parameterised bundles of phase hooks, attached by label, that
report into the run and, for scanners, into the plan policy input. In
Spacelift's console the plugin catalogue is where scanning lives: thirteen
templates, of which Checkov, Terrascan, Trivy, Trufflehog and Wiz scan
([32](../research/reference/32-spacelift-console-survey.md) section 12).

**Tasks**
1. Ansible's image and callback: `deploy/images/runner-ansible` on the
   runner base, with ansible-core from PyPI pinned by version and hash and
   moved by `deps-refresh.yml`, and infraweave's aggregate callback plugin
   `infraweave`, which writes one record per task result (host, playbook,
   role, task, action, status, check mode) and the play recap, honours
   `no_log`, and writes no module result and no diff; neither
   `ansible.posix` nor ansible-runner. The launcher's
   `default_ansible_runner_image` names it by default. The callback's tests
   run ansible-core over `test/fixtures/vendor-documents/ansible/project`
   and compare the records' statuses and recap with the recorded ones.
2. `internal/iac/ansible` with `playbook`, its built-in command templates
   in `internal/iac/workflow` and its phase map: Galaxy requirements in
   `INITIALIZING`, `ansible-playbook <playbook> --check` while planning and
   the real run while applying, with `ANSIBLE_VERBOSITY=1` and no `--diff`
   or `-i`, as Spacelift's runs show (C193's Ansible part settled), and
   any exit code but 0 failing the phase; `plan.json` from the records,
   the plan policy input's `ansible` block as the recap with the playbook,
   and changes carrying host, playbook, role, task and action with no
   address, skipped tasks counted unless
   `INFRAWEAVE_IGNORE_SKIPPED_TASK_CHANGES` is `true`. Gated by
   `vendor-ansible`. Inventory records from each run's records, the hosts,
   tasks and seven statuses of the configuration management view.
   Operations: `ansibleHosts`, `ansibleHost`,
   `ansibleHostSearchAnsibleTaskExecutions`,
   `ansibleHostSearchAnsibleTaskExecutionsSuggestions`,
   `searchAnsibleHosts`, `searchAnsibleHostsSuggestions`, `ansibleTasks`,
   `searchAnsibleTasks`, `searchAnsibleTasksSuggestions`,
   `hasAnsibleStacks`. The configuration management view is console
   state, on by default for an Ansible stack, which no field serves (C199
   settled) ([32](../research/reference/32-spacelift-console-survey.md)
   section 16.8). Deleting an Ansible stack offers no destroy, and
   `destroyResources: true` answers `422`. Feature:
   `vendors/ansible.feature` (`@docker`, `@ansible`): a check-mode plan, a
   real apply, a failed task and the inventory records they leave, where
   C302 is awaited.
3. OpenTofu migration: `openTofuFeatures`, `openTofuMigrateSearch`,
   `openTofuMigrateSuggestions`, `openTofuMigrationCounts`,
   `openTofuMigrationQueueSearch`, `openTofuMigrationQueueSearchSuggestions`,
   `openTofuMigrate`, `openTofuMigrationQueueClean`, `stackMigrateVendor`,
   `stackMigrateVendorAll`, `stackVendorMigrationQueueCreate`,
   `stackVendorMigrationQueueClean`, `stackVendorMigrationCounts`,
   `stackVendorMigrationEligibleStackSearch`,
   `stackVendorMigrationEligibleStackSearchSuggestions`,
   `stackVendorMigrationQueueSearch`,
   `stackVendorMigrationQueueSearchSuggestions`; a stack moves only between Terraform and
   OpenTofu at a version each supports, with its state untouched. Feature:
   `vendors/opentofu_migration.feature` (`@terraform`, `@tofu`), where C186
   and C187 are awaited.
4. `internal/plugins` (flat domain), added through the
   [domain wiring](#adding-a-domain) after `runs` in `domains.go` and the
   migration order, with edges to `features`, `access`, `configuration`
   and `runs`, and to `policies` if P13 has landed (P13 adds it
   otherwise); repo-layout gains it: the global catalogue from `spacelift-io/plugins` at a
   pinned commit, every one of its thirteen templates included (C256
   resolved), plus `plugins.catalog_paths`; account templates;
   installations with parameters substituted at install (C254), sensitive
   parameters sealed (0013), and managed contexts and policies labelled for
   auto-attachment (C255). Operations: `pluginTemplates`, `pluginTemplate`,
   `pluginTemplateCreate`, `pluginTemplateDelete`, `plugins`, `plugin`,
   `pluginInstall`, `pluginUpdate`, `pluginDelete`,
   `runPluginLogsDownloadURL`. Gated by `plugins`. Records DV-081.
5. Plugin output in runs: each plugin's Markdown report uploaded with the
   run and served by `runPluginLogsDownloadURL`, and its structured result
   placed in the plan policy input under
   `third_party_metadata.custom.<plugin>`, `custom.infracost` for Infracost, which P13's
   plan policies read. Who may manage plugins follows C253; until it is
   settled, plugins and templates need space admin, as the console's role
   catalogue offers no plugin action (report 32 section 7).
6. Features: `vendors/plugins.feature` (`@docker`, `@terraform`): a scanner
   plugin installed by label runs after planning, its report is
   downloadable, and a plan policy denies on its result; an account
   template is created, installed, updated and deleted.

**Exit criteria**
- Ansible, OpenTofu Migration and Plugins meet decision 0016's evidence
  rule: every operation of tasks 2 to 4 has a `@case:success`, a
  `@case:denial` and a `@case:failure` scenario.
- An Ansible stack runs a tracked run to `FINISHED` in acceptance, and a
  proposed run and a task, through the `-ansible` image's callback.
- A plan policy reads a plugin's result from the policy input in
  acceptance.
- Captures C186, C187, C191, C252 to C255 and C302 replay once recorded;
  C193 and C199 are settled.
- `make gate` passes at 95% in total and 90% per package.

## P21: Blueprints, templates and external integrations

Decisions: [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0016](../research/decisions/0016-testing-and-acceptance.md), [0024](../research/decisions/0024-expression-language.md).

**Depends on:** P16, P12b.

Single-body blueprints, templates with versions and deployments, and the
ServiceNow and Backstage integrations that attach to them. Spacelift's
console validates a body against the schema it serves before publishing,
and manages a deployment's stacks through the deployment alone
([32](../research/reference/32-spacelift-console-survey.md) sections 16.7 and 17.6).

**Tasks**
1. `internal/templates` (flat domain), whose bodies are text templates of
   `internal/platform/expr` ([0024](../research/decisions/0024-expression-language.md)), with time and randomness fixed per rendered
   change and stored with it (DV-106). Blueprints: `blueprint`,
   `blueprintCreate`, `blueprintUpdate`, `blueprintDelete`, `blueprintClone`,
   `blueprintCreateStack`, `blueprintParseTemplate`, `blueprintSchema`,
   `templateSchema`, `blueprintWithGroupCreate`,
   `blueprintWithGroupUpdate`, `blueprintWithGroupDelete`,
   `searchBlueprints`, `searchBlueprintsSuggestions`,
   `blueprintAttachToIntegration`, `blueprintDetachIntegration`. A
   blueprint's ID is its name and a ULID, and it starts as a draft;
   `blueprintSchema` serves the schema Spacelift's console serves, which
   requires exactly one of `stack` and `stacks` and at most 5 stacks; a body
   that fails it cannot be published, and `blueprintParseTemplate` answers
   each failure with its JSON path; integrations attach to a published
   blueprint only (C289).
2. Wiring ([domain wiring](#adding-a-domain)):
   `templates`' graph rule and shared-rule entries, its place after
   `events` in `domains.go` and the migration order, and its edges to
   `features`, `access`, `stacks` and `runs`, deployments holding the
   stacks they create through `stacksapi`. The `flows`→`templates` edge of
   P18d's Deploy Template and Deploy Blueprint blocks lands here if P18c
   has landed, and with P18c otherwise
   ([declared graph](repo-layout.md#declared-graph)).
3. Templates: `templateCreate`, `template`, `templateUpdate`,
   `templateDelete`, `templateVersionCreate`, `templateVersionUpdate`,
   `templateVersionDelete`, `templateVersionDeprecate`,
   `templateVersionParseTemplate`, `templateCompatibleVersions`,
   `templateTemplateVersion`, `templateTemplateVersionByNumber`,
   `templateSearchTemplateVersions`,
   `templateSearchTemplateVersionsSuggestions`, `searchTemplates`,
   `searchTemplatesSuggestions`. A template is created with its first
   version's identifier and optional Markdown deployment instructions, as
   Spacelift's console asks for both
   ([32](../research/reference/32-spacelift-console-survey.md) section 10),
   and cannot be deleted while it has versions. A version is a draft until
   published, which cannot be undone and makes its body read-only.
   `templateSchema` serves the schema Spacelift's console serves:
   `available_spaces` among the input types, `validations.required` on
   `boolean` and `select` inputs, a deployment-level `space` and
   `scheduled_delete`, and `external_depends_on` on a stack; bodies read
   `inputs`, `context.deployment.name`, `context.template.name` and `maps`.
4. Deployments that create stacks with dependencies:
   `templateDeploymentCreate`, `templateDeployment`,
   `templateDeploymentUpdate`, `templateDeploymentDelete`,
   `templateDeploymentRollback`, `templateDeploymentSearchChangeHistory`,
   `searchTemplateDeployments`. A deployment creates its stacks and a
   tracked run on each at once, with `triggered_by`
   `blueprint_deployment/<name>`; its state follows the runs, waiting for
   the creator to confirm; its change history records each input change.
   Its stacks are managed: triggering, locking, environment changes and
   deletion through the stack are refused with the deployment named, and
   behaviour the body leaves out takes the API's defaults. Deleting a
   deployment destroys its stacks' resources and deletes the stacks.
5. External integrations: `externalIntegrations`, `externalIntegration`,
   `externalIntegrationCreate`, `externalIntegrationDelete`,
   `attachableExternalIntegrationInSpace`; the Backstage key with its seat
   exemption.
6. Features: `templates/blueprints.feature` (a draft that fails the schema
   cannot publish), `templates/versions.feature` (publishing is final),
   `templates/deployments.feature` (a deployment's run, its managed stack's
   refusals, deletion destroying resources), `integrations/external.feature`.

**Exit criteria**
- Blueprints, Templates and External Integrations meet decision 0016's
  evidence rule.
- Captures C139, C140, C143 to C150, C152, C257, C258 and C289 replay once
  recorded; C141 and C142 are settled.
- `make gate` passes at 95% in total and 90% per package.

## P22: Resources, search and console support

Decisions: [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0010](../research/decisions/0010-state-backend.md).

**Depends on:** P20b, P11.

The resources view built from state and plans, the remaining searches and
suggestions, and the operations the console uses, which the `console`
capability gates.

**Tasks**
1. `internal/resources` (flat domain): managed entities indexed from
   `state.indexed`, which a state version's transaction enqueues from this
   phase, and plan changes, each change with its attribute changes, a
   sensitive value withheld, each entity's `drifted` from
   `runsapi.DriftedResources`, which answers a stack's drifted addresses
   with the time drift was first detected on each and the run that
   detected it. Operations: `searchManagedEntities`,
   `searchManagedEntitiesSuggestions`,
   `searchManagedEntitiesGroupByProviders`,
   `searchManagedEntitiesGroupByStacks`,
   `searchManagedEntitiesGroupByTypes`, `stackEntity`,
   `stackRunResourceState`, `stackSearchManagedEntities`,
   `stackSearchManagedEntitiesSuggestions`,
   `stackSearchManagedEntitiesGroupByProviders`,
   `stackSearchManagedEntitiesGroupByStacks`,
   `stackSearchManagedEntitiesGroupByTypes`, `runSearchEntityChanges`,
   `runSearchEntityChangesSuggestions`, `runResourceCreate`. As in
   Spacelift's view, outputs and each stack's root module are entities
   beside resources, a Pulumi stack resource has type `module`, each entity
   names the runs that created and last updated it, and a stack's outputs
   are listed with their values, a sensitive one's never served (C288)
   ([32](../research/reference/32-spacelift-console-survey.md) section 16.10).
2. Wiring ([domain wiring](#adding-a-domain)):
   `resources`' graph rule and shared-rule entries, its place after
   `templates` in `domains.go` and the migration order, and its edges to
   `features`, `access`, `stacks`, `runs`, `state` and `workers`, managed
   entities holding their stacks and runs through those domains' `api/`
   ([declared graph](repo-layout.md#declared-graph)).
3. `metrics` and `metricsRange` (Spaces tag) for the console's overview,
   answering `AccountMetrics` (the reference's `SpaceliftMetrics`): the
   figures Spacelift's metrics and DORA tabs show (drift detection
   coverage, stack failures, deployments, managed resources, median run
   duration, lead time, time to recovery, deployment frequency and change
   failure rate), whose source operations C281 records
   ([32](../research/reference/32-spacelift-console-survey.md) section 15). Every
   Search Suggestions operation lands with the search it completes, in
   that search's phase.
4. Saved filters and UI state: `savedFilters`, `savedFilter`,
   `savedFilterCreate`, `savedFilterUpdate`, `savedFilterDelete`,
   `uiConfigGet`, `uiConfigStore`.
5. Forms and user guides: `genericFormsList`, `completeGenericForm`,
   `isGenericFormCompleted`, and the 20 User Guide operations from a guide
   catalogue the operator can extend, which back the console's learning
   tracks and certificates (Spacelift's LaunchPad).
6. Features: `resources/view.feature`, `api/search_generic.feature`,
   `console/support.feature`.

**Exit criteria**
- Resources, Saved Filters, UI State, Forms and User Guide meet decision
  0016's evidence rule.
- Captures C196 to C211, C281 and C288 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P22b: Scans

Decisions: [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0006](../research/decisions/0006-authentication-and-tokens.md), [0016](../research/decisions/0016-testing-and-acceptance.md).

**Depends on:** P22, P14.

The Scans tag built to the schema's shape: scan configurations, scan runs
on discovery-type pools, coverage and ignored resources, recorded against
P22's managed entities. Spacelift's console has no scan page, filter or
setting and lists unmanaged resources as coming soon
([32](../research/reference/32-spacelift-console-survey.md) section 12), so
every operation here carries `x-infraweave-basis: schema-only` and its
scenarios assert infraweave's recorded choice. The scanners users run
today are plugins (P20b) whose results plan policies read (P13).

**Tasks**
1. `internal/resources/internal/scans`: scan configurations in `scans`
   (`account_id`, `id`, `space_id`, `name`, `description`, `labels`,
   `worker_pool_id`, `provider_configs`), each provider configuration
   checked against the JSON Schema that `scanProviderSchemas` answers, and
   an AWS configuration naming an AWS integration, held through
   `cloudapi`. Operations: `scanCreate`, `scan`, `scanUpdate`,
   `scanDelete`, `searchScans`, `searchScansSuggestions`,
   `scanProviderSchemas`. Gated by `scans`.
2. `awsIntegrationExternalIdForScan`, served by `cloud`: the external ID a
   scan presents when it assumes the integration's role. Its format is a
   row this phase adds to decision 0006's external ID table before the
   operation is served, since a role's trust policy pins it.
3. Discovery-type pools: whatever makes a pool discovery-type is recorded
   in decision 0008 before scan runs are served, because the console's
   pool form offers no such type (C194); a scan naming another pool
   answers `422 validation-failed`. As a job, a scan run reaches its pool
   through `runsapi`, so workers claim it on the same path as every other
   job and the launcher executes it
   ([declared graph](repo-layout.md#declared-graph)).
4. Scan runs and results: `scanRunTrigger`, `scanRun`, `scanRunCancel`,
   `scanRunStop`, `scanLatestRun`, `scanSearchRuns`,
   `scanSearchRunsSuggestions`, `scanRunSearchFailures`,
   `scanRunSearchFailuresSuggestions`, `scanRunSearchResources`,
   `scanRunSearchResourcesSuggestions`; a discovered resource that matches
   a managed entity by provider, type and identity is linked to it, and
   one that matches none counts as unmanaged. Scan resources are kept for
   `resources.scans.retention` (C195).
5. Coverage, resource stats and ignored resources: `scanCoverage`,
   `scanCoverageGenerate`, `scanResourceStats`, `scanResourcesIgnore`,
   `scanResourcesUnignore`, `scanSearchIgnoredResources`,
   `scanSearchIgnoredResourcesSuggestions`; an ignored resource leaves the
   unmanaged count and stays listed as ignored. `scanResourceStats`
   (`GET /scan-resource-stats`, tagged Scans like `scanCoverage`) answers
   the resources found by the latest finished run of each scan the caller
   can read: `total`, `managed`, `unmanaged` and `ignored`, and
   `bySubcategory` sorted by name, with resource types the provider's docs
   do not group under `Ungrouped`. A resource that two scans find counts
   twice, and an ignored resource counts only towards `ignored`. Its source
   is the upstream schema of 2026-11-23
   ([#803](https://github.com/weaveplatform/infraweave/pull/803),
   [#808](https://github.com/weaveplatform/infraweave/pull/808)).
6. Feature: `resources/scans.feature` (`@postgres`, `@docker`), a scan run
   on a discovery pool that records one managed and one unmanaged
   resource, coverage and resource stats before and after ignoring the
   unmanaged one, and a scan refused on an ordinary pool.

**Exit criteria**
- Scans meets decision 0016's evidence rule: every operation of tasks 1, 2,
  4 and 5 has a `@case:success`, a `@case:denial` and a `@case:failure`
  scenario, and each carries `x-infraweave-basis: schema-only`.
- Captures C194 and C195 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P23: Organization identity providers, SCIM and MFA

Decisions: [0006](../research/decisions/0006-authentication-and-tokens.md), [0007](../research/decisions/0007-authorization-spaces-and-roles.md), [0013](../research/decisions/0013-secrets-at-rest.md).

**Depends on:** P13b, P3b, and the account subject template of P15 task 1, built ahead of the rest of P15.

Authentication at the organization: its identity providers, provisioning
through SCIM, enforced multi-factor authentication with security keys and
the session lifetime, with explicit linking of one person's identities.
Each account still authorizes for itself (P13b). Spacelift's console offers
MFA only once SSO is set up, creates the SCIM client in one click with its
secret shown once, warns that turning SSO on replaces the existing users
and group mappings, and shows web sessions ending 10 hours after sign-in
([32](../research/reference/32-spacelift-console-survey.md) section 6).

**Tasks**
1. `internal/access/internal/adapters/{oidc,saml}` and
   `internal/access/internal/core/sso`: OIDC SSO with PKCE, SP-initiated
   SAML, the GitHub OAuth front end. Identity providers belong to the
   organization, which may hold more than one, in `identity_providers`
   with sealed secrets; the `Organization` tag manages every provider, and
   the SSO tag's operations configure the organization's providers, so
   they need an organization role. Operations: `oidcSettings`,
   `oidcCreate`, `oidcUpdate`, `oidcDelete`, `oidcSubjectTemplate`,
   `samlSettings`, `samlCreate`, `samlUpdate`, `samlDelete`, `hasSSO`,
   `identityFederationUnlink`, `oauthRedirect`, `oauthToken`, `oauthUser`.
   SAML takes the NameID formats transient (the default), e-mail address
   and persistent, static metadata XML or a metadata URL (C283), and claim
   mappings; OIDC requires the `openid` and `email` scopes and requests
   `profile` and `groups`. Sign-in follows decision 0006's
   "Human login": `sso_requests` holds each request's state, nonce and
   PKCE verifier, the first sign-in creates or activates the member and
   writes `member_identities`, and logout is RP-initiated and
   back-channel. The OIDC key set first stops go-jose hashing `x5c` with
   SHA-1, which also repairs OIDC API keys from issuers that publish it.
   Feature: `auth/sso.feature` (`@oidc` with the in-process issuer and the
   navikt container, `@saml`, and the GitHub fake's OAuth routes). Records
   DV-110.
2. IdP groups at login, read through each provider's groups claim, become
   the session's original teams and the member's `latest_groups` in each
   account it enters, so they map onto that account's managed user groups
   (P3b), which `infraweave_idp_group_mapping` manages, by exact name.
3. Identity linking in the `Organization` tag: two identities from two
   identity providers are two members, and two seats, until an
   organization admin links them. Linking is explicit, needs one sign-in
   through each provider, and merges them into one member ID; nothing is
   linked by e-mail address. Feature:
   `auth/identity_linking.feature`. Records DV-110.
4. `internal/access/internal/core/scim`: SCIM v2 users and groups, which
   provision the organization's members, with filters, `PATCH` and
   reconciliation; `scimSettings`,
   `createOauthClientForSCIM` (no input; it answers the client ID and the
   secret once), `resetOauthClientForSCIM`, `deleteOauthClientForSCIM`,
   with tokens from the client-credentials grant; deactivation revokes
   sessions and personal keys. Built on `github.com/elimity-com/scim`,
   with SCIM tokens of actor kind `scim`. Feature: `auth/scim.feature`,
   with Entra ID's and Okta's request sequences.
5. `internal/access/internal/core/mfa`: WebAuthn registration and login,
   `enforceMFA`, `accountToggleEnforcingMFA`, `securityKeys`,
   `securityKeyDelete`, `userSecurityKeyDeleteAll`. MFA enforcement and the
   session lifetime are the organization's and apply in every one of its
   accounts; enforcing MFA needs an OIDC or SAML identity provider in the
   organization and answers `422 validation-failed` without one (decision
   0006, C282). The organization's session lifetime may shorten the
   installation's, never lengthen it. Feature: `auth/mfa.feature`, with
   `github.com/descope/virtualwebauthn` as the authenticator.

**Exit criteria**
- SSO, and the Auth and Sessions and Security Keys operations above, meet
  decision 0016's evidence rule.
- Provision, group assignment, login and deactivation change effective
  access, and deactivation ends every session of the member in every
  account.
- One sign-in through an organization identity provider reaches every
  account whose login policies admit the member, and none other; two
  unlinked identities hold two seats, and linked ones hold one.
- Captures C14, C118, C120, C121, C282 and C283 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P24: infraweave Terraform provider

Decisions: [0016](../research/decisions/0016-testing-and-acceptance.md), [0001](../research/decisions/0001-rest-first-spacelift-surface.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0018](../research/decisions/0018-flows-runtime.md), [0006](../research/decisions/0006-authentication-and-tokens.md).

**Depends on:** P3 to P23, Flows (P18c and P18d) included, and P25, for the
operations each resource calls.

infraweave's own Terraform and OpenTofu provider, covering Deploy and
Flows, held to `terraform-schema.json` by schema parity and to Spacelift's
own acceptance configurations by behaviour. Its source lives in
`weaveplatform/terraform-provider-infraweave` ([0001](../research/decisions/0001-rest-first-spacelift-surface.md)); where its
checks run is an [open item](#open-items).

**Tasks**
1. The provider over `pkg/sdk`, imported at the latest release of this
   module and moved by Dependabot, with the Terraform plugin framework and
   protocol 6: every resource and data source record of
   [capabilities.json](../data/capabilities.json) that is not superseded,
   named with the `infraweave_` prefix, with import IDs from report 05, and
   the Flows resources as `infraweave_flows_<name>`. Provider
   configuration: the API endpoint, an API key or a ready token, and
   exchange before `validUntil` (decision 0006), with the same environment
   variables as `infraweavectl`. Records DV-002.
2. `specref provider-parity`: compare `terraform providers schema -json`
   with `api/reference/spacelift/terraform-schema.json`;
   `api/reference/provider-parity.yaml` records each rename, type change and
   omission with its reason. CI job `provider-parity`.
3. `test/terraform/<resource>/`: configurations translated from the
   Spacelift provider's acceptance configurations, attributed in `NOTICE`.
   `TestAccProvider` builds the provider into a filesystem mirror and runs
   `apply`, `plan -detailed-exitcode`, `import`, `plan` and `destroy`
   against `infraweave all` with the latest Terraform and OpenTofu
   releases, with `@provider:<record id>` and `@op:` tags naming the
   operations each resource calls, and a scenario per resource where a
   role without the resource's action gets the provider's `403`
   diagnostic.
4. A scenario for each behaviour of report 05 section 6 worth copying:
   eventual consistency after create, trust relationship retries on AWS
   and Azure integrations, write-only values (environment variables,
   secrets) never read back, and the provider's AWS duration default of
   900 seconds against the console's one hour (C82;
   [32](../research/reference/32-spacelift-console-survey.md) section 5).
5. The provider's half of `flows/clients.feature`: apply, an empty plan
   and import of a flow, held to the `terraform-provider-flows` operations
   that the Flows reference, `api/reference/spacelift-flows/`, maps.

**Exit criteria**
- Schema parity passes with every difference recorded.
- Every resource and data source not superseded is `implemented` in report
  26's terms: its operations are, and its provider scenario passes, with a
  success, a `403` denial and a failure case.
- Captures C18 and C82 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P24b: infraweavectl

Decisions: [0001](../research/decisions/0001-rest-first-spacelift-surface.md), [0016](../research/decisions/0016-testing-and-acceptance.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0004](../research/decisions/0004-repository-architecture.md), [0006](../research/decisions/0006-authentication-and-tokens.md), [0018](../research/decisions/0018-flows-runtime.md), [0019](../research/decisions/0019-ai-provider-boundary.md).

**Depends on:** P24, P25.

`infraweavectl`, infraweave's own CLI, completes over `pkg/sdk`: every
capability row of report 06 section 8, the `flows` group, strict profiles,
browser login and the stdio MCP proxy. Spacelift's console leaves version
publishing, state download and usage export to the API and its clients
([32](../research/reference/32-spacelift-console-survey.md) sections 8 and
9), so the CLI is where those flows are proven end to end.

**Tasks**
1. `cmd/infraweavectl`, started in P3b, with cobra and viper over
   `pkg/sdk`: profiles in `$XDG_CONFIG_HOME/infraweave/config.yaml`, mode
   `0600`, decoded with `UnmarshalExact`, with flag over environment over
   file; a current profile with a per-process override; two credential
   methods at once refused unless `INFRAWEAVE_API_PREFERRED_METHOD` picks
   one. Records DV-083.
2. Credentials: a ready token, an API key exchanged at `POST /auth/token`
   and exchanged again before `validUntil`, an OIDC API key minted from the
   CI provider's token, and the loopback browser login with
   `cliConfirmationToken`, whose loopback redirect needs no
   `oauthRedirectAllowedHosts` entry (decision 0006); sessions on the
   `INFRAWEAVECTL` channel (C22). `profile export-token` and `registry
   credentials` write `TF_TOKEN_<host>` and `.terraformrc` entries.
3. Transport and errors: a custom CA bundle, client certificates, the
   client identification header, the server's version read once to hide
   commands it cannot serve, exit codes that tell "not signed in" (`401`)
   from "not allowed" (`403`) and "not found" (`404`), and a problem
   body's `detail` printed on every refusal.
4. The command tree of decision 0001, each command naming the operations
   it calls in its help: `stack` (runs, tasks, local preview through
   `uploadLocalWorkspace` and `runProposeLocalWorkspace`, lock, enable, sync, outputs, dependencies,
   `environment`, `state pull` through `stateDownloadUrl`), `module`
   (versions, local preview, test runs), `provider` (the GoReleaser
   publishing sequence through `terraformProviderVersionCreate`,
   `terraformProviderVersionRegisterPlatformV2`,
   `terraformProviderVersionPublish`, then revoke, delete, verify and
   upload docs; `gpg-key`), `policy` (samples, evaluation records,
   `policySimulatev2`), `workerpool` (watch, workers, drain with wait,
   undrain, cycle), `blueprint`, `template` (deploy), `audit-trail`,
   `run-external-dependency`, `ai`, `preview` (from P3c), `profile`
   (including `usage-csv` over `usage` with since, until, aspect and
   grouping; C23), `registry`,
   `whoami`, `version` and `api` (an arbitrary request and the served
   OpenAPI document). Run logs stream over the run log stream of P18, with
   polling when it closes.
5. The `flows` group mirrors `flowctl`: publishing an app version from an
   image reference and exporting a flow; its half of
   `flows/clients.feature`.
6. `infraweavectl mcp`: stdio proxied to `/mcp` with the CLI's credentials
   and no tools of its own ([0019](../research/decisions/0019-ai-provider-boundary.md)); its scenario joins
   `ai/mcp_server.feature`.
7. `test/acceptance/features/cli/<area>.feature`, one per row of report 06
   section 8, driving the built binary with `@op:` tags for every operation
   a command calls, and `@case:success`, `@case:denial` and `@case:failure`
   scenarios per command group.

**Exit criteria**
- Every row of report 06 section 8 has a passing `cli/<area>.feature`
  with a success, a `403` denial and a failure scenario.
- A provider version published through `infraweavectl provider` installs
  with `terraform init`, and `infraweavectl stack state pull` reads the
  state a run wrote.
- `make build` cross-compiles `cmd/infraweavectl` for every platform.
- Captures C22 and C23 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P24c: Console

Decisions: [0023](../research/decisions/0023-console.md), [0006](../research/decisions/0006-authentication-and-tokens.md), [0001](../research/decisions/0001-rest-first-spacelift-surface.md), [0015](../research/decisions/0015-events-notifications-webhooks-audit.md), [0019](../research/decisions/0019-ai-provider-boundary.md), [0024](../research/decisions/0024-expression-language.md), [0016](../research/decisions/0016-testing-and-acceptance.md).

**Depends on:** P24b, P18d, P25b, P3c.

infraweave's console: a React client of the public REST API, embedded in
the `infraweave` binary, that covers every surface and calls no operation
of its own.

**Tasks**
1. `web/console/`: React 19 and TypeScript in strict mode built with Vite,
   TanStack Router and TanStack Query, Radix primitives styled with
   Tailwind 4 and owned in the repository, React Flow and CodeMirror 6.
   Node.js pinned to an exact LTS release, npm with a committed lockfile
   and `npm ci`, Dependabot for `npm`, and the pin in `deps-refresh.yml`.
   orval generates the TypeScript client and hooks from the served bundles;
   they are committed, regenerated by `make generate` and checked by
   `make verify-generate`.
2. Serving in `internal/platform/httpkit/console`: Vite writes the build
   to its `dist/`, embedded through `embed.FS` with a committed marker
   file, since `//go:embed` reads only below its own package's directory
   and so cannot reach `web/console`; `internal/app/router.go` mounts it
   at `/` after every other route. `index.html` for console routes only,
   never under a prefix another handler owns; immutable caching for hashed
   assets and `no-cache` for `index.html`; the Content Security Policy
   with a per-response style nonce; the placeholder page when `dist/` holds
   no `index.html`. Tests: Go unit tests for each.
3. Surfaces: every operation family the inventory lists, with controls
   shown, hidden or disabled from `allowedActions` alone and refusals shown
   from their problem response; the account switcher, which lists the
   accounts that admit the member and shows the organization level only
   once a second account exists or in organization settings; the OAuth
   consent page of P3b's authorization server; live run logs and run state
   over the streams of P18, with polling when a stream closes; the Flows canvas and
   app widgets; Rego, CEL and text template editors backed by the
   expression and policy check endpoints; the patterns Spacelift's console
   uses ([32](../research/reference/32-spacelift-console-survey.md)
   sections 2 and 15): create drawers and step wizards, list pages with
   saved views, a filter builder over each search operation's fields and
   the sort in the URL, a command palette of create actions, navigation and
   searches, dashboards over `metrics` and `metricsRange`, an account-wide
   runs explorer, login policies beside the management strategy rather
   than among the policies, and a stack wizard step that binds roles to the
   stack (C286); the feature previews pages of P3c, the account's opt-in
   for account admins and the member's personal opt-out, with a preview's
   pages hidden while `featurePreview` reports it inactive for the member;
   the Infra Assistant panel with
   page context, navigation and confirmation of destructive calls; English
   messages from a catalogue; WCAG 2.2 level AA. Records DV-108.
4. Quality gate: the blocking `console` job (`tsc --strict`, ESLint with
   typescript-eslint's `strict` configuration, Vitest at 95% in total and
   90% per directory, the production build) and the blocking
   `console-e2e` job, whose Playwright journeys start their dependencies
   with testcontainers and run `infraweave all` with the console embedded
   and built with `-cover`; both in the `needs` of the `Quality gate` job.

**Exit criteria**
- Every area has a success, a `403` denial and a failure journey, including
  login through the `@oidc` issuer, a switch between two accounts, an MCP
  client's consent, live run logs, a policy edited with
  server diagnostics, a flow edited on the canvas and an assistant
  confirmation.
- No journey records a CSP violation, a request to another origin or an
  axe-core level AA violation.
- `make verify-generate` fails when the committed console client differs
  from what orval generates.
- `make gate` passes at 95% in total and 90% per package, and the console's
  own thresholds hold.

## P25: AI integrations, Infra Assistant and MCP

Decisions: [0019](../research/decisions/0019-ai-provider-boundary.md), [0013](../research/decisions/0013-secrets-at-rest.md), [0006](../research/decisions/0006-authentication-and-tokens.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md).

**Depends on:** P15, P3b.

Bring-your-own-model AI integrations, an optional installation default with a
budget, Infra Assistant and run summaries, and the hosted `/mcp` server.

**Tasks**
1. `internal/intelligence` (hexagon) with the `Provider` interface and the
   Anthropic, OpenAI, Google and Bedrock adapters in
   `internal/intelligence/internal/adapters/providers`, each with a chi fake.
   Operations: `aiIntegrations`, `aiIntegration`, `aiIntegrationCreate`,
   `aiIntegrationUpdate`, `aiIntegrationDelete`, `aiIntegrationToggle`,
   `availableAIProviders`, `availableAIModels`. Tests:
   `TestUnitAIProviderConformance`, `TestUnitAIRedaction`,
   `TestUnitAIBudget`. An integration takes a provider, an API key, an
   optional base URL for a gateway and a space. The installation default
   reports `isInstallationProvided` and is listed, disabled, before any
   integration exists, as Spacelift lists its own Bedrock integration
   (C284; [32](../research/reference/32-spacelift-console-survey.md)
   section 13), and its spend counts against the `ai-budget`
   limit (USD per 30 days), pooled across the organization's accounts,
   answering `403 limit-reached` beyond it.
   Feature: `ai/integrations.feature` (`@ai`). Records DV-071.
2. Wiring ([domain wiring](#adding-a-domain)):
   `intelligence`'s graph rule and shared-rule entries,
   `core-not-adapters` included, its place after `resources` in
   `domains.go` and the migration order, and its edges to `features`,
   `access`, `workers`, `stacks`, `runs` and `cloud`, and to `policies` if
   P13 has landed (P13 adds it otherwise); `stackCreateFromIntent` creates
   its stack through `stacksapi`, and P25b's Intent attachments hold their
   cloud integrations, worker pools and policies through those domains' `api/`
   ([declared graph](repo-layout.md#declared-graph)).
3. Account controls: `aiEnabled`, `accountSetAiEnabled`,
   `aiTermsAccepted` and `aiTermsLatestVersion` (the reference's
   `spaceliftIntelligence*` names), `infraAssistantEnabled`,
   `accountSetInfraAssistantEnabled`, `infraAssistantBuildModeEnabled`,
   `accountSetInfraAssistantBuildModeEnabled`,
   `accountRequestInfraAssistantEnabling`.
4. Infra Assistant over one tool layer, streamed over SSE, with
   confirmation of destructive calls; run summaries with masked logs. The
   `query` and `mutate` tools run a REST operation by `operationId` as the
   calling member through `internal/platform/httpkit/dispatch`, which
   `internal/app` binds to the composed router after construction
   ([0004](../research/decisions/0004-repository-architecture.md)).
   Feature: `ai/assistant.feature`. Records DV-072, DV-073.
5. The hosted `/mcp` server with its protected-resource metadata naming
   P3b's OAuth authorization server, `mcp:read` and `mcp:write` narrowed by
   the member's permissions, and `tools` narrowing. Feature:
   `ai/mcp_server.feature` (`@oidc`, an MCP client that registers and
   authorizes through the code flow). `infraweavectl mcp`, which proxies stdio to it, lands in P24b.

**Exit criteria**
- AI Integrations and the AI settings of Account Settings meet decision
  0016's evidence rule.
- Captures C212, C213, C215, C216, C217, C225 and C284 replay once
  recorded.
- `make gate` passes at 95% in total and 90% per package.

## P25b: Intent

Decisions: [0019](../research/decisions/0019-ai-provider-boundary.md), [0009](../research/decisions/0009-policy-engine-opa.md), [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0010](../research/decisions/0010-state-backend.md).

**Depends on:** P25, P14.

Intent projects: AI-driven resource operations through worker runs, with
policies, locks, review and export to a stack.

**Tasks**
1. Intent projects and configuration: `intentProjects`, `intentProject`,
   `intentProjectCreate`, `intentProjectUpdate`, `intentProjectDelete`,
   `intentProjectActive`, `intentProjectActivate`, `intentProjectEnable`,
   `intentProjectDisable`, `intentProjectUnlock`,
   `intentProjectConfigAdd`, `intentProjectConfigUpdate`,
   `intentProjectConfigDelete`, `intentProjectHcl`,
   `intentProjectAttachWorkerPool`, `intentProjectDetachWorkerPool`,
   `intentProjectAttachablePolicies`, `searchIntentProjects`,
   `searchIntentProjectsSuggestions`, `workerPoolSearchIntentProjects`,
   `workerPoolSearchIntentProjectsSuggestions`,
   the public worker pool's `searchIntentProjects` and its suggestions,
   `awsIntegrationIntentProjectAttach`,
   `awsIntegrationIntentProjectDetach`, `policyIntentProjectAttach`,
   `policyIntentProjectDetach`. A project takes a name, description,
   space, worker pool (the public worker pool when none is named), an
   optional runner image and labels, as Spacelift's console asks
   ([32](../research/reference/32-spacelift-console-survey.md) section 13).
2. Resources and operations with `INTENT` policies and review:
   `intentModuleResources`, `intentPolicyInputSchema`,
   `intentResourceDependencyAdd`, `intentResourceDependencyRemove`,
   `intentResourceOperationReview`, `intentResourceStateEject`,
   `intentProjectSearchIntentResources`,
   `intentProjectSearchIntentResourcesSuggestions`,
   `intentProjectSearchIntentResourcesOperations`,
   `intentProjectSearchIntentResourcesOperationsSuggestions`,
   `searchIntentResources`, `searchIntentResourcesSuggestions`,
   `searchIntentResourcesOperations`,
   `searchIntentResourcesOperationsSuggestions`, `stackCreateFromIntent`.
   An Intent operation reaches the project's worker pool through
   `runsapi`, so workers claim it on the same path as every other job
   ([declared graph](repo-layout.md#declared-graph)); provider signatures
   are verified on the worker (DV-074).
3. Conversations: `intentChatConversations`, `intentChatConversation`,
   `intentChatConversationCreate`, `intentChatConversationUpdate`,
   `intentChatConversationDelete`, `intentChatConversationTranscript`;
   the hosted `intent` tool. Records DV-070.
4. Feature: `ai/intent_projects.feature` (`@tofu`, lock contention, allow,
   deny and review, import and create through a worker, export to a stack).

**Exit criteria**
- Intent meets decision 0016's evidence rule, and `/intent/mcp` answers
  `404`.
- Captures C214 and C218 to C224 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P27: Reference deployments and packaging

Decisions: [0020](../research/decisions/0020-reference-deployments-and-packaging.md), [0006](../research/decisions/0006-authentication-and-tokens.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0005](../research/decisions/0005-persistence-postgresql.md), [0017](../research/decisions/0017-observability-and-health.md), [0004](../research/decisions/0004-repository-architecture.md), [0008](../research/decisions/0008-run-execution-and-worker-protocol.md), [0016](../research/decisions/0016-testing-and-acceptance.md).

**Depends on:** P24c, P25b, P18b. Task 1 depends only on P14 and P15 and
is built ahead of the rest of the phase.

The installation's cloud identities, the release artefacts, the reference
deployments and the upgrade and recovery rules that make infraweave
installable and upgradable, as decision 0020 lists them.

**Tasks**
1. Installation identities, as decision 0020 § "Installation identities"
   defines them:
   - `deploy/terraform/modules/<cloud>/server-identity` for `aws`, `azure`
     and `gcp`: one identity per process mode, created or taken, with the
     integration grants, and the issuer and subject the other clouds
     trust as outputs; the trust in each target cloud,
     `deploy/terraform/modules/aws/cross-cloud-role`,
     `deploy/terraform/modules/azure/operator-application` and
     `deploy/terraform/modules/gcp/integration-project`;
   - the installation's one operator application as the owner of every
     integration application on every host, with `cloud.azure.identity`
     `azure` for a server hosted on Azure;
   - the dedicated Google Cloud integration project, documented as
     required wherever `cloud.gcp.project` is;
   - `infraweave uninstall`, which deletes through the API each
     organization's stacks and integrations and then the organization, and
     then any Entra application or Google service account the installation
     created that a failed call left;
   - `deploy/terraform/examples/<cloud>/worker-pool-launcher-identity`
     around P14's worker modules;
   - the lab's hosting roots and one-time roots calling these modules, and
     the live cloud credential federation proofs on each hosting
     environment, with P15's delivery record.

   Feature: `deploy/uninstall.feature` (`@postgres`).
2. Release: archives for every platform of the Makefile's `PLATFORMS` with
   `SHA256SUMS` and a Sigstore bundle per file; the distroless server image
   with the console embedded (the build fails when the embedded directory
   has no `index.html`), which runs in FIPS 140-3 mode by default so no
   separate FIPS image ships; the runner images under `deploy/images/`, one
   per vendor image decision 0008 defines after P20 and P20b; one image per
   first-party Flows app version listed in infraweave's first-party app
   registry. All are signed with keyless Sigstore from
   `release-please.yml`, carry SLSA provenance and an SPDX SBOM, and the
   release workflow verifies each before it publishes. Records DV-076 and
   DV-100.
3. Launcher distribution: `GET /downloads/launcher/<version>/linux-<arch>`,
   its `SHA256SUMS` and Sigstore bundles, served from
   `/usr/share/infraweave/launcher/` in the server image so an air-gapped
   install uploads nothing. Records DV-077.
4. Charts: `deploy/helm/infraweave` (`serve` and `scheduler`, decision
   0020's values with `values.schema.json` rejecting unknown keys,
   `publicWorkerPool.enabled`, `migrations.mode`) and
   `deploy/helm/infraweave-workers` (`infraweave launcher`, and P14's
   Kubernetes controller with its CRDs), both at `oci://ghcr.io/weaveplatform/charts/`.
   `deploy/compose/compose.yaml`. `deploy/terraform/modules/<cloud>` for
   AWS, Google Cloud and Azure with examples, each calling task 1's
   `server-identity`, setting `database.iam_auth` to its cloud's value over
   TLS and granting each process mode exactly decision 0020's permissions; `deploy/check.sh` in
   the gate. Features: `deploy/compose.feature`, `deploy/helm.feature`
   (`@kubernetes`, k3s at its latest release). Records DV-075.
5. Upgrades and recovery: the `upgrade_floor` per stream, so a skipped
   major refuses to migrate and names the version to install first;
   mixed-version operation of N and N-1; the order infrastructure,
   `migrate up`, server process modes, launchers; backup and restore
   guidance for PostgreSQL, object storage and the key root. Feature:
   `deploy/upgrade.feature`. Operations: `debugInfo`, `installationId`
   (Debug and Infrastructure tags).

**Exit criteria**
- The identity submodules pass `tofu test`; on each of the `aws`, `azure`
  and `gcp` hosting environments the server reaches the other two clouds
  with no stored key or client secret, every Entra application it creates
  is owned by the installation's operator application, every Google
  service account it creates is in the integration project, and the
  cloud credential federation proof passes all 27 combinations live with
  its teardown deleting through the API every stack and integration the
  run created, each read back as a `404`, before the run's organizations.
- `deploy/uninstall.feature` passes: `infraweave uninstall --delete`
  removes every organization through the API and leaves none of the Entra
  applications and Google service accounts the installation created.
- `deploy/check.sh` passes, a tracked run finishes on the Compose file and on
  the Helm chart, and the previous release and the candidate serve one
  database together.
- Debug and Infrastructure meet decision 0016's evidence rule: `debugInfo`
  and `installationId` each have a `@case:success`, a `@case:denial` and a
  `@case:failure` scenario.
- Every published artefact verifies with `cosign verify` against the
  release workflow's identity.
- Captures C243 to C250 replay once recorded.
- `make gate` passes at 95% in total and 90% per package.

## P28: Capture replay and qualification

Decisions: [0016](../research/decisions/0016-testing-and-acceptance.md), [0021](../research/decisions/0021-capability-scope-and-supersession.md), [0002](../research/decisions/0002-reference-sources-and-licensing.md).

**Depends on:** P27, and an account Spacelift has authorized for captures.

Every behaviour that infraweave tested against its own recorded choice is
checked against Spacelift where a capture can settle it, report 26 is
qualified against the tests, and the console survey's open items
([32](../research/reference/32-spacelift-console-survey.md)) are closed.

**Tasks**
1. Take the open captures of report 30 in an account kept for captures and
   used for nothing else. API captures record the request and the response;
   console captures (C273 to C287 among them) record the page together with
   the GraphQL operation names the browser's request bodies carry, then the
   API exchange of each operation, so every capture replays the same way.
   Before using any console control, read it, since some act on click
   rather than opening a form (report 32 section 6.5).
2. Redact each exchange (account and user names, IDs, tokens, secrets and
   host names) and check it in under `test/fixtures/captures/<behavior>/` with
   its `expect.yaml`; mark the record resolved in `open-questions.json`,
   and change each report's *(unverified)* marker for it to **[C]** with
   the capture's date. A capture no authorized account can take is
   resolved as unobtainable, its question saying why.
3. `TestAccCaptures` replays every `expect.yaml` against `infraweave all`;
   a failing expectation is a parity bug, fixed in the owning domain, or
   kept as a deviation record with its reason when infraweave keeps its
   choice.
4. Amend in place each decision whose behaviour a capture changes, with its
   deviation record; amend the report 26 cells decision 0021's constraints
   name (section 7.8's MQTT transport, section 7.7's legacy AWS mutations).
5. Run the `nightly` suite on the newest PostgreSQL, Terraform, OpenTofu,
   Terragrunt, Pulumi, kubectl and Ansible releases and close what it
   finds.

**Exit criteria**
- Every capture of report 30 is replayed or resolved as unobtainable with
  its reason.
- `specref parity --states --check` shows no tag or Terraform record of
  [capabilities.json](../data/capabilities.json) in `missing` or `partial`,
  and every served operation has a `@case:success`, a `@case:denial` and a
  `@case:failure` scenario.
- `make gate` passes at 95% in total and 90% per package.
