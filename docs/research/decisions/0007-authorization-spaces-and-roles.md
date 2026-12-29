# 0007: Authorization: spaces and roles

Status: Accepted

## Context

Spacelift authorizes per space. Spaces form one tree under `root`; a role is a
set of `Action` values; a role binding grants a role to an actor in a space and
every space below it; read access also climbs to parents that inherit
entities; stacks read their own space without any binding; and an action no
role grants can still be allowed by the legacy access level named as its
fallback ([14](../reference/14-spaces-rbac-and-identity.md#1-model-in-one-page)).
Two authorization schemes exist side by side: Identity Access Management
(`MANAGED_USERS`), where bindings decide, and `LOGIN_POLICIES`, where a Rego
policy assigns roles at login and the result is frozen for the session
([14 section 5](../reference/14-spaces-rbac-and-identity.md#5-authorization-strategies)).
Access policies, the older per-stack Rego rules, are disabled and superseded
([26 section 7.4](../reference/26-scope-and-tiers.md#74-access-policies-and-legacy-access-rules-replaced-by-spaces-and-rbac)).

On Spacelift, keeping customers apart is the service operator's concern,
outside the product's model, and a customer's account is the top of
everything. infraweave is self-hosted, one deployment may serve several
customers that must not see one another's data, and one customer may run
several business entities under one agreement, such as a UK arm and a US
arm. Tenancy is therefore part of authorization rather than an accident of
deployment.

infraweave needs one evaluator that answers three questions the same way
everywhere: may this principal perform this action on this subject; which
spaces may it act in, for list filtering; and why, for the grant views
(`RESIDENT`, `PROPAGATED`, `INHERITED`). Decision
[0006](0006-authentication-and-tokens.md) supplies the principal.

## Decision

### Tenancy

infraweave's tenancy is root, organization, account and spaces, in the
glossary's sense ([GLOSSARY](../../../GLOSSARY.md)).

| Level | What it is | What it holds |
|---|---|---|
| Root | The installation's immutable top node. Only operators act on it | Organizations, and nothing else |
| Organization | A customer's agreement with the installation | Its tier and grants ([0021](0021-capability-scope-and-supersession.md)), its pooled limits and account limits, its members and identity providers ([0006](0006-authentication-and-tokens.md)), its organization keys, and one or more accounts |
| Account | A separate business entity within an organization, and the data boundary. Spacelift's account maps onto it | Its spaces, users, groups, roles, bindings, API keys, settings and data |
| Space | A node of the account's tree, as on Spacelift | The account's entities |

- **Tables.** `organizations(id, slug, name, created_at)`, whose tier and
  entitlement version sit in the `features` domain's
  `organization_entitlements` (0021), and
  `accounts(organization_id, id, slug, name, authz_version, claimed_at,
  created_at)`.
  Slugs are immutable and names can be renamed. A slug is 1 to 63
  lower-case letters, digits and single hyphens, starts with a letter and
  does not end with a hyphen; `root` and `legacy` are reserved, because
  the top space takes the account's slug where Spacelift says `root`, and
  `legacy` is the slug of the space beneath it. Account slugs are
  unique across the installation, because the registry namespace
  ([0014](0014-module-and-provider-registry.md)) and the federation audience
  (0006) are installation-wide. Organization slugs are unique among
  organizations, and an organization and its first account may share a
  slug. Every account-scoped table carries `account_id`, and every query
  filters by the principal's account; organization-scoped tables carry
  `organization_id`.
- **The principal fixes the account.** Every credential that reaches
  account data is issued for one account (decision 0006 issues them), so a
  request never names the account it acts in. A member works in one account
  at a time and switches accounts by taking a new session (0006). The
  `Account` tag's reads (`id`, `name`, `type`) therefore answer the
  principal's account. `type` is always `ORG` (DV-115): the reference's
  `AccountType` is the type of the GitHub owner a Spacelift account was
  created for, and every infraweave account belongs to an organization.
- **Accounts never see each other.** An entity of another account answers
  `404`, as one the caller cannot read does, between accounts of one
  organization as across organizations. No role, binding, admin flag or
  organization role reaches across accounts.
- **Public modules and providers** are not an exception: `modulePublish`
  and a public provider make them readable anonymously, by anyone, as
  decision 0014 says, which reveals nothing that belongs to one account
  alone.
- **The one exception: module shares.** A module may be shared with another
  account of the same organization (decision 0014). The consumer reads only
  the `SharedModule` fields and downloads the module's versions; nothing
  else of the source account becomes visible. The organization's
  entitlement must include `module-sharing`. Revoking the share hides the
  module from the consumer at once, and a run already in flight finishes
  with what it has downloaded. A share naming an account of another
  organization answers `422`, problem `validation-failed`.
- **Nothing inherits from root or from the organization.** No policy, role,
  binding, context, integration or setting placed above an account applies
  inside it. What an account takes from its organization is not account
  data: the entitlement, the limits, the members and their authentication.
  Organization-wide policies are a possible later catalogue feature, and
  this record does not decide them.
- **Organization admins.** An organization admin is a member holding the
  organization role `organization-admin`, a row of
  `organization_admins(organization_id, member_id, created_by,
  created_at)`, or a sign-in that holds it without a row: an identity
  provider's `adminLogin`, a GitHub organization admin and the break-glass
  admin (0006). Organization admins create,
  rename and delete accounts; manage members, identity linking, identity
  providers, MFA and the session lifetime (0006); set account limits and
  read usage across the organization's accounts (0021); and hold
  organization keys. They see none of any account's stacks, runs, state or
  secrets: the organization role grants nothing inside an account, and an
  organization admin who works in an account is admitted to it like any
  other member. The `Organization` tag's operations carry the pseudo-action
  `ORGANIZATION_ADMIN` and the subject `organization` (below).
- **The operator runs the installation.** The operator creates and deletes
  organizations, gives each its tier and grants, and issues the public
  worker pool's token, through the operator API (0021), and sets
  `features.disabled` in the installation's configuration. An operator
  principal holds no role in any organization or account and reads no
  account's stacks, state or secrets.
- **Creating an organization** creates its first account in the same
  transaction, and the operator sets the break-glass credential it holds
  (0006). The operator names no member, because a member exists only once
  one of the organization's identity providers asserts it, and naming one
  by email would be the email match 0006 refuses. The break-glass admin
  configures the first identity provider, whose `adminLogin` then signs in
  as an organization admin.
- **Claiming an account.** The first account starts unclaimed: no principal
  holds a binding in it. An organization admin claims it once, naming the
  member that gets `space-admin` on its top space as an ordinary binding,
  a row of `role_bindings` written in the claim's transaction, that
  account admins can later remove. A claimed account stays claimed
  (`accounts.claimed_at`), so removing every account admin later never
  reopens it to the organization role; claiming it again answers `409`,
  problem `invalid-state`.
- **Creating an account** seeds its top space, its `legacy` space and its
  system roles, and binds `space-admin` on the top space to the member the
  creating organization admin names, a row of `role_bindings` written in
  the creation's transaction, so an account an organization admin
  creates is claimed at creation. Deleting an account deletes its data:
  the account answers `404` and its sessions and keys stop at once, and
  each domain then purges its rows in the background
  ([0004](0004-repository-architecture.md#repository-shape-a-modular-monolith)).
  Deleting the last account of an organization answers `409`, problem
  `invalid-state`, and deleting an organization deletes its accounts the
  same way.
- **Organization roles reach only the organization's own operations.** The
  `Organization` tag and the reference's `SSO` tag need
  `organization-admin`, reads included, because both describe what every
  account of the organization shares. Spacelift's account admin managed
  SSO for its account; an infraweave account admin without the
  organization role gets `403`, problem `forbidden`.
- **The console** shows the organization level only once the organization
  has a second account, or in organization settings
  ([0023](0023-console.md)); an organization with one account reads as a
  single account.

### Spaces

- **Table** `spaces(account_id, id, slug, name, description, labels text[],
  inherit_entities, parent_id, created_at)`, unique `(account_id, slug)`,
  with `parent_id` null only for the account's top space.
- **The top space.** Every account's tree has one top space, the space
  Spacelift calls `root`. Its slug, and so its ID on the wire, is the
  account's immutable slug, so no space ID says root, and one ID names the
  same space in exports, OIDC subjects and imports. Its key is the
  account's ID, so the account names its top space without a lookup. The
  importer maps a Spacelift `root` to the account's slug. The top space
  cannot be deleted or changed.
- **Seeded spaces.** Every account starts with its top space and `legacy`, a
  child of the top space whose slug has no suffix. `legacy` cannot be
  deleted. It is an ordinary space: it carries no special access semantics
  in infraweave, but exists because imported data and OIDC subjects name
  it.
- **Slugs.** A created space's slug is its name, lowercased and hyphenated,
  followed by `-` and its ULID, the shape report 12 records for space IDs in
  federation subjects. It never changes.
- **Closure table** `space_closure(account_id, ancestor_id, descendant_id,
  depth)`, primary key `(ancestor_id, descendant_id)`, index
  `(descendant_id)`. Each space has a row to itself at depth 0. Create, move
  and delete maintain it in the same transaction as the `spaces` change:
  - **create** inserts the parent's ancestor rows plus the self row;
  - **move** (a `parent_id` change) refuses a target inside the moved
    subtree, deletes the rows that link outside ancestors to the subtree and
    inserts the cross product of the new ancestors and the subtree;
  - **delete** is refused unless no row of any space-scoped table names the
    space and it has no children.
- **Moves keep stacks working.** A space move, or a move of a stack or an
  attachable entity, is refused with `422`, problem `validation-failed`, whose
  `errors` list each stack and the entity it would lose (worker pool, cloud
  integration, context, policy), when the inheritance rules below would no
  longer let the stack reach it.
- **Account admins.** An account admin is a holder of `space-admin` on the
  account's top space: Spacelift's root admin. A non-admin is any other
  principal, including a space admin below the top space, which Spacelift
  calls a non-root admin. The reference's names for both are renamed by
  [0001](0001-rest-first-spacelift-surface.md#names)'s table, as in
  `accountToggleAllowNonAdminSpaceCreation` and
  `/account/api-key-non-admin-managers`.
- **Who changes the tree.** Account admins anywhere. Space admins below the
  top space only when the account setting that `allowNonAdminSpaceCreation`
  reads is on, and then only below spaces they administer; the spaces they
  create always inherit. With the setting off, such an admin edits the
  name, description and labels of spaces they administer and nothing
  else. With it on, they also move a space they administer below another
  they administer and delete it, but never stop a space inheriting. The
  setting is `false` until an account admin toggles it. The route
  table decides `SPACE_ADMIN` on the space an operation names, the parent
  for a create; the `space` service makes the second check, answering
  `403 forbidden` naming `SPACE_ADMIN` for a change the setting withholds.

### Roles and the action catalogue

- **Source.** The action catalogue is the `Action` enum of the committed
  introspection snapshot (169 values), then infraweave's own account actions.
  `specref` generates `internal/access/api/actions.gen.go` from it, and a
  hand-maintained `internal/access/api/actions.yaml` gives each value its
  subject, legacy fallback (`reader`, `writer`, `admin`), and `disabled` and
  `deprecated` flags, from report 14's table
  ([3.3](../reference/14-spaces-rbac-and-identity.md#33-the-action-catalogue)).
  `make verify-reference` fails when an enum value has no row, or a row has
  no enum value and is not infraweave's.
- **Account actions.** Spacelift decides API keys, sessions, managed users
  and their groups by account admin alone; these resources live in no space.
  The catalogue adds their actions, marked `infraweave: true` and sorted by
  name after the enum: `API_KEY_*`, `SESSION_*`, `MANAGED_USER_*` and
  `MANAGED_USER_GROUP_*`, each with fallback `admin`. An account action is
  decided on the account's top space, except the reads marked
  `anywhere: true` (`API_KEY_READ`, `MANAGED_USER_READ`,
  `MANAGED_USER_GROUP_READ`), which any space's admin holds, as report 14
  lets the admin of any space read keys, users and groups. Roles hold them
  like any other action, and the served `Action` enum lists them, so
  `allowedActions` can.
- **Users' and groups' views.** `spaceCount` counts the distinct spaces the
  actor's own bindings name. `ManagedUser.role` is `OWNER` for a user that
  administers the organization, by a grant or by its latest sign-in through
  an enabled provider as that provider's admin. It is `ADMIN` for a user
  itself bound `space-admin` on the top space, a group's binding not
  counting, and `USER` otherwise.
  A group's `lastLoginTime` is its members' latest sign-in.
  `identityProvider` is the kind that sign-in came through, else that of the
  provider that provisioned the group by SCIM, else the kind of the
  organization's enabled providers when they are all of one; `status` is
  `INACTIVE` once the organization has no enabled provider of that kind.
- **Served catalogue.** `GET /actions`, infraweave's own and open to any
  authenticated caller, lists every catalogue action in its order with its
  `disabled` and `deprecated` flags, so a Terraform provider's
  `role_actions` data source reads it over REST rather than introspecting
  a GraphQL schema.
- **Tables** `roles(account_id, id, slug, name, description, is_system)`,
  unique `(account_id, slug)`, and `role_actions(account_id, role_id,
  action)`, which holds custom roles' actions. A system role's actions are
  computed from the catalogue and never stored, so a catalogue refresh
  changes every account's system roles at once.
- **Custom roles.** Account admins create, update and delete them. Assigning a
  `disabled` or `deprecated` action answers `422`, problem
  `validation-failed`, naming the action. A role with bindings can be
  deleted only after its bindings are; the answer otherwise is `409`, problem
  `invalid-state`.
- **Covered actions.** Some actions decide part of what a broader one does.
  A role that holds the broader action holds the narrower ones, in every
  decision and in every `allowedActions` answer; a role that holds only a
  narrower one is admitted to its part alone. `accessapi.WithCovered` holds
  the table:

  | Action | Covers |
  |---|---|
  | `SPACE_ADMIN` | `STACK_DEPENDENCIES_MANAGE`, `STACK_DEPENDENCIES_REFERENCES_MANAGE` |
  | `STACK_ADD_CONFIG` | `STACK_ADD_PLAINTEXT_CONFIG`, `STACK_ADD_SECRET_CONFIG` |
  | `STACK_DELETE_CONFIG` | `STACK_DELETE_PLAINTEXT_CONFIG`, `STACK_DELETE_SECRET_CONFIG` |
  | `CONTEXT_CREATE` | `CONTEXT_CREATE_PLAINTEXT` |
  | `CONTEXT_UPDATE` | `CONTEXT_ADD_PLAINTEXT_CONFIG`, `CONTEXT_ADD_SECRET_CONFIG`, `CONTEXT_DELETE_PLAINTEXT_CONFIG`, `CONTEXT_DELETE_SECRET_CONFIG` |

  A config element is secret when it is write-only, which a value whose
  template reads a write-only one is too, whatever the request says. A
  write that turns an element from one kind to the other needs both kinds'
  add actions. `CONTEXT_CREATE_PLAINTEXT` creates a context without secret
  elements.
- **System roles** are infraweave's own: seeded per account, immutable, and
  defined from the fallback column, so legacy levels and system roles are
  one thing. Their slugs and contents are fixed here, and nothing in this
  record waits on a capture of Spacelift's:

  | Slug | Actions |
  |---|---|
  | `space-reader` | every assignable action whose fallback is `reader` |
  | `space-writer` | `space-reader` plus every fallback `writer` action |
  | `space-admin` | every assignable action |
  | `worker-pool-controller` | `SPACE_READ`, `WORKER_POOL_CREATE`, `WORKER_POOL_UPDATE`, `WORKER_POOL_DELETE` |
  | `drift-detection-manager` | `SPACE_READ` and the three `DRIFT_DETECTION_INTEGRATION_*` actions |

  The controller receives no RESET/CYCLE/account-admin/operator grant. Managed
  ownership and protocol bind/release follow the [worker pool contract](../../implementation/worker-pool-contracts.md#controller-and-resources);
  certificate resets remain a separately authorized WORKER_POOL_RESET account
  principal (or the operator for the installation public singleton). Explicit
  reset is the managed-update exception, never automatic reconciliation.

### Bindings

- **Table** `role_bindings(account_id, id, actor_kind, actor_id, role_id,
  space_id, origin, created_at, created_by)`, unique `(actor_kind, actor_id,
  role_id, space_id)`, indexes `(space_id)` and `(actor_kind, actor_id)`.
- **Actor kinds:** `user`, `group`, `api_key`, `stack`, `flows_project`,
  `chat_channel`, a row of `chat_channel_grants`. A `group` binding names a row of `managed_user_groups`, matched to session teams by
  exact string, as Spacelift matches IdP groups.
- **Origin** is `binding` for role bindings and `access_rule` for the legacy
  `SpaceAccessRule` inputs (V1 user, group and API key inputs, Terraform
  `policy` blocks), which are stored as bindings to `space-reader`,
  `space-writer` or `space-admin`. `accessRules` reads back the `access_rule`
  rows; the binding views list all rows.
- **Stack bindings** need `STACK_MANAGE` on the stack's space and
  `SPACE_ADMIN` on the target space; a binding on the top space needs the
  stack to live in the top space; bindings stay where they are when the
  stack moves.
- **Space admins below the top space** create and delete bindings only in
  spaces they administer.

### Evaluation

`authz.Authorize(ctx, principal, action, spaceID) Decision` decides one check:

1. **Admin.** A principal whose session has `admin` in this account (a
   holder of `space-admin` on the account's top space, or a login policy
   `admin` result of the account's policies) is allowed every action, less
   the in-run restriction below. An identity provider's `adminLogin` and a
   GitHub organization admin are organization admins (0006): each is an
   account admin only where an account binds or admits it as one. The
   break-glass admin is never admitted to an account.
2. **Actors.** The principal's actor set is: a user and the groups named by
   its session teams; an API key and its `teams` as virtual groups (a
   personal key uses its owner's set); a run principal's stack.
3. **Grants.** For target space S, a role applies when it is:
   - **resident**: bound to an actor on S;
   - **propagated**: bound on an ancestor of S (closure rows with depth
     above 0);
   - **inherited**: bound on a descendant D of S where every space from D up
     to the child of S on that path has `inherit_entities`; an inherited
     grant contributes only `space-reader`'s actions, whatever role is bound.
4. **Stacks** also hold an implicit `space-reader` grant on their home space,
   which propagates down and climbs through inheriting parents like any
   other read.
5. **Decision.** The action is allowed when any applying role contains it.
   Because legacy levels are bindings to the system roles, the legacy
   fallback needs no separate step.

Admission runs when a member enters an account (decision 0006): the
organization has authenticated the member, and the account's scheme decides
whether it may work there and with which grants. Under `LOGIN_POLICIES`,
user, group and API key bindings are ignored. The
session's grants are the policy's result, stored at login as
`session_grants(session_id, space_id, role_id, origin)` with `origin`
`ASSIGNED_ROLE` for the `roles` rule and `ACCESS_LEVEL` for the deprecated
`space_admin`, `space_write` and `space_read` rules mapped to system roles.
They are frozen until the session ends. Stack bindings apply under both
schemes.

**Reachable spaces.** `authz.Reachable(ctx, principal, action) []uuid.UUID`
returns every space in which the action is allowed. List and search handlers
pass it to SQL as `space_id = ANY($n)` so that the database never returns a
row the caller may not see, and paging (decision 0003) stays exact. Every
search compiles through `internal/platform/sql/search`, which ANDs that
clause before any predicate of the reference's `SearchInput` and binds every
value as a parameter; suggestions count under the same filter. A list that
keeps only the spaces where the caller may perform several actions, such as
`spaces` with `input.actions`, passes the intersection of their reachable
sets.

**In-run restriction.** A `run` principal can never perform the actions in
`authz.RunDenied`: `STACK_STATE_READ`, `STACK_STATE_DOWNLOAD`, every
`RUN_*` action, `TASK_CREATE`, `STACK_UPLOAD_LOCAL_WORKSPACE`,
`MODULE_UPLOAD_LOCAL_WORKSPACE`, `MODULE_PROPOSE_LOCAL_WORKSPACE`, and reads
of runs, tasks and logs. The one exception is a `GET` of another stack's
state on `/state/v1`, which the two state actions decide as the run's stack holds them
([0010](0010-state-backend.md)): a run can read the state another stack's owner
opened with external access, and never lock or write it. A stack with no
binding gets only its implicit read. Write-only values are never readable by
anyone (decision [0013](0013-secrets-at-rest.md)).

**Grant views** (`Space.accessLevel`, `Space.allowedActions`, `User.actions`,
`usersWithAccessToSpace`, `stacksWithAccessToSpace` and their siblings) call
the same evaluator with an explaining variant that returns each grant's
source (`RESIDENT`, `PROPAGATED`, `INHERITED`), backing binding and, for an
inherited grant, the synthetic `space-reader` role. The user, group and API key
views answer each grant's `source` and `bindingID` beside the reference's
`propagated`, and list an actor whose only grant is inherited (DV-116). The
holders of a space are, from the snapshot, the groups and API keys bound
where a grant reaches it, and the users bound there or naming such a group
among the groups their latest sign-in reported; each view searches only
those. Under `MANAGED_USERS` the session views list the live sessions whose
user, key and teams reach the space, as their requests are decided.
`stacksWithAccessToSpace` explains each stack of the account as a run of it
would be decided, its implicit read included: `RESIDING` lists the stacks
that live in the space, and `ALL_WITH_ACCESS`, which needs `SPACE_ADMIN`,
every stack a grant reaches it for, whichever space the stack lives in,
through the reference's narrow stack view.

The rule extends to every field of a view that says what the caller may do
or holds, whether a role action decides it or a precondition of one
operation does: the field is the owning service's answer from the rule its
operation enforces, never a copy of that rule in the view. A view that
gathers several such fields, such as `User`, is composed by the HTTP
adapter from each owner's answer. `User.canCreatePersonalApiKey` is the
`apikey` service's reading of `personalApiKeyCreate`'s rule (a member's own
session, admitted and active, with `personalApiKeysEnabled` on), the same
query the creation runs under its locks, and `User.apiKeys` and
`ownedApiKeys` are that service's too; `User.admin` and `User.actions` are
the evaluator's. `ApiKey.allowedActions` is the `apikey` service's reading of
its managers' rule, and `Policy.allowedActions` the `policies` service's
reading of the rule for policies below: `POLICY_SIMULATE`, `POLICY_UPDATE`
and `POLICY_DELETE`, never `POLICY_CREATE`, as the policy exists;
`Session.allowedActions` and
`ManagedUser.allowedActions` are the evaluator's account actions on their
kind.

### Snapshots and caching

- Each replica holds, per account, an immutable snapshot of the space tree
  (parent, `inherit_entities`), the roles with their actions, and the
  bindings indexed by actor. A check walks at most the depth of the tree.
- Every write to the space tree or a space's inheritance, `roles`,
  `role_actions`, `role_bindings`, `managed_user_groups`, `chat_channel_grants`, an admission or
  the scheme bumps `accounts.authz_version` in the same transaction and
  sends `authz:<account>` on `infraweave_invalidate`
  ([0005](0005-persistence-postgresql.md)). A replica rebuilds the snapshot
  on the message, and also compares the version every 5 seconds in case a
  message was lost. Deleting an account sends `authz:<account>` alone, as
  no version is left to move. The replica that writes drops its own
  snapshot on commit, so the change's answer reflects it. A refusal, of an
  action in a space or of the space itself, and a view of a space the
  snapshot lacks, compare the version at once and decide again on a
  rebuilt snapshot when it has moved, so a grant or a space committed on
  another replica holds at the caller's next request on any replica,
  before its message arrives. A refusal costs one read of the version and
  rebuilds nothing while the version stands. An allowed check compares
  nothing, so a revocation applies on its message, or within the 5-second
  comparison when the message is lost.
- Under `MANAGED_USERS` this makes binding and role changes apply to live
  sessions at once, as Spacelift does since 2026-03-19.

### Schemes and login

| Step | `MANAGED_USERS` | `LOGIN_POLICIES` |
|---|---|---|
| Who may enter the account | account admins; any `ACTIVE` user of the account, with empty grants if it holds no binding; any member whose teams match a group with a binding | whoever the account's login policies admit |
| Role source | bindings | the policy's `roles` rule, frozen in `session_grants` |
| Evaluation | none on entry | every `LOGIN` policy in the account's top space through [0009](0009-policy-engine-opa.md), input per report 14 section 5.2 |

A member that no account admits keeps its organization session with no
account. The account switcher lists only the accounts that admit the member,
so that member sees an empty list.

- Login policy rules are report 14's
  ([5.2](../reference/14-spaces-rbac-and-identity.md#52-login-policy-rules)):
  `deny` and `deny_admin` override; `admin` implies `allow`; with no policy,
  `allow` equals `session.member`; non-empty `team` replaces the session's
  teams; `deny_message` values from all policies are de-duplicated, sorted,
  joined with `;` and cut at 1,024 characters with `...`.
- `accountUpdateAuthorizationScheme` revokes every session but the caller's;
  changing any login policy revokes every session but the editor's.
- A scheme switch preserves the caller's usable administration through a
  `SCHEME_SWITCH` grant of the system `space-admin` role on the account's top
  space, tied to that exact account and session. It applies under either
  strategy and appears with that origin in session grant views. This is an
  explicit exception to managed sessions following binding removal immediately:
  the retained caller keeps administration until its session ends, even if its
  saved IAM binding is subsequently removed. The grant does not extend session
  lifetime or transfer to a new, child or exchanged session. Revocation, expiry
  and account deletion end its use; repeated switches do not duplicate it.
  Root-key admission examines the actual root IAM binding, never another
  session's retained grant. A write of the already-active strategy is a no-op;
  it revokes no sessions and emits no change event. Real changes serialize on
  the account row and recheck the caller's live session and administration
  inside the transaction before preserving it.
- API keys under `LOGIN_POLICIES` need a policy that admits them, except keys
  with `space-admin` on the account's top space. Personal keys behave as
  ordinary keys there.
- **Requests from Slack and Microsoft Teams** are refused until something
  grants them. Under `MANAGED_USERS`, two things do: a
  `ManagedUserGroupIntegration`, which binds roles in spaces to one channel
  (`integrationType` `SLACK` with `slackChannelID`, or `MICROSOFT_TEAMS` with
  `teamsChannelID`, exactly the one its type needs), and the bindings of the
  `ACTIVE` managed user who holds the person's chat ID (`slackMemberID`,
  `teamsUserID`), in any channel. A channel has at most one grant. Under
  `LOGIN_POLICIES` the account's login policies decide each request, on the
  input's `slack` or `teams`, and one that fails or answers nothing refuses.
  Reading a stack allows subscribing and showing planned changes; writing it
  allows triggering, confirming and discarding.
- A chat request opens no session. Its grants are read for that request from
  the account's snapshot, so a removed grant ends the access at the next
  request on every replica, and they hold in the account whose app received
  it: the same channel ID in another account gives nothing.
- A channel grant gives nothing to an outsider: a person of whom the chat
  system does not state that they belong to the workspace or team the account
  is connected to. Slack Connect shares channels with other companies, whose
  people the admin of an account cannot choose. An outsider still acts with
  the permissions of the managed user who holds their chat ID, and under login
  policies the policy alone decides. Its input names the organization the
  person belongs to, as Spacelift's does, and not the place the button was
  pressed in: `slack.team` is their workspace and `teams.team` their Entra
  tenant. A request without it is refused. In Teams that is every guest's,
  because Microsoft doesn't state which organization a guest comes from
  ([0015](0015-events-notifications-webhooks-audit.md#slack-teams-and-pull-requests)).
- A channel grant holds in the space it names and those below it. Unlike a
  person's binding it reads none of the spaces above. A chat ID that two
  active managed users of the account hold names neither of them.

### Enforcement point

- **In the spec.** Every operation in `api/api.openapi.yaml` carries
  `x-infraweave-action` (an `Action` value, a list of them of which any one
  admits and the first is named in the refusal, or the pseudo-actions
  `ACCOUNT_ADMIN`, `ORGANIZATION_ADMIN` and `AUTHENTICATED`) and
  `x-infraweave-subject`, which says where the subject's space comes from:

  | `x-infraweave-subject` | Space used |
  |---|---|
  | `path:<param>:<entity>` | the space of the entity named by a path parameter, such as `path:stackId:stack` |
  | `body:<field>[:<entity>]` | the space of the entity a dotted field of the request body names, a space by default, for creates; a body without the field decides on the top space |
  | `query:<param>[:<entity>]` | the space of the entity a query parameter names, a space by default, such as `query:space` for the `… With Access To Space` reads; a request without the parameter decides on the top space |
  | `account` | the account's top space, for account-wide settings and account actions |
  | `any` | any space where the caller holds the action, for the `anywhere` reads and for API key management while non-admin managers are on |
  | `organization` | none: the caller's organization, for the operations of the `Organization` and `SSO` tags, which take `ORGANIZATION_ADMIN`, and the organization-access routes, which take `AUTHENTICATED` |
  | `list` | none: the handler filters with `Reachable` |

- **In the server.** The scaffolder writes both extensions on each operation
  it scaffolds, from the catalogue. `internal/app` reads them into the route
  table from the embedded spec at startup, and one chi middleware, the
  access domain's `Requirer`, runs after authentication on every route: it
  resolves the subject's space through a per-entity lookup that the domain
  owning the entity registers (`space`, `stack`, `module`, `context`,
  `policy`, `worker_pool`, `run`, and so on) and calls `Authorize`. A subject
  whose entity no domain registers answers `501`, as no domain serves its
  operations. Handlers make extra checks only where an operation needs two
  (stack bindings, the Spaces operations' tree changes, module sharing,
  the kind of a config element) or
  where the owning service's rule is narrower than the route's: API key
  management takes `any` at the route, and the `apikey` service refuses a
  caller who is not space-admin on the top space while non-admin managers
  are off. A trigger with a custom runtime configuration also decides
  `RUN_TRIGGER_WITH_CUSTOM_RUNTIME_CONFIG` on the stack's space, whose
  fallback is admin, beside the route's writer-level `RUN_TRIGGER`; a
  denial names that additional action ([0008](0008-run-execution-and-worker-protocol.md)).
- **Policies.** `POLICY_CREATE`, `POLICY_UPDATE` and `POLICY_DELETE` let a
  role manage policies in a space without administering it, and
  `POLICY_SIMULATE` lets it read what their evaluations retain: samples and
  captured inputs. They cover the types that attach to a stack, `GIT_PUSH`,
  `APPROVAL`, `INITIALIZATION`, `PLAN`, `TASK` and `TRIGGER`. A `LOGIN`,
  `ACCESS`, `NOTIFICATION` or `INTENT` policy decides beyond the space it
  lives in and takes `SPACE_ADMIN` alone, which allows every one of these
  operations. The route admits either action, and the `policies` service
  applies the type's rule. An update decides on the space the policy is in,
  and one that moves it also needs `POLICY_CREATE` in the space it moves to,
  so no move reaches a space the caller could not have created the policy in;
  a policy's type never changes. An `autoattach:` label attaches the policy to
  every stack and module it matches, now or later, so adding one, or moving a
  policy that has one, also needs `STACK_POLICY_ATTACH` in the policy's space,
  whose grants hold in every space below. Evidence needs `POLICY_SIMULATE` in the
  policy's space and in the space of the stack or module evaluated, or
  `SPACE_ADMIN` on the top space, which alone opens the evidence of the other
  types.
- **Deny by default.** A route the router serves with no route-table entry
  answers `403`, and `api/authorization_test.go` fails when any operation
  lacks either extension, names an action the catalogue lacks, or names a
  subject its access, its action or its parameters contradict.
- **Answers.** A subject in a space where the caller lacks `SPACE_READ`
  answers `404`, as if it did not exist; a readable subject whose action is
  not allowed answers `403`, problem `forbidden`, naming the action. Decision
  [0022](0022-api-errors-and-update-semantics.md) owns both bodies.

### Superseded interfaces

- **Access policies** are never evaluated. Whether the API stores or refuses
  `ACCESS` policies is decision 0021's (PD-02), which does not serve the
  type; they grant nothing,
  and `User.cannotEvaluateAccessPolicies` is always `true`.
- **The stack `administrative` flag** is accepted and reads back `false`. An
  importer turns a `true` flag into a `space-admin` binding on the stack's own
  space, as Spacelift's own migration did.
- **Login policy `space_*` rules** still work, mapped to system roles, because
  login policies themselves are live.


### Policy configuration and ownership

The active scheme is one of MANAGED_USERS and LOGIN_POLICIES. Switching keeps
the inactive scheme's bindings and policies unchanged, so switching back restores
its configuration. LOGIN policies exist only in the account's top space; a
create/move outside it is `422 validation-failed`. Account-qualified grants and
session revocations commit with their owning change. Access owns the login
evaluation interface; policies implements it through an app-injected back edge,
without an access→policies import. C50's LOGIN behavior and the remaining session
capture cases must be recorded before the affected handler is implemented.

## Rationale

- **Spacelift's model, evaluated natively.** The semantics (propagation,
  inheritance, implicit stack reads, fallback levels, two schemes) are fixed
  by the product and its grant views; a general policy language would only
  re-express them. OPA stays where Spacelift uses Rego: login policies.
- **Legacy levels as system-role bindings.** Defining the system roles from
  the fallback column makes "a role grants it, else the fallback level
  decides" a single set-membership test, and `accessRules` round-trips
  through the same rows.
- **Closure table plus an in-memory snapshot.** SQL needs subtree joins for
  emptiness checks and the access listing queries; per-request checks need
  speed. A recursive CTE per request would do neither cheaply. Trees are
  small (hundreds of spaces), so a snapshot per account fits in memory.
- **Authorization in the query, not after it.** Filtering with `Reachable`
  before `LIMIT` keeps cursor pages full and never leaks counts, which
  post-filtering in Go cannot do.
- **Actions in the spec.** A reviewer sees each route's permission beside its
  shape, the scaffolder cannot forget one, and a test proves coverage.
- **Rejected: PostgreSQL row-level security.** It cannot explain a decision
  for the grant views, needs per-connection settings that conflict with
  pooling, and still needs the action catalogue in Go.
- **Rejected: an external authorization service** (SpiceDB, OpenFGA). It adds
  a stateful dependency and a consistency boundary for a model that fits in
  one process.
- **Rejected: Cedar or OPA for RBAC.** Every policy would be a generated
  translation of a binding.
- **The organization above the account.** One agreement covering several
  business entities needs one place for its tier, limits, members and
  sign-in, and a boundary between the entities' data. Placing the agreement
  above the account keeps Spacelift's account as the data boundary, so every
  reference name and behaviour that says account keeps its meaning.
- **Nothing inherits downward.** An organization-level policy, context or
  binding would let the agreement's holder change what runs inside an entity
  whose data it cannot see, and would make an account's behaviour depend on
  data outside its boundary.
- **Module shares as the one exception.** Spacelift shares modules between
  accounts, and a share exposes only the module's read model and versions;
  confining it to one organization means data crosses only between entities
  under one agreement.
- **The top space named by the account.** A slug that says root would claim
  the installation's node for every account, and an export or a federation
  subject naming `root` could not say which account it came from.

Departures from Spacelift, for the plan's deviations register:

| Departure | Why |
|---|---|
| `legacy` has no special semantics | Access policies, its only special behaviour, are superseded |
| infraweave defines its own system roles, with contents derived from the fallback column | Spacelift does not publish their contents ([14 section 3.2](../reference/14-spaces-rbac-and-identity.md#32-system-roles)); one rule keeps the roles and the legacy levels consistent |
| The worker pool controller and drift detection system roles' slugs are `worker-pool-controller` and `drift-detection-manager` | Spacelift's slugs for both are unrecorded (report 14 section 3.2); these are infraweave's names |
| One installation hosts many organizations, each with one or more accounts separated by `account_id` | Spacelift keeps customers apart on its own service and has no level above the account; a self-hosted product needs the separation inside one deployment, and one agreement may cover several business entities |
| The top space is addressed by the account's slug, not `root` | Root is the installation's node; an account's top space is the account's own |
| Identity provider admins, GitHub organization admins and the break-glass admin are organization admins, not account admins | Authentication belongs to the organization and authorization to each account, so a sign-in alone grants nothing in an account |
| The reference's SSO operations need the organization admin role, and an account admin alone cannot read them | The identity providers belong to the organization and serve every account in it |
| An account created with its organization starts unclaimed until an organization admin names its first account admin | No member exists before an identity provider asserts one, and the operator never reaches account data |
| Disabled actions cannot be assigned to roles | The schema marks them "do not use"; operations they would govern use their fallback |
| Microsoft Teams channels and users hold grants as Slack's do: `MICROSOFT_TEAMS`, `teamsChannelID` and `teamsUserID` | Teams is Slack's equal here ([0015](0015-events-notifications-webhooks-audit.md#slack-teams-and-pull-requests)); Spacelift takes no action from Teams |
| An `ACTIVE` managed user with no binding logs in with empty grants | The 2026-04-14 changelog is the newer of two conflicting statements (report 14 section 4.2) |

## Constraints

- **Tenancy is logical.** Organizations and accounts share one database and
  one set of processes; separation rests on `account_id` filters and the
  per-account snapshot. An operator who needs physical separation runs one
  installation per organization.
- **Staleness bound.** A lost invalidation message leaves a replica at most 5
  seconds behind.
- **Unverified facts** this record decides around: the slugs Spacelift gives
  the worker pool controller and drift detection system roles, what space
  admins below the top space may edit with the creation setting off, and the
  login conflict above (report 14, *(unverified)* markers). Each is a constant or a table row to
  change.
- **Out of scope.** Flows-side permissions for `flows_project` bindings are
  decision 0018's; tier gates on custom roles or login policies are 0021's;
  seat limits are 0021's.

## Verification

- `internal/access/internal/core/authz` unit tests, table-driven from report 14's worked cases:
  an entity of another account answering as hidden;
  propagation from the top space; inheritance read-up through a chain and stopping
  at the first space without `inherit_entities`; an inherited grant folded to
  `space-reader`; stack self-read; group and direct bindings combining;
  the in-run restriction; login policy snapshots frozen while IAM changes
  apply live.
- A property test: after random creates, moves and deletes, `space_closure`
  equals the ancestors computed from `parent_id`, and `Reachable` equals
  `Authorize` over every space.
- `api/authorization_test.go`: every operation has `x-infraweave-action`
  and `x-infraweave-subject`, every action named exists in the catalogue,
  and each subject agrees with the operation's access and parameters.
- `make verify-reference`: `actions.yaml` covers the `Action` enum exactly.
- Gherkin acceptance against PostgreSQL in testcontainers:
  `test/acceptance/features/authz/spaces.feature` (tree changes, refused
  moves, grant views), `authz/bindings.feature` (each actor kind, stack
  escalation rules), `authz/login_policy.feature` (rules, `deny_message`
  aggregation, session revocation on change), `authz/tenancy.feature` (two
  organizations, one with two accounts: each account sees only its own
  spaces and stacks, and another account's stack answers `404` within the
  organization and across it; a new account starts with its top space named
  by its slug, `legacy`, its system roles and its first admin; the first
  account of a new organization is claimed once and a second claim answers
  `409`; an account admin without the organization role gets `403` on the
  `SSO` tag; an
  organization admin reads usage across accounts and gets `404` on their
  stacks until an account admits it; a policy or context placed in one
  account never reaches another; a member no account admits sees an empty
  account switcher; a module share to an account of another organization
  answers `422`).

## References

- [14](../reference/14-spaces-rbac-and-identity.md#2-spaces): spaces, inheritance, roles, the action catalogue, bindings, schemes and login policy rules.
- [26 section 7.4](../reference/26-scope-and-tiers.md#74-access-policies-and-legacy-access-rules-replaced-by-spaces-and-rbac): what spaces and RBAC supersede.
- [28 section 12.2](../reference/28-data-model.md#122-account-and-spaces): the account and space tables.
- [27 section 12](../reference/27-reference-materials.md#12-cross-tool-comparison): no reference tool models space inheritance.
- [GLOSSARY](../../../GLOSSARY.md): installation, root, organization, account, member, operator, role.
