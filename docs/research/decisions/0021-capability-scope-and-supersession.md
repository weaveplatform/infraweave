# 0021: Capability scope, features and tiers

Status: Accepted

## Context

The research set fixes one scope rule before any design: infraweave mirrors
everything Spacelift lets a user do, at every tier, and leaves out only an
interface that a newer Spacelift interface supersedes, with evidence
([README](../README.md#decisions-fixed-before-writing)). infraweave mirrors
capability, not interface: Spacelift is the reference foundation, and
infraweave's own surfaces use infraweave's names. Report 26 applies the rule
row by row. It gives every tag, Terraform resource and data source an
availability state, and lists the exclusions it found in its
[supersession boundaries](../reference/26-scope-and-tiers.md#7-supersession-boundaries).
Four product questions depend on the rule:

| Question | Report 30 entry |
|---|---|
| Which deprecated or superseded interfaces does infraweave serve? | PD-02 |
| Are capabilities known only from the schema and Bruno (scans, Origin, `BLOB`, the server side of plugin templates) built? | PD-03 |
| Where Spacelift's docs and its own clients disagree, which does infraweave's CLI (`infraweavectl`) follow? | PD-04 |
| Does infraweave gate features by Spacelift's editions and its 31 `BillingTierFeature` values? | PD-05 |

The maintainer's requirement for PD-05 is that every feature carries a tier
from the start, that billing is itself a feature, and that an installation
behaves as Enterprise until an operator turns billing on. One installation
hosts many organizations, each one agreement covering one or more accounts
([0007](0007-authorization-spaces-and-roles.md#tenancy)), so a tier is
something each organization has and its accounts share.

Five facts shape the answers:

- **Deprecation evidence is uneven.** The schema marks deprecated output
  fields and enum values, but the snapshot carries no input-field
  deprecations (PD-15), and some interfaces have no schema element at all: a
  worker transport, an endpoint path, a Terraform resource, a client.
  Sources sometimes disagree, such as the docs deprecating the
  `INITIALIZATION` policy type while the schema keeps it live
  ([26 section 7.3](../reference/26-scope-and-tiers.md#73-policy-types)).
- **Some operations exist only because Spacelift runs a service.** Billing
  subscriptions, the Spacelift-provided AI integration, the Origin app and
  the Azure Entra application are all backed by something Spacelift
  operates ([04 section 3.3](../reference/04-platform-api-inventory.md#33-billing),
  [12 section 3.1](../reference/12-cloud-integrations-and-oidc.md#31-behaviour)).
- **Self-hosted Spacelift is narrower than SaaS.** It has no public worker
  pool, no Azure or GCP integration and no hosted AI integration
  ([26 section 2.3](../reference/26-scope-and-tiers.md#23-self-hosted)).
- **Spacelift's gates are partly published.** Report 26 gives each tag and
  each `BillingTierFeature` value the lowest plan the docs or the pricing
  page name, and marks the rest "Not stated"
  ([26 section 3](../reference/26-scope-and-tiers.md#3-billingtierfeature),
  [section 4](../reference/26-scope-and-tiers.md#4-capability-table-api-tags)).
  The pricing page lists Free, Starter, Business and Enterprise; Starter's
  full feature set is published only in part (C260).
- **`BillingTierFeature` is a billing artefact, not a feature list.** Some
  values name a Spacelift product (`SPACELIFT_INTELLIGENCE`), some are
  quantities or add-ons (`UNLIMITED_SEATS`, `ADDITIONAL_PUBLIC_WORKER`), one
  is deprecated (`AUDIT_WEBHOOKS`), and its pairing with operations is
  inferred by name (C14, C121, C122).

## Decision

### The scope rule

A capability is in scope when any of these names it: the specification
reference, the docs, the Terraform provider, spacectl, or another published
Spacelift client. It stays in scope unless it passes the supersession test
below. None of these, alone, excludes a capability:

| Not a reason to exclude | Example |
|---|---|
| No docs page | scans, the `BLOB` provider ([21 section 5](../reference/21-resources-scans-search.md#5-scans)) |
| Deprecated by one source while an equal or higher source keeps it live | the `INITIALIZATION` and `TASK` policy types; `TerraformWorkflowTool.OPEN_TOFU` ([20 section 3.1](../reference/20-vendors.md#31-workflow-tool)) |
| Kept "for backward compatibility" with a newer path recommended | per-stack webhooks ([19 section 7](../reference/19-events-notifications-audit.md#7-stack-and-module-webhooks)); the per-stack Slack subscription |
| Missing from self-hosted Spacelift | the public pool, the Azure integration, hosted AI |
| Backed by a Spacelift-operated service | handled by the vendor-bound rule below, not by exclusion |
| Cost, a missing UI, or a tier price | blueprints, the provider registry |
| UI support only | saved filters, search suggestions, forms |

### The supersession test

An interface is **superseded**, and infraweave does not build it, when one of
these rules holds and no source of equal or higher rank
([README](../README.md#target-version-and-sources)) contradicts it:

| Rule | Condition | Examples at the baseline |
|---|---|---|
| S1 Retired | Spacelift removed or disabled it for every account, or the schema says it is no longer used | `ACCESS` policies (disabled 2026-05-30); `RunState.PENDING`; the `STACK_WEBHOOK_*` and `STACK_ROLE_BINDING_*` actions marked disabled |
| S2 Schema-deprecated | The schema deprecates it and names a replacement that infraweave serves. For input fields, which the snapshot cannot mark (PD-15), a changelog deprecation counts | the 35 deprecated root fields of [26 section 7.1](../reference/26-scope-and-tiers.md#71-root-fields-outside-the-reference); the versioned-blueprint family; `ApiKeyInput.admin`; the flat hook fields |
| S2a Shadowed twin | The schema holds a `V2` twin of the same operation, and the reference routes the twin in its place, so both cannot share one REST route | `bitbucketCloudIntegrationCreate`, `bitbucketCloudIntegrationUpdate`, `moduleUpdate`, `terraformProviderVersionRegisterPlatform` |
| S3 Owner-deprecated | It has no schema element, and the source that owns it deprecates it and names a replacement: the docs for a protocol or path, a client's repository for that client | `/intent/mcp`; the MQTT worker transport; the `pulumi-spacelift` provider; the deprecated provider resources of [26 sections 7.6 and 7.7](../reference/26-scope-and-tiers.md#76-gcp-service-account-integration-replaced-by-oidc); the login policy `space_*` rules |

A schema element that the docs deprecate, but the schema keeps live, is not
superseded under S3. It is served, and marked deprecated as described in
the next section.

An interface S2 would supersede is still served when this record keeps it
live to complete a credential issuing path; it carries `deprecated: true`
from the start. The candidates table below names each such interface.

Recording a superseded interface needs four things. Report 26 section 7
holds them:
1. the replacement, which must itself be in scope;
2. the primary evidence and its date;
3. how the replacement covers the original use;
4. how stored data that uses it reaches infraweave. The Spacelift importer
   converts it to the replacement, or reports it as not imported, and never
   drops it silently.

Superseded enum values are left out of infraweave's served schemas. The
served spec lists each one with its replacement under
`x-infraweave-superseded` on the enum. A request that sends one fails input
validation as any unknown value does (decision 0022), and the problem's
`detail` names the replacement.

### Lifecycle of interfaces infraweave already serves

The weekly specification update (decision 0002) surfaces new deprecations as
a diff. When Spacelift deprecates an interface that infraweave already
serves, infraweave follows Spacelift's lifecycle rather than its own:

| Spacelift's step | infraweave's served API |
|---|---|
| Deprecates it, naming a replacement | The operation or field gets `deprecated: true`. Responses carry `Deprecation` ([RFC 9745](https://www.rfc-editor.org/rfc/rfc9745)) with Spacelift's deprecation date, and `Link: <successor>; rel="successor-version"` when the replacement is a route |
| Announces a removal date | Responses also carry `Sunset` ([RFC 8594](https://www.rfc-editor.org/rfc/rfc8594)) with that date |
| Removes or disables it | infraweave removes it as a breaking change: a `feat!` commit, so release-please cuts a major version |

Interfaces that are already superseded when infraweave would first build them
are never built. Interfaces that are deprecated but live (S3's exception),
and those this record keeps live to complete a credential issuing path
(S2's exception), are built, and carry `deprecated: true` from the start.

### Availability states

Report 26's states rest on these definitions. The implementation plan
carries the state of each row forward.

| State | Holds when |
|---|---|
| `implemented` | Every operation of the row is served with behaviour, and meets [0016](0016-testing-and-acceptance.md)'s evidence rule: passing scenarios against real dependencies for a success, a denial and a failure path. Its feature is in the catalogue and its gate is wired. Every capture that blocks it is resolved to a fixture, or its behaviour is recorded as infraweave's choice in a decision record |
| `partial` | Some operations of the row meet `implemented`; the others are `stub` or `missing` |
| `stub` | Every operation is routed and answers 501 from the generated server. A stub is never delivery |
| `missing` | At least one operation has no route |
| `superseded` | The supersession test above holds, with its four recorded items |

Every row also has a **basis**: `documented` when a docs page describes its
behaviour, `schema-only` when only the schema, Bruno or client source does.
A `schema-only` operation carries `x-infraweave-basis: schema-only` in the
served spec. It may reach `implemented`, but its parity claim covers shape
only; the owning decision records each behaviour infraweave chose.

### Deprecated and superseded candidates (PD-02)

| Candidate | Rule | Disposition |
|---|---|---|
| `ACCESS` policies and `STACK_ACCESS` | S1 | Not served. The value is absent from `PolicyType`. The importer reports access policies as not imported and points to space role bindings |
| `policyCreate`, `policyUpdate`, `policySimulate` | S2 | Not served; the `v2` forms are |
| The versioned-blueprint family | S2 | Not served; templates are. Single-body blueprints and `blueprintWithGroup*` are served ([26 section 7.2](../reference/26-scope-and-tiers.md#72-the-versioned-blueprint-api-replaced-by-templates)) |
| Legacy per-stack AWS role: provider resources `spacelift_aws_role`, `spacelift_stack_aws_role` | S3 | Not in infraweave's provider |
| Legacy per-stack AWS role: mutations `stackIntegrationAwsCreate` and `stackIntegrationAwsDelete` | live in the schema | Served and marked deprecated. `AwsIntegration.legacy` is true for integrations they create, and the importer keeps such integrations as they are |
| Legacy GCP service-account integration: mutations `stackIntegrationGcpCreate` and `stackIntegrationGcpDelete`, field `StackIntegrations.gcp` | S2, kept live by this record | Served and marked deprecated: a stack's dedicated service account and `GOOGLE_OAUTH_ACCESS_TOKEN`, as Spacelift's hosted product serves it; the OIDC federation token remains the recommended path. Its worker-generated mode is decision 0006's ([Google Cloud integration credentials](0006-authentication-and-tokens.md#google-cloud-integration-credentials)) |
| Legacy GCP service-account integration: provider resources `spacelift_gcp_service_account`, `spacelift_stack_gcp_service_account` | S3 | Not in infraweave's provider |
| Per-stack and per-module webhooks | in scope | Served, on the same delivery path as named webhooks ([0015](0015-events-notifications-webhooks-audit.md)) |
| Per-stack Slack subscription | in scope | Served: one message per run, edited at each state (report 19 section 4) |
| `/intent/mcp` | S3 | Not served; `/mcp` is ([0019](0019-ai-provider-boundary.md)) |
| The standalone `spacelift-intent` stdio server | S3 | Not mirrored: the repository is archived and points to the hosted tools. Local stdio clients use `infraweavectl mcp`, which forwards to `/mcp` (0019 answers PD-10) |
| `ApiKeyInput.admin` | S2, through the changelog | Not accepted. Admin keys come from a `space-admin` binding on the account's top space (decision 0007) |
| `RunState.PENDING` | S1 | Absent from the served enum |
| The stack `administrative` flag | S1 for its behaviour; the field is live in the schema | Served, marked deprecated and ignored: `StackInput.administrative` is accepted and reads back `false` (decisions 0007 and 0022) |
| `WebhooksIntegration.secret`, `NamedWebhooksIntegration.secret` | S1 for its value; each field is live in the schema | Served, marked deprecated, always an empty string ([0015](0015-events-notifications-webhooks-audit.md)) |
| `TerraformWorkflowTool.OPEN_TOFU` | live in the schema | Served, marked deprecated for stacks only, since modules and Terragrunt still need it |
| `INITIALIZATION` and `TASK` policy types | live in the schema | Served and marked deprecated. The aliases `TASK_RUN` (of `TASK`) and `TERRAFORM_PLAN` (of `PLAN`) are S2 and not served ([26 section 7.3](../reference/26-scope-and-tiers.md#73-policy-types)) |
| MQTT worker transport | S3 | Not served, neither the SaaS IoT Core endpoint nor a self-hosted broker: long-poll is the replacement and the self-hosted v7.1.0 release deprecates the built-in broker too ([10 section 4.2](../reference/10-workers-and-execution.md#42-transports)). Decision 0008 owns the worker protocol and answers PD-06 |
| `pulumi-spacelift` | S3 | No infraweave Pulumi provider. Pulumi users bridge infraweave's Terraform provider ([06 section 7.1](../reference/06-spacectl-and-clients.md#71-pulumi-provider)) |

### Schema-only capabilities (PD-03)

These are in scope, built to the schema's shape, with `basis: schema-only`.
Each behaviour infraweave chooses where the sources are silent is recorded in
the owning decision. When capture C11 or a docs page later describes the
behaviour, it replaces infraweave's choice through the lifecycle above.

| Capability | Built as |
|---|---|
| Scans ([21 section 5](../reference/21-resources-scans-search.md#5-scans)) | Scan configurations and scan runs executed on workers like any run, recording discovered resources against managed entities; the `scans` capability |
| `BLOB` source provider ([11 section 10](../reference/11-vcs-integrations.md#10-other-source-providers-in-the-enum)) | Commit archives read from S3 or S3-compatible storage with the schema's three authentication methods; the access key is sealed (decision 0013) |
| Origin integration (same section) | Spacelift backs it with its own global app. infraweave reads an operator-registered Origin app from `vcs.origin` configuration; without one, `originIntegrationInstallURL` answers `installation-unsupported` |
| Plugin templates, server side ([25 section 2](../reference/25-other-integrations.md#2-plugins)) | Custom templates as the schema describes. Global templates are loaded from `spacelift-io/plugins` (MIT) at a pinned commit, with its notice under decision 0002's rules, plus any directory the operator adds in `plugins.catalog_paths` |

### The feature catalogue (PD-05)

Every feature of infraweave is an entry in one catalogue, the register
[docs/data/features.json](../../data/features.json), its one source. The
`features` domain (decision 0004 places it) compiles it in:
`make generate` writes `internal/features/core/catalogue/catalogue.gen.go` from the
register, and `make verify-generate` fails when that file is stale. An
entry has a name, a kind, a description, the features it requires, the
lowest seeded tier that includes it, its owning phase and, for a feature
in preview, its `preview` member ([feature previews](#feature-previews)). The
`BillingTierFeature` values it covers for parity (the mapping section
below) are the `tier-feature:` records of
[docs/data/capabilities.json](../../data/capabilities.json), which the
generator reads with it. There are three kinds:

| Kind | Gates | Where the gate sits | Examples |
|---|---|---|---|
| Capability | A set of operations. Usually an API tag; finer where Spacelift gates part of a tag | Every operation of every served OpenAPI document carries `x-infraweave-feature` naming exactly one capability | `stacks`, `drift-detection`, `targeted-replan`, `scheduling` |
| Option | One value or mode of a field inside an operation | The schema property carries `x-infraweave-feature` naming the option and the gated value; the catalogue entry names the same field | `aggregated-vcs-checks` (`vcsChecks: AGGREGATED` or `ALL`), `multiple-vcs-integrations` (`isDefault: false`), each IaC vendor (`StackVendor`) |
| Limit | A quantity, as a whole number in a unit the entry states | The domain that creates the counted thing | `seats`, `private-workers`, `public-worker-slots`, `ai-budget` |

An option mark uses `{feature, value}` for one scalar or
`{feature, values: [...]}` for several alternatives at the same property.
`value` and `values` are mutually exclusive. Without either member it gates
any non-null value; omitted or null input does not select an option. Each
alternative is checked by the same entitlement policy. The common VCS create
and update properties mark both `AGGREGATED` and `ALL` this way.

- **Coverage.** Every operation belongs to exactly one capability, and every
  option names its field. The catalogue covers Deploy; Flows, as
  `flows-engine`, `flows-apps`, `flows-agents`, `flows-data-tables`,
  `flows-forms` and `flows-mcp-tools`; the `console`; and each IaC vendor,
  as an option on `StackVendor` such as `vendor-opentofu`. The operator
  API's operations carry `operator`, which no entitlement check refuses,
  because an operator principal belongs to no organization;
  `features.disabled` rejects it as it rejects `billing`, and every tier
  holds it. Flows has no
  switch of its own: it turns off like any other feature, and every Flows
  feature requires `flows-engine`.
- **Names.** Feature names are infraweave's own: lower-case English words
  joined by hyphens, never a Spacelift product or `BillingTierFeature`
  spelling. A capability that covers the rest of an API tag takes the tag's
  name, such as `worker-pools` or `vcs-integrations`, unless that name
  collides with a glossary term: the Billing tag's capability is `usage`,
  because `billing` is the feature below. A name is a public contract,
  since `features.disabled`, the tier object and grants carry it, so
  renaming one is a breaking change.
- **Requirements.** An entry may require other features, such as
  `drift-detection` requiring `private-worker-pools`. A feature whose
  requirement is not in an organization's entitlement is not in it either.
- **Splitting.** When a release moves operations out of a capability into a
  new, finer one, every tier that held the original capability gains the new
  one, so no organization loses an operation it had.

### Tiers

A tier is data: a name, a set of features and a set of limit values. Tiers
are not an ordered ladder. A feature check is set membership, so an operator
can define a tier that holds a Business feature without a Starter one.

infraweave seeds four tiers from report 26. Each feature is placed at the
plan Spacelift documents for it, read from report 26's Plan column with these
rules:

| Report 26 plan | Seeded tiers |
|---|---|
| All, UI support | Every seeded tier |
| Paid | Starter and above. Starter is the lowest paid plan the pricing page describes |
| Starter, Business, Enterprise, from a docs notice, the schema, pricing page or console billing page | That tier and above |
| Starter+ from a docs notice | The plan the pricing page or billing page gives the feature, else Starter |
| Not on Starter, from the schema | Business and above |
| Starter+ from the 2026-10-28 comparison table only | Every seeded tier. That read has no Free or Starter column, so it is no evidence against them |
| Not stated | Every seeded tier: infraweave does not invent a gate. C261 corrects the placement |
| A finer gate inside a row | The finer feature at its own plan, the rest of the row at the row's plan |

An observation of a live account outranks the Plan column: `modules`,
`gpg-keys` and `terraform-providers` are seeded at Free, because a Free
account used all three on 2026-12-19 and was refused only the creation of a
provider version.

Enterprise holds every feature and no limit, including features a release
adds later, and the operator cannot edit or delete it, because it is what
every organization has while billing is off. Enterprise+ is not seeded: it differs from Enterprise only in
how Spacelift installs and supports it (self-hosted, FedRAMP, air-gapped,
escalation), none of which is a feature of infraweave.

Each feature's lowest seeded tier, and each limit's unit and seeded
values, are members of its record in
[docs/data/features.json](../../data/features.json); no value means no
limit. The generated [tiers view](../../implementation/tiers.md) lays them
out tier by tier. Flows, the console, every IaC vendor, `scans`,
`ai-integrations`, `intent` and `organization` (the `Organization` tag,
below) are in every seeded tier.

Where Spacelift publishes no value (Business's "configurable" public
workers), the seed takes the value of the tier below it.

The seed is installed once. After that, the other three tiers are the
operator's data, and the operator can add tiers of its own. A release adds
a new feature to a seeded tier its catalogue entry names only while that
tier still matches its seed.

### Organizations, grants and entitlement

- **One tier per organization.** Every organization (decision 0007) holds
  exactly one tier, and every account of it has the organization's
  entitlement. A new organization gets the installation's default tier,
  Enterprise unless the operator names another with the billing switch.
- **Grants.** The operator can grant an organization a feature its tier
  lacks, or set one of its limits to a value above or below the tier's.
  Grants belong to the organization, apply to all its accounts, and survive
  a change of tier. Nothing in the entitlement is set per account except
  the account limits below. An account's opt-in to feature previews gates
  the previews it uses without changing the entitlement
  ([feature previews](#feature-previews)).
- **Switch-offs.** `features.disabled` stays operator configuration. It
  removes a feature from every organization of the installation:

  ```yaml
  features:
    disabled: [ai-integrations, scans]
  ```

  Strict decoding rejects an unknown name, `billing`, and Spacelift's
  spellings such as `SCANS`, so a typo cannot silently leave a feature on.
  Changes take effect at restart, like any other configuration.
- **Entitlement** is the organization's tier, plus its grants, minus the
  switched-off features, minus every feature whose requirements are not in
  that set. Limit values come from a grant if one exists, else the tier.

### Limits

- **Pooled per organization.** `seats`, `private-workers`,
  `public-worker-slots` and `ai-budget` are counted across all of an
  organization's accounts against the organization's value: one member
  admitted by two accounts holds one seat (0006), and two accounts with one
  private worker each hold two of the pool's private workers.
- **Account limits below the pool.** An organization admin may give an
  account a limit below the pool, through the organization API, in
  `account_limits(account_id, limit_name, value, updated_at)`. A thing that
  would take the account above its limit, or the organization above its
  pool, is refused, whichever is reached first. The sum of account limits
  may exceed the pool, so an account limit is a ceiling, not a
  reservation.
- **Above the pool is refused.** Setting an account limit above the
  organization's value answers `422`, problem `validation-failed`, naming
  the limit, so an account limit never promises more than the agreement
  holds. A pool lowered later below an account limit leaves the limit
  stored; the pool still applies.
- **Counts are live.** Each check counts at the moment of the write in the
  creating transaction, so two accounts racing for the last seat cannot
  both take it: the count locks the organization's entitlement row
  (`SELECT ... FOR UPDATE` on `organization_entitlements`) before counting.
- **Tables.** The `features` domain owns
  `organization_entitlements(organization_id, tier, entitlement_version)`,
  the organization's grants and `account_limits`. They carry the
  organization's and account's IDs as plain columns, since no key crosses
  domains (0004). `access` creates the rows through `features`' `api/` in
  the transaction that creates the organization or account, and `features`'
  purge removes them when the organization or account is deleted.

Cloud choice adds no worker entitlement: EKS, AKS and GKE use the same catalogue.
Business retains three private workers across all accounts/pools/clusters;
Free/Starter retain zero and public slots stay 1/2/2. An explicit organization
grant can permit a four-worker lab. Historical Starter+ reference prose does not
supersede this catalogue. The public account share is required nullable int64
(null unbounded; zero none), with no int32 narrowing or physical-capacity
substitution, as specified by [0008](0008-run-execution-and-worker-protocol.md#pools)
and the [worker contract](../../implementation/worker-pool-contracts.md#identity-public-pool-and-quota).

### Billing

`billing` is the feature that turns entitlement enforcement on. It belongs
to the installation, not to a tier, and it is off by default. While it is
off, no entitlement check runs and every organization, and so every
account, behaves as Enterprise: every feature not in `features.disabled`,
and no limits. Tiers, organization tiers and grants can still be edited, so an operator can prepare them
before switching billing on.

Organizations, tiers, the billing switch, organization tiers and grants
are data, managed only through the operator API: its own OpenAPI document,
`api/operator.openapi.yaml`, served under `/operator/v1`, outside the parity surface because Spacelift has
no counterpart, and reachable only by operator principals (decision 0006
issues their credentials; any other credential answers `401
unauthenticated`). `infraweavectl operator` wraps it with `organization`,
`tier`, `grant` and `billing` commands:

- **`organization create`** takes the organization's slug and name and its
  first account's slug and name, and creates both in one transaction, with
  the default tier and the break-glass credential (0006, 0007).
  **`organization delete`** deletes the organization and all its accounts.
  **`organization break-glass set`** replaces the break-glass credential.
- **`organization tier set`** gives an organization a tier.
- **`tier`** creates, replaces and deletes tiers; **`grant`** grants and
  revokes an organization's features and limit values (a limit grant's
  value may be `unlimited`), and lists what they entitle it to.
- **`billing set`** sets the switch and, optionally, the default tier.

A change takes effect without a restart: each write bumps
`organization_entitlements.entitlement_version` for the organization it touches and
notifies `infraweave_invalidate`, and replicas rebuild their per-organization
entitlement snapshot, which every account of the organization reads, as
they do for authorization (decision 0007); replacing a tier bumps the
version of every organization that holds it. Deleting a tier that an
organization holds or that is the default tier, and editing or deleting
Enterprise, answer `409 invalid-state`; revoking a grant the organization
does not hold answers `404 not-found`.

### The organization API

The `Organization` tag of the served API is the organization admins'
API ([0007](0007-authorization-spaces-and-roles.md#tenancy)), outside the
parity surface because Spacelift has no level above the account. Its
operations take `ORGANIZATION_ADMIN` with the subject `organization`, accept
the organization principals of decision 0006, and belong to the
`organization` capability:

| Resource | Operations |
|---|---|
| The organization | Read; rename; MFA enforcement and the session lifetime (0006) |
| Accounts | List, create (naming the first account admin), claim an unclaimed account, rename, delete |
| Members | List, deactivate, open a link between two members (0006), grant and revoke `organization-admin` |
| Identity providers | List every provider and its kind; create, update and delete them; choose the default per kind |
| Organization keys | List, create, disable, delete |
| Limits and usage | Read the pooled limits and their use; set and clear account limits; usage across the organization's accounts, with no stacks, runs, state or secrets |
| Audit | The organization's audit trail ([0015](0015-events-notifications-webhooks-audit.md#audit-trail)) |

An account route never accepts an organization token, and an organization
route never reveals an account's data.

### What callers see

One chi middleware in `internal/features` runs after authentication and
before the handler. It checks the operation's capability; the handler's
input validation checks options; the domain that creates a counted thing
checks limits.

| Slug (decision [0022](0022-api-errors-and-update-semantics.md)) | When | Body members |
|---|---|---|
| `feature-disabled` (403) | The feature is in `features.disabled` | `feature` |
| `feature-not-in-tier` (403) | Billing is on and the organization's entitlement lacks the feature | `feature`; `tiers`, the names of the tiers that include it, smallest first (fewest features, then name) |
| `limit-reached` (403) | Billing is on and creating the thing would take the account above its account limit or the organization above its pool | `limit`; `scope`, `organization` or `account`, whichever was reached; `value`, that scope's limit |
| `preview-not-enabled` (403) | The feature is a preview and the caller's account has not opted in to feature previews | `feature` |

- `feature-disabled` wins over `feature-not-in-tier`: the operator's
  switch-off is the cause a caller can do nothing about. Both win over
  `preview-not-enabled`, whose cause the account's own admins can remove.
- An option is checked only when a write changes the field to the gated
  value, so a `PATCH` of another field of an aggregated-checks integration
  still succeeds after a downgrade.
- `public-worker-slots` is a concurrency limit: a run beyond it waits in the
  queue rather than failing (decision 0008 schedules the public pool).
- `ai-budget` counts spend in its period and resets when the period ends.
  A request that would spend beyond it answers `limit-reached` like any
  other limit, so a caller sees one problem type for every tier limit.
- A worker that reconnects under its existing registration is not a new
  private worker.

### Downgrade and upgrade

A change of tier, a removed grant or a new switch-off deletes nothing.

- **Gated background work pauses.** A schedule of a feature outside the
  entitlement does not fire, and a queued job of such a feature is completed
  as skipped at dequeue (decision 0011), logged and counted in
  `infraweave.features.skipped`, with no retry.
- **Stored option values stay.** While the organization lacks the option,
  infraweave behaves as if the field held its default.
- **Over a limit, nothing stops and nothing is added.** Existing users,
  keys and workers keep working; creating another answers `limit-reached`
  until the count is below the limit.
- **Upgrading resumes.** Schedules fire again from their next occurrence;
  missed firings are not caught up, so an upgrade cannot start a burst of
  runs.

A Business organization with five schedules and twelve members, all
in one account, moves to Starter:

| Item | On Starter | Back on Business |
|---|---|---|
| The five schedules | Kept; none fires. Reading or changing them answers `feature-not-in-tier` with `feature: scheduling` and `tiers: [Business, Enterprise]` | Fire again from their next occurrence |
| The twelve members | All keep working. An invitation answers `limit-reached` with `limit: seats`, `scope: organization`, `value: 10`, also after two leave: ten is not below ten | No seats limit |

### Feature previews

A feature that infraweave ships before it is generally available is a
preview. Spacelift's four feature-preview operations are served over
infraweave's own catalogue, not over Spacelift's list of previews.

- **The marker.** A preview's catalogue record carries a `preview` member:
  its display `name`, a `description`, a `docsUrl` (an `https` URL) and an
  optional `imageUrl`. `make generate` compiles the member into
  `internal/features` with the rest of the entry. Only a capability or an
  option can be a preview; a limit or the billing switch cannot. A release
  marks only a feature it adds as a preview, never one accounts already
  use, since the marker takes the feature from every account that has not
  opted in. Removing the marker makes the feature generally available to
  every entitlement that holds it.
- **The account's opt-in.** Each account holds one setting, off by
  default, that its account admins (Spacelift's root admins, decision
  [0007](0007-authorization-spaces-and-roles.md)) change through
  `accountSetFeaturePreviewsEnabled`, `POST
  /account/set-feature-previews-enabled`, which takes `ACCOUNT_ADMIN` on the
  `account` subject. A preview reaches an account only while its opt-in is
  on, whether billing is on or off.
- **The gate.** The check sits in the feature lookup that the chi
  middleware, input validation and the dequeue check already make, after
  `feature-disabled` and, with billing on, `feature-not-in-tier`: a preview
  in an account that has not opted in answers `403 preview-not-enabled`
  naming the feature. Opting out deletes nothing. As at a downgrade, a
  preview's background work in that account pauses, a stored preview option
  value reads as the field's default, and opting in again resumes from the
  next occurrence.
- **A member's personal opt-out.** Each member of an account holds a
  personal setting, on by default, that the member changes through
  `featurePreviewSetPersonalEnabled`, `PUT /feature-preview/personal`,
  which takes `AUTHENTICATED` on the `account` subject. It changes only what
  that member's console and `infraweavectl` show: they hide a preview's
  pages and commands while it is not active for the member. The server
  never refuses a request because of it, because features are
  account-scoped. A principal that names no member, such as an API key that
  is not personal or a run's token, has no personal setting: its reads omit
  `personal`, and its `PUT` answers `403 forbidden`. A personal API key acts
  as its owner (decision [0006](0006-authentication-and-tokens.md)), so it
  reads and sets its owner's setting.
- **A member's opt-out of one preview.** A member may also opt out of a
  single preview, or back in, through
  `featurePreviewSetPersonalFeatureEnabled`, `PUT
  /feature-preview/personal/{key}`, which takes `AUTHENTICATED` on the
  `account` subject and answers the same object as the read. The setting is
  kept apart from the opt-out of every preview: changing one leaves the
  other as it was, and a preview is active for the member only while
  neither hides it. It too only changes what the member's clients show. A
  principal that names no member answers `403 forbidden` whatever key it
  names; otherwise a key that names no feature the catalogue marks in
  preview answers `404 not-found`. A preview that `features.disabled`
  switches off keeps the member's setting, which applies again once the
  operator switches it back on.
- **The read.** `featurePreview`, `GET /feature-preview`, takes
  `AUTHENTICATED` on the `account` subject. It answers every preview that
  `features.disabled` does not switch off, in catalogue order. Each one
  carries `key` (its feature name), `name`, `description`, `docsUrl`,
  `imageUrl`, `active` and `personalEnabled`, the member's setting for that
  preview, which is true for a principal that names no member. The object also holds the account's setting
  with `canManage`, true for an account admin; the caller's own setting as
  `personal`; and `visible`, true while the list is not empty. `active` is
  true when the account's entitlement holds the feature, the account has
  opted in and, for a member, the member has opted out neither of every
  preview nor of this one. `unavailableReason` is `PLAN` when the
  organization's entitlement does not hold the feature, whatever the account
  and the member chose, and absent otherwise. Every write answers the same object. The reference's `organization` member and
  `FeaturePreviewOrganizationSettings` schema name Spacelift's account, so
  they are served as `account` and `FeaturePreviewAccountSettings`
  (decision [0001](0001-rest-first-spacelift-surface.md#names), RN-47 and
  RN-48).
- **No previews yet.** The operations and both settings are served while
  no catalogue record carries the marker: the read then answers an empty
  list and `visible: false`, the account's opt-in and the member's opt-out
  of every preview are stored and read back, and every key of the opt-out
  of one preview answers `404`.
- **Storage.** The `features` domain owns
  `account_feature_previews(account_id, enabled, updated_at)`,
  `member_feature_preview_opt_outs(account_id, member_id, updated_at)` and
  `member_preview_feature_opt_outs(account_id, member_id, feature,
  updated_at)`, with the IDs as plain columns (decision
  [0004](0004-repository-architecture.md)). The first is a member's opt-out
  of every preview and the second of one preview; they are independent, so
  changing the first leaves each opt-out of one preview as it was. `features`' purge removes an
  account's rows with the account; `access` removes a member's rows through
  `featuresapi` in the transaction that removes the member from the
  account. A write of the account's setting notifies
  `infraweave_invalidate`, so every replica's lookup applies it at the next
  request, as for an entitlement change.
- **Capability.** The four operations belong to `account-settings`.
  Spacelift gates no part of them, and an operator who wants no previews
  switches off the preview features themselves.

### Vendor-bound operations

An operation backed by a service only Spacelift operates never pretends to
succeed. infraweave offers an operator-supplied equivalent where the
protocol allows one, answers from its own data where the operation is a read
with an honest local meaning, and otherwise refuses with
`installation-unsupported` (403); decision 0022 lists it.

| Operation or service | infraweave's answer |
|---|---|
| `tier` | A tier object in place of the `BillingTier` enum: `name`, `features` (sorted names) and `limits` (a map from limit name to value; an absent limit has no limit). With billing off, the Enterprise tier |
| `tierFeatures` | The organization's entitlement, as infraweave feature names |
| `seats` | The organization's pooled `seats` limit, or no limit, with the organization's count in use; the account's limit when one is set, with the account's count |
| `usage` | Computed from infraweave's own run, worker and login records over the 30 UTC days before today. Its minutes are the `runMinutesUsage` totals, rounded up; its workers are the most private workers registered in any one minute. `allowedMinutes`, the prices and the billing period are `null` and the upcoming invoice is 0 ([19 section 11](../reference/19-events-notifications-audit.md#11-usage-data-and-usage-export)) |
| The usage CSV export | `GET /usageanalytics/csv`, for the callers `usage` serves, from the same records: the trailing 30 days, or the window `since` and `until` name under `runMinutesUsage`'s limits, `until` excluded. `worker-count` has a row for each private pool and minute with workers, `id` being the row's number. `run-minutes` has a row for each state a run entered with `groupBy=run-state`, and with `run-type` a row for each run and day, whose `run_state` is empty. Neither has a zero row. In a module's run the stack columns name the module and `is_stack` is `false` |
| `billableUsage`, `billableLimit` | `installation-unsupported`: no product is billed by its use |
| `billingSubscription`, `onTrialUntil` | `null` |
| `billedExternally` | `true`: no Stripe subscription exists |
| `availableBillingAddons`, `availableSelfServicePlans` | Empty lists |
| `billingSubscriptionCreate`, `billingSubscriptionUpdateV2`, `billingSubscriptionDelete`, `billingSubscriptionUpdateInfo`, `billingSubscriptionUpdateTier` | `installation-unsupported`. An organization's tier changes through the operator API |
| `debugInfo` | infraweave's commit and version; an empty licence |
| `defaultPrivateWorkerPoolRunnerImage` | Spacelift's runner image is Spacelift's own; infraweave answers its Terraform runner image ([0008](0008-run-execution-and-worker-protocol.md)), the image of a Terraform stack's runs, until an account sets its default; an OpenTofu stack's runs use the OpenTofu image |
| Usage reporting to Spacelift | `installation-unsupported`: there is no recipient ([0015](0015-events-notifications-webhooks-audit.md)) |
| The Spacelift-provided AI integration | Decided in [0019](0019-ai-provider-boundary.md) |
| The GitHub Marketplace app | An operator-registered GitHub App, as self-hosted Spacelift requires (decision 0012) |
| The Azure integration's managed Entra applications | Created through the installation's one operator-registered Entra application in `cloud.azure`, which needs permission to create applications in its tenant and owns every application it creates, whatever cloud the server runs on ([0020](0020-reference-deployments-and-packaging.md#installation-identities)). Without one, `azureIntegrationCreate` answers `installation-unsupported`. An integration's `credentialType` decides how its runs authenticate: `CLIENT_SECRET`, the default, gives the application a password the server seals ([0013](0013-secrets-at-rest.md)), hands runs in `ARM_CLIENT_SECRET` and rotates daily; `FEDERATED_CREDENTIAL` gives it no password but one federated identity credential per attached stack, run type and scope, trusting the runs' own OIDC federation tokens ([0006](0006-authentication-and-tokens.md)), which runs present through `ARM_USE_OIDC` and `ARM_OIDC_TOKEN_FILE_PATH`. Entra's limit of 20 federated credentials per application bounds a federated integration's attachments |
| The public worker pool | An optional pool the operator runs for every organization of the installation, with `public-worker-slots` pooled per organization ([0008](0008-run-execution-and-worker-protocol.md#pools), [0020](0020-reference-deployments-and-packaging.md)) |

### Mapping from `BillingTierFeature`

Each value maps to the infraweave features that cover it, so parity stays
traceable. The mapping is the `infraweave.feature` member of the value's
`tier-feature:` record in [capabilities.json](../../data/capabilities.json),
which the generator reads with the catalogue, and a test checks that every
live value has one. A value whose only meaning is a quantity maps to a limit
or a grant that raises one, such as `ADDITIONAL_PUBLIC_WORKER`; a superseded
value, such as `ACCESS_POLICIES`, maps to none and cites its supersession
record.

The first assignment of operations to capabilities starts from report 26's
pairing, which is by name [I], and captures C14, C121 and C122 correct it.

### Docs against clients (PD-04)

Where Spacelift's docs and its released clients disagree, a behaviour the
server enforces, or that the user relies on for security, follows the docs.
infraweave's own clients replace Spacelift's (decision 0001), so for
client-local behaviour infraweave chooses on merit. It prefers the strict
option and never picks silently between conflicting inputs.

| Case | Docs | Client source | infraweave |
|---|---|---|---|
| CLI credential order when several are set ([06 section 2.3](../reference/06-spacectl-and-clients.md#23-credentials-and-sessions)) | token, GitHub, API key | token, API key, GitHub | Two methods set without `INFRAWEAVE_API_PREFERRED_METHOD` is an error naming both; one method set is used as is |
| CLI profile storage (same section) | a file per alias and a `current` link | one `config.json` | One strict YAML file, `$XDG_CONFIG_HOME/infraweave/config.yaml` (`%AppData%` on Windows), with `current_profile` and a `profiles` map, written `0600` in a `0700` directory |
| VCS agent request validation ([11 section 14.6](../reference/11-vcs-integrations.md#146-what-it-proxies-request-validation)) | a strict allowlist | no validation at the pin | The allowlist is on by default; decision 0012 records the agent's flags |

### Self-hosted limits are not inherited

infraweave is self-hosted, but it mirrors SaaS. It keeps the Azure
integration, the public pool as an option, and hosted-style AI defaults
where [0019](0019-ai-provider-boundary.md) allows them. FedRAMP shows the
inverse constraint: no capability may depend on the public worker pool
([26 section 2.4](../reference/26-scope-and-tiers.md#24-fedramp)). Every
acceptance feature that runs work therefore runs it on a private pool.


### Policy delivery gates

P13 implements workflow policy management/evaluation and P13b adds login, TASK,
server INITIALIZATION and tooling. The Policies tag remains partial until every
in-scope operation has success, 403-denial and failure evidence. Superseded
ACCESS/aliases stay absent; live TASK/INITIALIZATION remain deprecated. C48's
workflow-policy entitlement mapping must be captured before its affected gate is
frozen. P18 notification routing and P25 Intent attachments/execution retain their
own feature gates; typed policy inputs do not advertise those workflows early.

## Rationale

- **PD-02, option (b) with a lifecycle, not (a) or (c).** Building an interface
  that is superseded before infraweave reaches it is cost with no user,
  because infraweave's clients are its own (decision 0001). Removing an
  interface that infraweave already serves breaks those clients, though, so
  it follows Spacelift's own deprecation and removal dates rather than
  infraweave's. Option (c), storing `ACCESS` policies without acting on
  them, is rejected: a stored access policy reads as protection it does not
  give.
- **The rule-based test, not "deprecated means excluded".** Deprecation is
  advisory where the schema still lists an element, and the docs and schema
  rank equally, so a disagreement keeps the element live. S3 exists because
  a transport, a path or a client has no schema element, and the owner of
  the interface is the only authority on it.
- **The Google Cloud integration, served though S2 would supersede it.**
  Spacelift's hosted product serves it deprecated, and its self-hosted
  product does not offer it
  ([12 section 5](../reference/12-cloud-integrations-and-oidc.md#5-gcp-service-account-integration-deprecated));
  infraweave serves it so that all three credential issuing paths reach
  all three clouds, since without it no server-assumed or worker-assumed
  path reaches Google Cloud.
- **PD-03, option (a), not stubs.** A 501 is not delivery, and the scope rule
  has no "until documented" clause. The `schema-only` basis keeps the
  weaker evidence visible instead of hiding it behind a stub.
- **PD-05, tiers as data with per-feature switches, not (a) alone or a fixed
  edition setting.** A gate added after clients and data exist is a breaking
  change, so every feature carries a tier from the start. Tiers as data let
  an operator who hosts infraweave for others package it as Spacelift does,
  or differently, without a release; a fixed edition setting could do
  neither, and could not express a single policy switch such as "no AI".
  Per-feature switches keep that policy switch, and give clients and tests
  one real refusal path.
- **Billing off by default.** Most installations serve one company, with
  no commercial relationship between operator and organizations. With billing off
  they run no entitlement checks and see every feature, which is what the
  maintainer asked for, while the gates exist and are tested for those who
  turn billing on.
- **Seeded from Spacelift's documented plans.** Capability parity covers the
  gates too: an operator who switches billing on gets Spacelift's packaging
  without writing it. Where Spacelift publishes nothing, a gate infraweave
  invented would be a restriction with no source, so the feature goes in
  every tier until a capture says otherwise.
- **infraweave's names, with a mapping.** `BillingTierFeature` mixes
  products, quantities, add-ons and a deprecated value, and its spellings
  name Spacelift. Kinds and names of infraweave's own make every gate one of
  three checks; the mapping table keeps each Spacelift value traceable.
- **Every operation in exactly one capability.** A test can then prove that
  nothing is ungated, and an operator can predict what a switch-off does.
- **Downgrade deletes nothing.** A tier change is often temporary or a
  mistake. Pausing work and refusing growth keeps data and running
  infrastructure intact, and an upgrade needs no restore.
- **403 for both new slugs.** Neither is transient: retrying does not help
  until an operator changes the organization, which 429 or 409 would not
  convey.
- **The tier on the organization, the pool across its accounts.** The tier
  is the agreement, and one agreement covers several business entities, so
  entitlement belongs where the agreement is. Pooling the limits charges
  the agreement once for a member who works in two entities, and account
  limits let the organization divide its pool without the operator.
- **An organization API in the served API, an operator API apart.** What
  an organization admin manages is the customer's own data and belongs on
  the customer's surface, under a capability of its own; what the operator
  manages spans customers and stays in a document no customer credential
  reaches.
- **Previews opted into per account, and a personal opt-out that only
  hides.** An account is the data boundary and the unit an account admin
  decides for, so the server's gate is the account's opt-in. A member's
  opt-out cannot change what the server does without letting one member's
  choice break a run or an automation that another member set up, so it
  changes only that member's view. The marker sits on the catalogue entry
  because the catalogue already gates every operation and option, and the
  preview check is one more condition of the same lookup.
- **Refusal over simulation.** A fake billing or Entra success looks like
  progress in a test and fails in production. `installation-unsupported`
  is explicit and testable.
- **PD-04, option (c) with a default.** Following the docs everywhere would
  copy a profile layout that the released CLI no longer uses. Following the
  clients everywhere would copy an agent that validates nothing. A rule
  plus a recorded case keeps both kinds of choice reviewable.
- **Departure from Spacelift:** `tier` returns a tier object instead of a
  `BillingTier` value, and `tierFeatures` returns infraweave feature names.
  The enum names Spacelift's plan generations and cannot express a tier an
  operator defines.
- **Departure from Spacelift:** billing is off by default, so every
  organization behaves as Enterprise; tiers and grants are managed through an operator
  API that has no Spacelift counterpart.
- **Departure from Spacelift:** the tier, grants and limits belong to the
  organization, above the account, and the `Organization` tag has no
  Spacelift counterpart.
- **Departure from Spacelift:** the billing mutations refuse; reads answer
  with local meaning.
- **Departure from Spacelift:** the Azure integration, Origin and global
  plugin templates depend on operator-registered apps and catalogues
  instead of Spacelift's own.
- **Departure from Spacelift:** a superseded enum value is rejected outright
  rather than accepted in a disabled state.
- **Departure from Spacelift:** the CLI refuses ambiguous credentials, and
  stores its profiles as one YAML file.
- **Departure from Spacelift:** feature previews list infraweave's own
  catalogue features, a preview in an account that has not opted in
  answers `preview-not-enabled`, and a member's personal opt-out changes
  only what infraweave's clients show (DV-137).

## Constraints

- **Inferred gate pairing.** The pairing of operations with
  `BillingTierFeature` values, and so the first assignment of operations to
  capabilities, is inferred by name. Until captures C14, C121 and C122
  resolve, some operations may sit in the wrong capability; the effect is
  limited to installations that switch billing on or disable features.
- **Seed gaps.** A docs notice naming Starter+ places nothing on its own:
  it defers to the pricing page or console billing page, else Starter.
  Free's separate API key count is unpublished and not seeded. C260 checks
  `sessions` and `ignored-runs`; C261 checks unstated placements. A correction
  changes data, not the design.
- **Input deprecations.** Input deprecations rest on the changelog until
  the snapshot fetcher requests them (PD-15).
- **Unverified operator equivalents.** Whether Origin supports
  customer-registered apps is unverified (C11). If it does not, Origin is
  refused on every installation, and the gap is recorded in report 26.
- **Superseded data in imports.** Data that uses superseded interfaces
  (legacy AWS integrations, the `legacy` space, access-policy residue)
  reaches infraweave only through the importer. The importer's design is
  outside this record.

## Verification

- **`TestUnitServedDeprecations`** (`api/`) fails when an operation in the
  served spec matches a reference operation that `coverage.md` excludes, or
  that the schema deprecates, without `deprecated: true` in the served spec.
  The weekly update's pull request therefore cannot merge a new deprecation
  silently.
- **`TestUnitSupersededEnums`** fails when a served enum contains a value
  that the `enumValues` member of a superseded record lists, or a value
  that the schema marks deprecated or no longer used unless the value is
  listed as live-but-deprecated in this record. `enumValues` carries the
  values upstream disables without deprecating, such as `PolicyType.ACCESS`
  and the `STACK_WEBHOOK_*` actions, which the schema's deprecation flags
  alone would leave served. `make docs-check` fails when an entry is not a
  value of its enum in the GraphQL inventory.
- **`TestUnitSupersededFields`** does the same for the properties of served
  schemas: it fails on a field that the `fields` member of a superseded
  record lists, or on a field the schema deprecates unless a served record
  keeps it live. A deprecated field whose replacement infraweave serves is
  superseded under S2 without a record of its own, and the served schema
  names it under `x-graphql-omitted` with its replacement. `fields` carries
  the fields of the records above and input fields, which the snapshot
  cannot mark deprecated (PD-15). `make docs-check` fails when an entry is
  not a field of its type in the GraphQL inventory.
- **`TestUnitFeatureCatalogue`** (`internal/features`) fails when:
  - an operation of a served OpenAPI document has no `x-infraweave-feature`,
    or one that names anything but a capability;
  - a gated schema property names anything but an option, or an option's
    catalogue field does not exist;
  - a live `BillingTierFeature` value of the snapshot has no mapping;
  - the seeded Enterprise tier lacks a feature or holds a limit;
  - a `preview` member sits on a limit or the switch, or lacks its name,
    description or `https` documentation URL.
- **`TestUnitPreviewGate`** (`internal/features`), table-driven over a test
  catalogue that marks a capability and an option as previews: an account
  that has not opted in is refused each with `preview-not-enabled`, with
  billing off and on; `feature-disabled` and `feature-not-in-tier` win over
  it; a member's personal opt-out refuses nothing; `active` follows the
  entitlement, the account's setting and the member's.
- **`TestUnitEntitlement`** (`internal/features`), table-driven: tier plus
  grants minus switch-offs, requirements, limit grants above and below the
  tier, and billing off; every account of an organization reads the same
  entitlement.
- **`TestAccPooledLimits`** (`internal/features`, PostgreSQL): two accounts
  of one organization share the `seats` and `private-workers` pools, a
  member admitted by both holds one seat, an account limit refuses before
  the pool does with `scope: account`, an account limit above the pool
  answers `422`, and two concurrent creates for the last seat let one
  through.
- **`TestUnitFeaturesConfig`** (`internal/features`) covers strict decoding
  of `features.disabled`, and the rejection of an unknown name, of
  `billing`, and of `SCANS`.
- **`test/acceptance/features/tiers/features.feature`** (`@postgres`),
  billing off:
  - `tier` answers the Enterprise tier object and `tierFeatures` every
    feature;
  - a disabled `ai-integrations` answers 403 `feature-disabled` on an AI
    route and leaves other routes untouched;
  - a disabled `flows-engine` answers `feature-disabled` on Flows routes;
  - a skipped background job.
- **`test/acceptance/features/tiers/tiers.feature`**, billing on:
  - an account whose organization is on Starter creating a schedule answers
    `feature-not-in-tier` naming Business and Enterprise;
  - a seat beyond the limit answers `limit-reached`;
  - the Business to Starter downgrade above, then the upgrade back;
  - a tier change applies to a running server without a restart, in every
    account of the organization, on another replica than the one written;
  - deleting a tier in use, and editing Enterprise, answer 409;
  - an account credential on the operator API answers 401;
  - `organization create` creates the organization with its first account,
    unclaimed, and the default tier; an organization token reaches the
    `Organization` tag and no account route.
- **`test/acceptance/features/organization/feature_previews.feature`**
  (`@postgres`): an account admin opts the account in and out and a member
  opts out and back in, each read back through `featurePreview` and on
  another replica; a non-admin's opt-in answers 403 naming
  `ACCOUNT_ADMIN`; an API key that is not personal reads no `personal` and
  its personal opt-out answers 403 `forbidden`; with no preview in the
  catalogue, `featurePreview` answers an empty list and `visible: false`.
- **`test/acceptance/features/cli/operator.feature`**: `infraweavectl
  operator` drives the operator API against `infraweave all`, printing each
  answer, and a refused change's problem.
- **`test/acceptance/features/tiers/billing.feature`**: every Billing
  operation answers as the vendor-bound table says, and each mutation
  answers 403 `installation-unsupported`.
- **`test/acceptance/features/tiers/deprecation.feature`**: a
  deprecated-but-live operation, such as creating an `INITIALIZATION`
  policy, carries `Deprecation`; a superseded value, such as policy type
  `ACCESS`, fails validation with the replacement named.

  TASK and INITIALIZATION notices use the explicit infraweave deprecation date 2026-11-21 UTC
  (`Deprecation: @1795219200`), when their gates were implemented as deprecated
  functionality. No upstream start date is asserted; this project date is not
  an upstream compatibility claim (DV-136). Known management responses, task
  requests evaluating TASK, and single-run reads with INITIALIZATION receipts
  carry the notice and the corresponding migration-document link. Ordinary policy-free tasks remain
  supported. No unannounced removal date is encoded in `Sunset`.
- **The availability-state check.** `specref parity --states --check`
  ([0016](0016-testing-and-acceptance.md)) fails when a record of
  [capabilities.json](../../data/capabilities.json) claims a state the tests
  do not show. It also fails on:
  - a `superseded` row without its four recorded items;
  - a `schema-only` operation without `x-infraweave-basis`.

## References

- [README: decisions fixed before writing](../README.md#decisions-fixed-before-writing),
  [sources and ranking](../README.md#target-version-and-sources).
- [26: availability states](../reference/26-scope-and-tiers.md#12-availability-states),
  [plan vocabulary](../reference/26-scope-and-tiers.md#13-plan-vocabulary),
  [editions](../reference/26-scope-and-tiers.md#2-editions),
  [`BillingTierFeature`](../reference/26-scope-and-tiers.md#3-billingtierfeature),
  [API tags](../reference/26-scope-and-tiers.md#4-capability-table-api-tags),
  [supersession boundaries](../reference/26-scope-and-tiers.md#7-supersession-boundaries).
- [30: product decisions](../reference/30-open-questions.md#product-decisions)
  PD-02, PD-03, PD-04, PD-05 and PD-15; captures C11, C14, C121, C122, C260 and C261.
- [01: what is out of scope](../reference/01-spacelift-landscape.md#13-what-is-out-of-scope).
- [09: deprecated policy types](../reference/09-policies.md#12-deprecated-types-and-their-replacements).
- [14: API key fields](../reference/14-spaces-rbac-and-identity.md#81-types-and-fields).
- [22: the MCP endpoint](../reference/22-intelligence.md#71-endpoint-and-transport).
- [GLOSSARY](../../../GLOSSARY.md): feature, capability, option, limit,
  tier, grant, entitlement, billing, installation, root, organization,
  account, member, operator.
- Decisions 0001, 0002 and 0003; decisions 0004, 0006, 0007, 0008, 0011,
  0012, 0013, 0019 and 0022, written alongside this one.
- [RFC 9745](https://www.rfc-editor.org/rfc/rfc9745) (`Deprecation`),
  [RFC 8594](https://www.rfc-editor.org/rfc/rfc8594) (`Sunset`).
