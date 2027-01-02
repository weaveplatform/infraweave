# 0006: Authentication and tokens

Status: Accepted

## Context

Every infraweave caller arrives with a credential that has to become a
principal before authorization ([0007](0007-authorization-spaces-and-roles.md))
can run. Spacelift has several credentials and several tokens, and clients and
customer infrastructure depend on their exact shapes:

- **API access.** A secret API key or an OIDC API key is exchanged for a
  short-lived JWT; the JWT's single `aud` claim is the API endpoint, which
  spacectl and the Terraform provider read without verifying the token
  ([01](../reference/01-spacelift-landscape.md#7-authentication),
  [05](../reference/05-terraform-provider.md#authentication-flow),
  [06](../reference/06-spacectl-and-clients.md#23-credentials-and-sessions)).
- **Sessions.** Browser, CLI and `terraform login` sessions are separate per
  channel, carry a precomputed access snapshot, and are listed and revoked
  through the API ([14](../reference/14-spaces-rbac-and-identity.md#10-sessions)).
- **The in-run API token** (`SPACELIFT_API_TOKEN`) lets code inside a run call
  the API with the stack's narrowed rights; the provider reads the stack ID
  from its `sub` ([13](../reference/13-configuration.md#62-other-injected-values),
  [05](../reference/05-terraform-provider.md#authentication-flow)).
- **The OIDC federation token** lets a run assume cloud roles and log in to
  Vault. Its issuer, audience, claims and subject template are written into
  customer trust policies
  ([12](../reference/12-cloud-integrations-and-oidc.md#6-the-oidc-federation-token)).
- **AWS role assumption** uses a deterministic external ID and session name
  that customers also write into trust policies and CloudTrail filters
  ([12](../reference/12-cloud-integrations-and-oidc.md#22-external-id-and-session-name)).
- **MCP clients** reach Spacelift's `/mcp` and Flows' MCP servers through
  OAuth with dynamic client registration and a consent page
  ([22 section 7.3](../reference/22-intelligence.md#73-authentication),
  [23 section 10.4](../reference/23-flows.md#104-live-oauth-authorization-server-metadata)).

On Spacelift, identity providers, MFA and users belong to one account.
infraweave's tenancy is root, organization, account and spaces
([0007](0007-authorization-spaces-and-roles.md#tenancy)): an organization is
one agreement covering several accounts, and its members sign in once
through its identity providers. Open question PD-07 in
[report 30](../reference/30-open-questions.md#product-decisions) asks whether
the run credentials keep Spacelift's formats. Decision 0003 keys idempotency
and rate limits by the authenticated principal once one exists; this record
defines that principal.

## Decision

### Authentication at the organization, authorization per account

- **The organization authenticates.** Identity providers, MFA enforcement,
  the session lifetime and the members belong to the organization. A person
  signs in once, through one of the organization's identity providers, and
  becomes a member session of that organization.
- **The account authorizes.** Entering an account runs that account's
  admission (0007): its `LOGIN` policies on its top space, or its bindings
  under `MANAGED_USERS`. Admission decides whether the member may work in the
  account and with which grants. A member that no account admits holds a
  session with no account and sees an empty account switcher.
- **One account at a time.** A session, and every token derived from it,
  works in one account. Switching accounts issues a new session for the
  other account; nothing a member holds in one account grants anything in
  another.

### Token kinds

Every token infraweave issues is a JWT signed by an installation key (see
[Signing keys](#signing-keys)), except the browser session and the OAuth
refresh token, which are opaque. One library, `github.com/go-jose/go-jose/v4`,
signs and verifies all of them with ES256, RS256 or PS256, which Go's FIPS
140-3 module approves ([0013](0013-secrets-at-rest.md#fips-140-3)). go-jose
is used for signatures only; nothing infraweave seals uses JWE.

| Kind | Obtained by | Lifetime | `aud` | `sub` | Session row |
|---|---|---|---|---|---|
| API token | `POST /auth/token` with a secret or OIDC API key | 10 hours, never past the key's `expiresAt` | the API base URL | `api::<key ULID>`, or `api::oidc::<client ID>::<key ULID>` | yes, channel `UNKNOWN` |
| Organization token | `POST /auth/token` with an organization key | 10 hours, never past the key's `expiresAt` | the API base URL | `org::<key ULID>` | yes, channel `UNKNOWN` |
| Browser session | sign-in through one of the organization's identity providers, or its break-glass login | the organization's session lifetime, by default 10 hours from sign-in and 10 hours idle | none: an opaque cookie, not a JWT | n/a | yes, channel `WEB` |
| CLI token | loopback login from `infraweavectl` | expires with the browser session it came from | the API base URL | member login | yes, channel `INFRAWEAVECTL` |
| Terraform CLI token | `terraform login` against the registry's `login.v1` service | 10 hours | the API base URL | member login | yes, channel `TERRAFORM_CLI` |
| MCP access token | the token endpoint of the [authorization server](#the-oauth-authorization-server-for-mcp) | 1 hour | the MCP resource URL the grant names | member login | yes, the grant's, channel `UNKNOWN` |
| MCP refresh token | the same token endpoint | 30 days without use, rotated on every use | none: opaque | n/a | the grant's |
| SCIM token | the client-credentials grant at the same token endpoint, with a SCIM client's ID and secret | 1 hour | the SCIM base URL | `scim::<client ULID>` | yes, actor kind `scim`, channel `UNKNOWN` |
| In-run API token | injected into runs as `INFRAWEAVE_API_TOKEN` | 3 hours, and only while the run is `INITIALIZING`, `PLANNING`, `APPLYING`, `DESTROYING` or `PERFORMING` | the API base URL | `<stack or module slug>/<run ULID>` | yes, actor kind `run` |
| OIDC federation token | injected into runs as `INFRAWEAVE_OIDC_TOKEN` and `/mnt/workspace/infraweave.oidc` | 1 hour | the federation audience | the rendered subject template | no |
| Worker session token | launcher registration ([0008](0008-run-execution-and-worker-protocol.md)) | 1 hour, renewed in poll responses | `infraweave-worker` | worker ULID | no |
| Run token | handover of a run to a worker ([0008](0008-run-execution-and-worker-protocol.md)) | until the run ends, plus 1 hour, and at most 24 hours | `infraweave-runner` | run ULID | no |

The lifetimes above are defaults. Each is configuration
(`auth.tokens.<kind>.ttl`; the browser session's two limits are
`auth.session.idle_timeout` and `auth.session.max_age`); a value that is not
positive fails the start. An organization may shorten its browser session
limits below the installation's, never lengthen them. Every API-facing JWT
carries:

| Claim | Value |
|---|---|
| `iss` | `auth.api_issuer`, default the public URL; the in-run token uses `auth.run_api_token.issuer`, default the public URL |
| `aud` | exactly one string: the API base URL (`server.public_url` plus the API prefix), because clients take the endpoint from it; for an MCP access token, the MCP resource URL |
| `sub` | as in the table |
| `jti` | the session ULID; revoking the session revokes the token |
| `iat`, `nbf`, `exp` | Unix seconds; `nbf` equals `iat` |
| `iw_kind` | `user`, `api_key`, `organization_key`, `oauth`, `scim` or `run`; the operator API's tokens carry `operator`, and the worker protocol's `worker` and `runner` |

Nothing about access lives in the token: the session row, which names the
organization and the account, and 0007's evaluator decide every request, so
a binding change takes effect without a new token.

Worker session JWTs remain stateless: their `jti` has no session row. They
add the worker-only signed `iw_worker_serial` claim, a positive int64 JSON
integer naming the pool certificate generation at registration. Verification
requires it for `iw_kind: worker` and rejects its presence, including `null`,
on every other kind. Signature, issuer, audience, kind and lifetime checks
still apply. It is separate from OAuth `scope` and grants no API rights.
The worker service compares this immutable claim with both the worker's
registration serial and its pool's current serial before any worker effect;
[0008](0008-run-execution-and-worker-protocol.md#the-worker-api) defines the
transaction and renewal rules.

An older worker JWT without the claim fails closed with `401`. The supported
launcher responds by registering again with its pool key and persisted worker
ID; a current certificate resumes a private worker, while a reset certificate
must be replaced through the configured pool credential. There is no
compatibility path that infers a missing generation from mutable worker state.

### Members and identity providers

- **Tables.**
  - `identity_providers(organization_id, id, kind, name, settings jsonb,
    secret_sealed, is_default, created_at)`, `kind` one of `OIDC`, `SAML`
    and `GITHUB_OAUTH`, the login providers of report 14
    ([6.1](../reference/14-spaces-rbac-and-identity.md#61-login-providers)).
    An organization holds any number; one per kind is its default.
  - `members(organization_id, id, login, name, email, status, avatar_url,
    created_at, last_seen_at)`: a person in the organization.
  - `member_identities(organization_id, member_id, identity_provider_id,
    subject, created_at)`, unique `(identity_provider_id, subject)`: the
    identities that sign in as a member.
  - The account's users of report 28 are the members it has invited or
    admitted, one row per `(account_id, member_id)`; bindings, personal keys
    and sessions name them.
- **Sign-in.** A sign-in starts at `/auth/login/{organization}`, and
  `/auth/login` goes straight there on an installation with one
  organization. The front end verifies the identity with one of the
  organization's identity providers, and `member_identities` resolves the
  provider's stable subject to one member. An unknown subject creates a new
  member, unless SCIM manages the provider, in which case only provisioned
  members sign in.
- **The provider's admin login.** A provider's `adminLogin` setting, as
  Spacelift's SAML and OIDC settings carry it, and a GitHub organization
  admin under `GITHUB_OAUTH`, sign in holding the `organization-admin` role
  (0007), so a misconfigured provider cannot lock the organization out.
  They hold no account role from it.
- **One member, one seat.** A member counts once against the organization's
  `seats` limit, however many accounts admit it
  ([0021](0021-capability-scope-and-supersession.md)).
- **Identities are linked only on purpose.** Two identities from two
  identity providers are two members, and two seats, until an organization
  admin links them:
  1. the admin opens a link naming both members, through the organization
     API;
  2. the person signs in through each of the two providers within one hour,
     at `/auth/link/{link ID}`;
  3. the second sign-in merges the two members into the first member's ID:
     identities, account users, bindings and personal keys move to it, and
     the second member's sessions are revoked.

  Nothing is linked automatically by email, because a provider that lets a
  person set their own email address would otherwise let them take over
  another member.
- **MFA and session lifetime** are organization settings. Spacelift's
  `accountToggleEnforcingMFA` and `enforceMFA` act on the organization of
  the caller's account. Enforcing MFA revokes every session of the
  organization but the caller's. It needs an OIDC or SAML identity provider
  in the organization, as Spacelift's console offers MFA only after single
  sign-on is set up ([32 section 6.6](../reference/32-spacelift-console-survey.md#66-mfa-and-sessions));
  without one, `accountToggleEnforcingMFA` answers `422`, problem
  `validation-failed`. A browser session lasts 10 hours from sign-in by
  default, Spacelift's lifetime (the same section), and an organization may
  shorten it.
- **The reference's identity operations.** `samlCreate`, `samlUpdate`,
  `samlDelete`, `samlSettings`, `oidcCreate`, `oidcUpdate`, `oidcDelete`,
  `oidcSettings`, `hasSSO`, the SCIM client operations and the MFA
  operations, served under the `SSO` tag, act on the organization's
  identity providers, not on the caller's account. Each needs the
  organization admin role (0007), reads included, because a provider's
  settings describe the sign-in of every account in the organization; an
  account admin without that role gets `403`, problem `forbidden`. The
  single-provider operations address the organization's default provider
  of that kind, and the organization API lists them all.
  `oidcSubjectTemplate`, also under the `SSO` tag, is the one exception:
  it reads the federation subject template, the caller's account's own
  setting ([OIDC federation token](#oidc-federation-token)), so the
  account's admins (`ACCOUNT_ADMIN` on the account, as
  `accountSetOIDCSubjectTemplate` needs) read it beside the organization
  admins in that account. It is an account route: a session in no
  account, the break-glass admin's among them, is no credential and gets
  `401`, problem `unauthenticated`, and anyone else in the account gets
  `403`, problem `forbidden`, naming `ACCOUNT_ADMIN`.

### Sessions

- **Table** `sessions(organization_id, account_id, id, channel, actor_kind,
  actor_id, member_id, login, name, email, admin, teams text[],
  identity_provider_id, idp_subject, oauth_client_id, scopes text[],
  ip_address, user_agent, secret_hash, parent_session_id, run_id,
  created_at, last_seen_at, idle_expires_at, expires_at, revoked_at)`. `id`
  is the `Session.id` the API lists and the JWT's `jti`. `account_id` is
  null for a member session no account admits, for organization tokens and
  for break-glass sessions; `member_id` is null for the last two.
- **Browser sessions** use an opaque 32-byte secret in the cookie
  `__Host-infraweave_session` (`HttpOnly`, `Secure`, `SameSite=Lax`,
  `Path=/`). Only its SHA-256 is stored. A cookie-authenticated `POST`,
  `PUT`, `PATCH` or `DELETE` must carry an `Origin` header equal to the
  public URL; without it the cookie is not a credential, and the request
  answers `401`, problem `unauthenticated`.
- **Switching accounts.** `GET /auth/accounts` lists the accounts that
  admit the member, evaluated when it is read. `POST /auth/session/account`
  runs the target account's admission and, when it admits the member,
  replaces the session with a new one for that account in the same channel.
- **Channels.** A new login replaces the same member's earlier live session
  in the same channel. A CLI session records its browser session as
  `parent_session_id`, keeps the account it was issued for and takes its
  parent's absolute expiry, but survives that session's logout and account
  switches. Each OAuth grant is a session of its own and is never replaced
  by another.
- **Live checks.** The middleware verifies the JWT, then reads the session
  through a per-replica cache keyed by `jti`. The cache holds an entry for at
  most 60 seconds and drops it at once on a `session:<id>` message on
  `infraweave_invalidate` ([0005](0005-persistence-postgresql.md)), so a
  revocation reaches every replica within milliseconds, and within 60 seconds
  if a notification is lost.
- **Forced revocation.** Switching an account's authorization scheme,
  changing any of its login policies, enforcing MFA, unlinking SSO, merging
  members, and SCIM deactivation or deletion revoke the sessions report 14
  names, except the caller's where it says so.
- **Expiry.** An hourly periodic queue task (`authn.sessions.expire`,
  [0011](0011-persistent-work-queue.md)) deletes sessions 30 days after they
  end, so the audit trail can still name them meanwhile. The same task
  deletes authorization requests a day after they end, which keeps a
  replayed code able to name the grant to revoke, and OAuth clients unused
  for 30 days.

### API keys and organization keys

- **API keys belong to an account.** Table `api_keys(account_id, id, name,
  description, type, secret_hash, oidc_issuer, oidc_client_id,
  oidc_subject_expression, oidc_claim_mapping jsonb, teams text[],
  is_personal, owner_user_id, is_machine, creator, expires_at, disabled_at,
  disabled_reason, last_used_at, created_at, deleted_at)`, the shape of
  report 28 ([12.2](../reference/28-data-model.md#122-account-and-spaces)).
  A key's token works in its account only. Keys count against the
  organization's `seats` limit by Spacelift's rule
  ([14 section 4.4](../reference/14-spaces-rbac-and-identity.md#44-api-keys)).
- **Secret format.** `iwk_` followed by 43 base64url characters encoding 32
  random bytes from `crypto/rand`. The prefix lets secret scanners and log
  masking recognize a leaked key. The secret is returned once, on create or
  reset, and only its SHA-256 is stored; comparison is constant-time.
- **Exchange.** `POST /auth/token` takes `{"id", "secret"}` and answers
  `{"jwt", "validUntil"}`, the fields `apiKeyUser` returns. It is the only
  API route that takes no bearer token, besides login callbacks, the OAuth
  endpoints, discovery and health. Protocol routes that authenticate by
  other means (the state backend and its upload URLs, inbound VCS webhooks,
  the VCS agent and worker registration) are decisions 0008, 0010 and
  0012's. A wrong ID, wrong secret, expired, disabled or deleted key answers
  `401` with one problem type, `unauthenticated`
  ([0022](0022-api-errors-and-update-semantics.md)), so the answer does not
  reveal which part failed. `last_used_at` is written at most once a minute
  per key.
- **OIDC API keys.** The `secret` is a JWT from the caller's identity provider.
  The server:
  1. fetches `<issuer>/.well-known/openid-configuration` and its JWKS, over
     HTTPS only, with a 5-second timeout and a 1 MiB body limit, and caches
     the JWKS for one hour, refetching at most once a minute when a `kid` is
     unknown;
  2. accepts only asymmetric algorithms (`RS*`, `PS*`, `ES*`, `EdDSA`);
  3. requires `iss` to equal the key's issuer exactly, `aud` to contain the
     client ID, and `exp` and `nbf` to hold within 60 seconds of skew;
  4. matches `sub` against the subject expression compiled with Go's RE2 and
     anchored as `^(?:<expression>)$`;
  5. applies the claim mapping, which renames a claim (`name`) to `value`; the
     values of the claim mapped to `groups` join the key's own teams as the
     session's teams.

  The session's subject is `api::oidc::<client ID>::<key ID>`.
  `auth.oidc_api_keys.allowed_issuers` optionally lists the issuers a key may
  name, so a key creator cannot point the server at arbitrary URLs.
  `auth.oidc_api_keys.ca_file` names a PEM file of further roots to trust
  for issuers, beside the system's, for an issuer behind a private CA.
- **Reset** (`apiKeyReset`) replaces the secret in place and revokes every
  session of the key. **Disable** and **delete** do the same.
- **`ApiKeyInput.admin`.** Not accepted, as decision 0021 rules for this
  changelog-deprecated field: a body that sets it answers `400
  invalid-request` like any unknown field (decision 0022). A key is made an
  account admin by a `space-admin` binding on its account's top space
  (decision 0007), and the key's read model reports `admin` as whether that
  binding exists. There is no separate admin column.
- **Personal keys** carry `owner_user_id`; their principal is the owner's in
  the key's account, so they never exceed the owner's access, and they stop
  working when the owner is deactivated (`disabled_reason = DEPROVISIONED`).
- **Organization keys** belong to the organization and are held by its
  admins: `organization_keys(organization_id, id, name, secret_hash,
  creator_member_id, expires_at, disabled_at, last_used_at, created_at)`.
  The secret is `iwo_` followed by 43 base64url characters, so a scanner
  tells it from an account key. It is exchanged at `POST /auth/token` like an
  API key, for an organization token that only the routes of the
  `Organization` tag accept; every account route treats it as no
  credential. Organization keys reach no account's data and take no seat.

### Human login

Human login establishes an identity (`login`, `name`, `email`, `teams`,
`idp_subject`, `member`) at the organization and hands it to the admission of
the account the member enters, which admits or refuses it and computes its
grants (decision 0007). The front ends are:

| Front end | Library |
|---|---|
| OIDC SSO (authorization code with PKCE) | `github.com/coreos/go-oidc/v3`, `golang.org/x/oauth2` |
| SAML 2.0 SSO (SP-initiated; IdP-initiated requests get `303` to the SP flow) | `github.com/crewjam/saml` |
| GitHub OAuth app, the managed-provider analog | `golang.org/x/oauth2` |
| Break-glass admin of an organization, at `/admin-login/{organization}`: a login and a PBKDF2-HMAC-SHA256 hash (below) that the operator holds, sets and replaces through the operator API ([0021](0021-capability-scope-and-supersession.md)); none disables it | `crypto/pbkdf2` |
| FIDO2 security keys for MFA | `github.com/go-webauthn/webauthn` |

Before any identity provider is configured, the organization reports its
provider as `EMPTY`, as self-hosted Spacelift reports for its account, and
only the break-glass login works. The facts behind the choices below are in
[report 36](../reference/36-identity-provider-integration.md).

**OIDC sign-in.**

- **Routes.** `/auth/login/{organization}` lists the organization's
  providers, or goes straight to the default one when there is only one;
  `/auth/login/{organization}/{provider ID}` starts a sign-in; every OIDC
  provider redirects back to `/auth/oidc/callback`. The `state` names the
  request, so one callback serves every organization.
- **The request.** Starting a sign-in stores a row of
  `sso_requests(id, organization_id, identity_provider_id, purpose,
  link_id, state_hash, nonce, pkce_verifier_sealed, browser_hash,
  return_to, created_at, expires_at, consumed_at)` and sets the cookie
  `__Host-infraweave_sso` (`HttpOnly`, `Secure`, `SameSite=Lax`, `Path=/`)
  whose SHA-256 is `browser_hash`. The callback consumes the row once,
  within 10 minutes, and only from the browser holding that cookie, so a
  code cannot be replayed or carried to another browser. The authorization
  request carries a PKCE `S256` challenge, the nonce, the scopes `openid`,
  `email`, `profile` and `groups`, and `max_age=0` with `prompt=login` when
  the purpose is linking or re-authentication. `return_to` is a path on
  the public URL, never another host.
- **Verification.** `github.com/coreos/go-oidc/v3`'s `oidc.NewVerifier`
  takes the key set of the OIDC adapter, the same one OIDC API keys use: it
  fetches only over HTTPS, caps each document at 1 MiB, caches a JWKS for an
  hour, refetches for an unknown `kid` at most once a minute, and removes
  `x5c`, `x5t` and `x5t#S256` from each key before parsing it, because
  go-jose hashes `x5c` with SHA-1, which the certified FIPS mode refuses.
  go-oidc's own remote key set is not used. Beyond go-oidc's issuer,
  audience, expiry and algorithm checks, the callback refuses an ID token
  whose nonce differs, whose `sub` is empty, whose `azp` is not the client
  when it has more than one audience, or, when the request carried
  `max_age`, whose `auth_time` is missing or older than it; clock skew is
  60 seconds.
- **Claims.** The stable subject comes from the claim the provider's claim
  mapping names as `subject`: `sub` by default, and `oid` for Microsoft
  Entra ID, whose `sub` differs for each application. `member_identities`
  keys on it alone, and an ID token without it is refused. `login` comes
  from `preferred_username`, then `email`, then `sub`; `name` from `name`;
  `email` from `email`. A provider's claim mapping, as Spacelift's
  `claimMapping` entries carry it, may name other claims for `login`,
  `name`, `email` and the groups. The e-mail is
  shown and offered for invitations only when `email_verified` is `true`;
  nothing is linked or matched by it. `picture`, or GitHub's `avatar_url`, is
  kept as the member's picture when it is an https URL. The groups come from the mapped
  claim, `groups` by default, as strings; a missing claim, or one replaced
  by `_claim_names`, means no groups, not a failed sign-in. The ID token's
  `sid` is kept in the session for back-channel logout. The provider's
  access and refresh tokens are discarded.
- **The member.** The verified identity resolves to a member through
  `member_identities`. An unknown subject creates an `active` member with
  that identity, unless SCIM manages the provider; a `pending` member
  invited under that login becomes `active`; a `deactivated` member is
  refused. The sign-in sets `members.last_seen_at` and creates a `WEB`
  session of actor kind `user` with no account, carrying the provider, the
  subject, the groups as its original teams, and `original_member`; account
  switching then enters an account as for any member session.
- **The person's own view.** `User` answers the caller's own details and no
  other member's: `email` from the session, or the member when the session
  names none; `avatarURL` the picture of the latest sign-in; `since` the
  member's first login to the account; `isFirstUser` true while no other
  member has logged in to it; and `securityKeys` the member's own.
  `account_logins` keeps each member's first login to each account, and
  outlives the admission and the sessions. An API key answers none of them.
- **Saving a provider.** `oidcCreate` stores the provider disabled, and the
  saving admin's next sign-in through it, started from the answer, enables
  it. Until one sign-in succeeds, a misconfigured provider never replaces a
  working one. `oidcUpdate` changes only the claim mapping, never the
  issuer or client credentials that sign-in depends on, so it keeps the
  provider's enabled state and the next sign-in reads the new mapping.

**Logout.** `POST /auth/logout` revokes the session and, when the provider
advertises an `end_session_endpoint`, answers its URL with the ID token hint
and the public URL as `post_logout_redirect_uri`, as the `Session`'s
additive `logoutUrl` (DV-138). The ID token is sealed beside the session
and carried to each session an account switch replaces it with. A provider that sends
back-channel logout tokens posts them to `/auth/oidc/backchannel-logout`;
go-oidc's `VerifyLogout` checks the token, each `jti` is accepted once, and
the sessions with that provider and `sid`, or that subject when it names no
`sid`, are revoked. The token's subject is the provider's `sub`, so the
fallback finds sessions only when the claim mapping's `subject` is `sub`. Front-channel logout is not offered, because it relies
on third-party cookies.

**SAML sign-in.** `github.com/crewjam/saml`'s `x/samlsp`, with
`github.com/russellhaering/goxmldsig` required at 1.6.1 or later.

- **Routes.** Each organization is its own service provider: its entity ID
  and metadata are at `/auth/saml/{organization}/metadata`, and its
  assertion consumer service at `/auth/saml/{organization}/acs`, with the
  HTTP-POST binding only.
- **Requests.** A sign-in is SP-initiated: the `sso_requests` row holds
  the AuthnRequest ID, signed with SHA-256, and the response must name it
  and the expected issuer. A response with no request ID, an IdP-initiated
  one, answers `303` to the organization's sign-in instead; only its
  unverified issuer picks the provider, and nothing else of it is read.
- **Verification.** SHA-1 signatures and digests are refused. The service
  provider publishes no encryption key, so no assertion arrives encrypted,
  because AES-GCM and RSA-OAEP with SHA-1 fail in the certified FIPS mode.
  Each assertion ID is accepted once, across replicas, through a
  PostgreSQL replay store. Metadata given as a URL is fetched over HTTPS
  through the installation's outbound client, refreshed hourly and capped
  in size; metadata naming more than one identity provider is refused.
  Clock skew is 60 seconds.
- **Subject and claims.** A persistent NameID is the subject. Under the
  transient (the default) and e-mail formats the subject is the attribute
  the claim mapping names, and a response without it is refused. The claim
  mapping names the attributes for `login`, `name`, `email` and the groups,
  read as for OIDC.
- **Keys.** The service provider's signing key, RSA-2048 or P-256, is
  generated when the provider is created and sealed as the provider's
  secret ([0013](0013-secrets-at-rest.md)).

**GitHub OAuth.** `golang.org/x/oauth2`, with the endpoints built from the
GitHub base URL so GitHub Enterprise Server works, and `go-github` for the
user. `oauthRedirect` answers the authorize URL, with PKCE and an
`sso_requests` row whose state is its `temporaryToken`; GitHub returns to
`/auth/github/callback`, and `oauthToken` serves a client that exchanges the
code itself. `oauthUser` takes a GitHub token instead of a code. Either way
the subject is GitHub's numeric user ID, the groups are the user's teams in
the provider's GitHub organization as `<org>/<team>`, and a user outside
that organization is refused. An admin of that GitHub organization signs in
holding `organization-admin`.

**SCIM.** `github.com/elimity-com/scim`, mounted at `/scim/v2` on the same
router. A SCIM client belongs to one of the organization's identity
providers: `scim_clients(organization_id, id, identity_provider_id,
secret_hash, created_at)`, its secret shown once and stored as a SHA-256.
The client exchanges its ID and secret through the client-credentials grant
at `/oauth/token` for a token of actor kind `scim` that lasts an hour and
that only `/scim/v2` accepts. Users map to members with that provider's
identity, `externalId` or `userName` the subject; groups map to the IdP
groups the members report. Filters accept `eq` on `userName`, `externalId`,
`displayName` and `id`, and `members[value eq "…"]`; Entra ID's capitalised
operations and string booleans are read as their standard forms.
`active: false` and a delete deactivate the member, as
`organizationMemberDeactivate` does.

**Security keys.** `github.com/go-webauthn/webauthn`, limited to EdDSA, ES256
and RS256 credentials with attestation conveyance `none`; a registration
whose attestation statement names another format than `none`, `packed` or
`fido-u2f`, or another algorithm, is refused before the library verifies
it. Keys belong to the member: `security_keys(organization_id, member_id,
id, name, credential_id, public_key, sign_count, created_at, last_used_at)`.
When the organization enforces MFA, a sign-in through a provider is
completed only after a key assertion, and a member with no key registers
one first; the session records the assertion's time. Re-authentication for
linking and enforcing asks the provider for `prompt=login` and a key
assertion.

**The break-glass admin.**

- **Per organization, held by the operator.** Each organization has at most
  one break-glass credential. The operator sets it when it creates the
  organization and replaces or removes it through the operator API;
  organization admins can neither read nor change it. Table
  `organization_break_glass(organization_id, login, password_hash,
  updated_at)`, one row or none per organization.
- **An organization admin, nothing more.** A break-glass sign-in is a
  browser session with actor kind `break_glass`, the organization admin role
  and no account. It reaches the `Organization` and `SSO` tags and the
  console's organization settings, so it can repair identity providers, MFA
  and members, and no account admits it, so it reads no account's data and
  holds no account role. It is not a member and takes no seat.
- **Audited.** Every break-glass sign-in and every change it makes is an
  entry of the organization's audit trail
  ([0015](0015-events-notifications-webhooks-audit.md#audit-trail)), with
  the actor kind `break_glass`.

**The break-glass password hash.**

- **Algorithm.** PBKDF2 with HMAC-SHA256 from Go's standard `crypto/pbkdf2`,
  600,000 iterations, a 16-byte random salt and a 32-byte output.
- **Format.** `$pbkdf2-sha256$i=<iterations>$<salt>$<hash>`, salt and hash in
  unpadded standard base64. Verification compares in constant time.
- **Producing it.** `infraweave auth hash-password` reads the password on
  standard input and prints the hash, so the password never appears in a
  process list or shell history.
- **Iterations.** A hash below 600,000 iterations, with an unknown prefix or
  with a short salt is refused with `422`, problem `validation-failed`, naming
  the field. A hash with more iterations is accepted, so the cost can rise
  without a release.

### The principal

`authn.Middleware` (chi) puts an `authn.Principal` in the request context:

| Field | Meaning |
|---|---|
| `Kind` | `user`, `api_key`, `run`, `organization`, `break_glass`, `operator`, `scim`, `worker`, `runner`, `anonymous`; `chat`, for a person who acts from a chat channel and is no managed user, is given by no credential |
| `ActorID` | user ULID, API key ULID, organization key ULID, organization ULID for `break_glass`, SCIM client ULID for `scim`, run ULID for `run` and `runner`, or worker ULID |
| `SessionID` | the session ULID |
| `OrganizationID`, `AccountID`, `MemberID` | from the session; `AccountID` is empty for an organization or break-glass principal and for a member session no account admits; `MemberID` is empty for both of the first two |
| `Login`, `Teams`, `Admin` | from the session |
| `Channel`, `Scopes` | the session channel, and an OAuth grant's scopes |
| `RunID`, `StackID` | set for `run` |

- **Operator principals.** The operator API of
  [0021](0021-capability-scope-and-supersession.md) accepts only `operator`
  principals. An operator key is an ID and the SHA-256 of its secret in the
  installation's configuration, `auth.operator.keys`, so it exists before
  any organization does; it is exchanged at `POST /auth/token` for an API
  token whose audience is the operator API, and every other route treats that
  token as no credential. An operator principal holds no role in any
  organization or account ([0007](0007-authorization-spaces-and-roles.md)).
- **Worker principals.** The worker API of
  [0008](0008-run-execution-and-worker-protocol.md) accepts a worker session
  token on its launcher's routes, as a `worker` principal whose actor is the
  worker, with no session, organization or account; the token's worker and
  expiry ride on the request beside it, for the poll's renewal. A worker
  principal holds no role, and every other route treats its token as no
  credential.
- **Runner principals.** The worker API's run routes, those whose security
  names `runToken`, accept a run token alone, as a `runner` principal whose
  actor is the run, with no session, organization or account; the run rides
  on the request, and the route answers only that run. The launcher's routes
  treat a run token as no credential, and the run routes a worker session
  token, so neither token reaches the other's operations. A runner principal
  holds no role.
- **Run token admission.** A launcher admits each assignment's run token
  before it uses it, apart from the server that delivered it: an ES256 JWT
  whose `kid` names a key `GET /worker/v1/run-token-keys` answers its worker
  session, whose signature that key verifies, whose `iss` is that server's,
  whose one `aud` is `infraweave-runner`, whose `iw_kind` is `runner`, whose
  `sub` is the assigned run and whose times hold within 30 seconds. The
  route answers the issuer, the audience and the public `api-token` keys,
  at most 16 RFC 7517 keys with no private member, to a worker principal
  alone. The launcher reads them only from the server it is configured for,
  caches them for at most five minutes and reads them once more for an
  unknown `kid`, so a rotated key is found and an unrelated installation's
  is not. A refused token, or keys it cannot read, fails the run in its
  preparing state before its specification, source, tools or container
  ([0008](0008-run-execution-and-worker-protocol.md)), with a fixed note
  that names no token.
- **Organization principals.** The routes of the `Organization` tag accept
  an organization token, a break-glass session, and a member session or CLI
  token whose member holds the organization admin role, whichever account
  it is in. The `SSO` tag's routes accept the last two only, except
  `oidcSubjectTemplate`, which is an account route. Every account route
  treats an organization token or a break-glass session as no credential.
- The caller key for decision 0003's idempotency keys and rate-limit buckets
  is `<kind>:<actor ID>`, so all sessions of one API key share one budget.
- A request with no credential on a route that needs one answers `401`,
  problem `unauthenticated`, with `WWW-Authenticate: Bearer`. A token with
  the wrong `aud` (a worker or run token on the public API, an MCP access
  token anywhere but its resource) is treated as no credential, and so is a
  member session with no account on an account route. Two surfaces accept a
  credential of another audience. `/mcp` also takes an API token, unnarrowed,
  as Spacelift's takes spacectl tokens ([0019](0019-ai-provider-boundary.md)),
  because a token already able to call every operation gains nothing there.
  `/state/v1` takes the API's tokens and API keys for reads alone
  ([0010](0010-state-backend.md)), because `terraform_remote_state` and
  `terraform state pull` send HTTP Basic credentials alone.
- Worker tokens are accepted only on `/worker/v1`, which has its own
  middleware owned by [0008](0008-run-execution-and-worker-protocol.md). Run
  tokens are accepted there and on the state backend, `/state/v1`
  ([0010](0010-state-backend.md)), where Terraform sends them as the HTTP Basic
  password with the username `run`.
- `/state/v1` also accepts, under the Basic username `api`, an API key as
  `<id>:<secret>` or an API, CLI, Terraform CLI or in-run token as the
  password, for read-only external state access, and answers a run token used
  on another stack's state as the run's stack would be answered; which of them
  may read which stack is [0010](0010-state-backend.md)'s.

### Terraform login

`terraform login` and `tofu login` open `/terraform-login` in the member's
browser ([0014](0014-module-and-provider-registry.md)). The server always
answers a page there, which it renders itself, as it does its sign-in pages.
The page says that Terraform or OpenTofu is asking to sign in as the member,
lists the accounts that admit them, with the one the browser works in or the
only one selected, and has **Authorize** and **Cancel** buttons.

- **Always asked.** Any program on the member's computer can open the
  address and listen for the code, and `terraform-cli` proves nothing about
  which one did, so no code is issued without the member's answer, with one
  account too. [RFC 8252 section 8.6](https://www.rfc-editor.org/rfc/rfc8252#section-8.6)
  advises the same for native clients. Spacelift asks for the account alone
  (C363).
- **Authorize** posts the form with the `Origin` check above, under the
  admission fence, seat check and LOGIN policies that consent for MCP has
  below, and records the browser session's original identity facts with the
  code. The code is for the chosen account; the browser goes on working in its
  own. A refusal is a page.
- **Cancel** issues nothing and stays on the server's page, which says to
  stop the command in the terminal. The browser is not sent back with
  `access_denied`: Terraform answers it with an empty page and waits on.

### The OAuth authorization server for MCP

infraweave serves its own minimal OAuth 2.1 authorization server for the
MCP surfaces `/mcp` ([0019](0019-ai-provider-boundary.md)) and `/flows/mcp`
with its per-flow servers ([0018](0018-flows-runtime.md)). It is part of the
`access` domain ([0004](0004-repository-architecture.md)), beside sessions,
because every grant is a session row; the MCP surfaces only verify its
access tokens, and `/mcp` also API tokens (below). Each MCP surface
publishes protected-resource metadata ([RFC 9728](https://www.rfc-editor.org/rfc/rfc9728))
at `/.well-known/oauth-protected-resource<resource path>` naming this
server.

| Endpoint | Contract |
|---|---|
| `GET /.well-known/oauth-authorization-server` | [RFC 8414](https://www.rfc-editor.org/rfc/rfc8414) metadata: `issuer` the public URL; the three endpoints below; `response_types_supported: ["code"]`; `grant_types_supported: ["authorization_code", "refresh_token"]`; `code_challenge_methods_supported: ["S256"]`; `token_endpoint_auth_methods_supported: ["none"]`; `scopes_supported: ["mcp:read", "mcp:write"]` |
| `POST /oauth/register` | [RFC 7591](https://www.rfc-editor.org/rfc/rfc7591) dynamic client registration of public clients, without an initial access token. Every redirect URI must be a loopback URI ([RFC 8252](https://www.rfc-editor.org/rfc/rfc8252), `http` on `127.0.0.1`, `[::1]` or `localhost`, any port) or an `https` URI; anything else answers `invalid_redirect_uri` naming it. Registration is rate-limited by client address (decision 0003) |
| `GET /oauth/authorize` | Authorization code with PKCE `S256` only: a request without `code_challenge`, or with `plain`, answers `invalid_request`. `resource` ([RFC 8707](https://www.rfc-editor.org/rfc/rfc8707)) is required and names one MCP surface. The server stores the request for 10 minutes and answers `302` to the console's consent page, `/consent/{id}`, which signs the member in first when there is no browser session. Until the client and redirect URI are known good, a refusal answers `400` with OAuth's JSON error (`401` for `invalid_client`); after, it redirects to the client with `error`, `error_description` and `state` |
| `POST /oauth/token` | `authorization_code` with `code_verifier`, and `refresh_token`. A code is single-use and lives 60 seconds; redeeming it twice revokes the grant it made. Every refresh returns a new refresh token and spends the old one; presenting a spent refresh token revokes the whole grant. A refresh's `scope` narrows that access token alone, never the grant. Answers carry `Cache-Control: no-store` |

- **Consent in the console.** The consent page is a console route
  ([0023](0023-console.md)) on the console's browser session. It shows the
  client's name, its redirect host, the scopes and the account switcher,
  which it reads through `GET /auth/oauth/requests/{id}`, and approves or
  denies through `POST /auth/oauth/requests/{id}/approve` (with the
  account) and `/deny`, cookie-authenticated with the `Origin` check above.
  Approving and denying answer `redirectTo`, the client's redirect URI with
  the code or `access_denied` and the state, where the page sends the
  browser. Only a member's browser session reaches the three operations;
  any other credential answers `403`. The grant is for the account chosen
  there: the member must be admitted to it, and its redirect URI must be
  loopback or match that account's `oauthRedirectAllowedHosts`, or the
  approval answers `403`; a request already decided, or expired, answers
  `404`.
- **Account admission and identity facts.** Consent and code redemption use the
  account's active authorization scheme under the account admission fence.
  LOGIN_POLICIES admits active organization members without requiring a managed
  membership row. Consent atomically records the exact browser's original
  membership, teams and IdP facts with its code, preserving unknown versus known
  empty values. Redemption reevaluates current LOGIN policies and creates its
  own account-qualified session grants; it copies no browser grants or scheme
  transition exception. A refused evaluation commits its evidence without
  spending the code. The snapshot outlives the browser's logout or expiry.
  Refresh rotates the same grant session, retaining its frozen LOGIN grants,
  original facts and effective teams. Managed-user refresh still reads current
  managed groups. Account policy/scheme changes revoke affected grants through
  the existing session controls. An expired request or code cannot be approved
  after waiting on a transaction lock; the final write checks wall-clock expiry.
- **Redirect allowlist.** `oauthRedirectAllowedHosts` is an account setting,
  a list that account admins maintain, of entries a bare host or one
  leading `*.`, for `https` only, as Spacelift's OAuth redirect allowlist is
  ([22 section 7.3](../reference/22-intelligence.md#73-authentication)).
  There is no built-in list of client hosts.
- **Scopes.** `mcp:read` and `mcp:write`, which implies `mcp:read`. A scope
  only narrows: the token acts as the member in the grant's account, with
  that member's grants (0007), and `mcp:read` keeps it to the read tools.
  0019 and 0018 say which tools and operations each scope reaches.
- **Tokens.** Access tokens are JWTs signed under the `api-token` purpose,
  with `aud` the resource URL, `iw_kind: oauth` and `scope`. Refresh tokens
  are opaque 32-byte secrets stored as SHA-256 in the grant's session row.
  Revoking the session, deactivating the member or removing the member from
  the account ends the grant.

### In-run API token

- Minted at each handover to `INITIALIZING`, `PLANNING`, `APPLYING`, `DESTROYING` or `PERFORMING` and
  delivered sealed with the run's other secret material
  ([0013](0013-secrets-at-rest.md)).
- Valid only while its run is in one of those five states, for the API and for the registry protocol alike: the middleware
  checks the run's state on every request, from the same cache as sessions.
- Its rights are the stack's grants narrowed by 0007's in-run restriction: no
  state access but a read of another stack's state through `/state/v1`
  ([0010](0010-state-backend.md)), no run, task or log access, and no
  write-only values; a stack with no role binding gets read-only access.
- `sub` is `<stack or module slug>/<run ULID>`, so the directory part is the
  caller ID, as the Spacelift provider's `spacelift_current_stack` reads it.

### OIDC federation token

- **Issuer.** `auth.federation.issuer`, default the public URL, so a relying
  party registers one identity provider per installation.
  `auth.federation.jwks_uri` overrides the discovery document's `jwks_uri`,
  as self-hosted Spacelift's `FEDERATION_CUSTOM_ISSUER` and
  `FEDERATION_CUSTOM_JWKS_URI` do.
- **Audience.** `auth.federation.audience`, default the
  issuer's host without scheme, followed by `/` and the run's account
  slug. The setting is a prefix, not the whole audience, so a custom
  setting keeps the account slug too and one account's token never
  satisfies another account's trust policy. Spacelift's default audience
  is its account's host, so a trust policy that checks the audience
  accepts only one account's tokens; the account slug keeps that property
  on an installation that hosts many accounts. `aud` is that one string,
  unless the run's stack names OIDC audiences.
- **Stack audiences.** A stack's `oidcAudiences`, an infraweave field of
  its create, update and read schemas (DV-141), names at most 5 further
  audiences, each 1 to 255 characters of printable ASCII with no
  whitespace and none repeated; any other list answers `422`
  `validation-failed` naming the entry. With any, the token's `aud` is a
  list: the account's audience first, then the stack's in order, so one
  token satisfies a cloud's trust policy and, say, a Vault role bound to
  another audience. With none, `aud` stays one string, so a relying party
  that accepts only a string keeps working. A module's test run carries
  no extra audience.
- **AWS session tags.** A stack labelled `feature:aws_oidc_session_tagging`,
  the label Spacelift gives the same feature, puts the claim
  `https://aws.amazon.com/tags` in its runs' tokens, in the shape AWS STS
  reads from a web identity token: `principal_tags` of `spaceId`,
  `callerType`, `callerId`, `runType`, `runId` and `scope`, each a list of
  its claim's one value cut to AWS's 256-character limit, and
  `transitive_tag_keys` `["spaceId", "callerId"]` (DV-141). A trust policy
  then conditions on `aws:RequestTag/callerId` and the others instead of
  encoding them in `sub`, and allows `sts:TagSession` as STS requires for
  tags. Without the label the claim is absent. Spacelift's exact tag set
  is unconfirmed by a capture; infraweave's is fixed by a golden test.
- **Discovery.** `GET /.well-known/openid-configuration` returns `issuer`,
  `jwks_uri`, `response_types_supported: ["id_token"]`,
  `subject_types_supported: ["public"]`,
  `id_token_signing_alg_values_supported` and `claims_supported`.
  `GET /.well-known/jwks` returns the federation keys only, `next`,
  `active` and `retiring`, sorted by `kid`, each with `use: sig`, `alg` and
  `kid` and never a certificate, so `id_token_signing_alg_values_supported`
  is the algorithms of those keys. Both answer `GET` and `HEAD` with no
  credential and `Cache-Control: public, max-age=3600`, and an issuer with
  a path serves both under that path too, since discovery appends the
  document's path to the issuer; an issuer on another host is the
  operator's proxy's. Both are the installation's, so `oidc-federation`
  gates neither: it applies where a token is minted and to the subject
  template.
- **Claims.** Exactly report 12's set
  ([6.3](../reference/12-cloud-integrations-and-oidc.md#63-claims)): `iss`,
  `sub`, `aud`, `exp`, `iat`, `jti`, `nbf`, `spaceId`, `spacePath`,
  `callerType`, `callerId`, `runType`, `runId`, `scope`, with `scope` by
  report 12's table ([6.4](../reference/12-cloud-integrations-and-oidc.md#64-scope)),
  and the AWS session tags claim only when the stack asks for it, which
  `claims_supported` lists after them. A testing run gets `write`. Where Spacelift's claims say `root`, the
  account's top space is named by the account's slug (0007).
- **Subject template.** The account setting `oidc_subject_template`, empty
  meaning the default
  `space:{spaceId}:{callerType}:{callerId}:run_type:{runType}:scope:{scope}`.
  `accountSetOIDCSubjectTemplate` sets it and `oidcSubjectTemplate` reads
  the template in effect.
  Validation is report 12's
  ([6.5](../reference/12-cloud-integrations-and-oidc.md#65-subject-and-subject-templates)):
  at most 1000 characters, known placeholders only, the restricted character
  set, and a rendered subject of at most 2048 characters. A failure answers
  `422`, problem `validation-failed`, whose `errors` entry names the
  offending placeholder or character.
- **Refresh.** The runner asks for a new token 15 minutes before expiry, or
  halfway to it when the token lives no longer than that, through the
  worker API's `POST /worker/v1/runs/{run}/oidc-token`
  ([0008](0008-run-execution-and-worker-protocol.md#the-worker-api)), and
  rewrites `/mnt/workspace/infraweave.oidc` atomically; the environment
  variable keeps the token of the phase start. A failed call is retried
  with backoff until the held token expires and never fails the phase. The
  run token lives until the run ends plus one hour, at most 24 hours, so a
  refresh is possible for as long as a run can be in a phase. A tracked
  run without autodeploy gets a `read` token for planning and a new
  `write` token at the `PREPARING_APPLY` handover.

### AWS external ID and session name

These are fixed formats, not configuration, because a change breaks every
customer role:

| Item | Format |
|---|---|
| External ID, stack | `<account slug>@<integration ULID>@<stack slug>@<read or write>` |
| External ID, module | `<account slug>@<integration ULID>@<module slug>@<read or write>` |
| External ID, a stack's legacy AWS role | `<account slug>@<stack slug>`, for both sides |
| Suffix | `read` for planning phases and proposed runs; `write` for applying, tasks, destroy runs and module test runs |
| Assume role on worker, `workerAssumeWith: WORKER_CREDENTIALS` (the default) | the integration's custom `externalId` when set, else the generated one; the worker calls `sts:AssumeRole` with its own ambient credentials (the AWS SDK's default chain: instance role, EKS Pod Identity, IRSA or environment) |
| Assume role on worker, `workerAssumeWith: RUN_TOKEN` | none: the worker calls `sts:AssumeRoleWithWebIdentity` with the run's OIDC federation token, which takes no external ID or session tags, so a custom `externalId` is refused with `422` `validation-failed` |
| `RoleSessionName` | `<run ULID>@<stack or module slug>@<account slug>`, cut to 64 characters |

A role's trust allows `sts:AssumeRole` under the external ID and, for a
caller whose session carries tags, `sts:TagSession` in a separate statement
for the same principal without it. Such callers are an integration with
`tagAssumeRole` and every EKS Pod Identity session, whose tags are
transitive. `sts:ExternalId` is no condition key of `sts:TagSession`, so one
statement that holds both actions refuses them.

`workerAssumeWith` is infraweave's (DV-140). `WORKER_CREDENTIALS` keeps a
role written for Spacelift's worker mode working unchanged; `RUN_TOKEN`
serves a worker with no AWS identity of its own, whose role trusts the
installation's OIDC provider instead. Either way the worker,
`internal/agent/cloudauth` in the launcher's preparation, assumes the role
for the integration's duration, up to 12 hours, and the server never holds
the credentials.

`installationAwsAccountId` answers the AWS account of the identity the
server assumes roles with, read once through `sts:GetCallerIdentity`, so a
customer can write it into a trust policy. Without AWS credentials it answers
`403`, problem `installation-unsupported`.

Attaching an integration the server assumes, changing an attachment's sides
and setting a stack's legacy AWS role first assume the role with the external
ID of each side, for 900 seconds, and discard the credentials; a role that
refuses answers `422` with the detail `you need to configure trust
relationship section in your AWS account` and a field error per side.

### Azure integration credentials

An Azure integration's runs sign in as its Entra application in the
customer's tenant. Its `credentialType` (DV-142) says how:

| `credentialType` | The application holds | The run receives |
|---|---|---|
| `CLIENT_SECRET` (the default) | a password the server adds, seals and rotates daily | `ARM_CLIENT_SECRET`, a secret |
| `FEDERATED_CREDENTIAL` | one federated identity credential per attached stack, run type and scope, trusting the run's OIDC federation token | `ARM_USE_OIDC` and `ARM_OIDC_TOKEN_FILE_PATH`, the token's file |
| `WORKER_IDENTITY` | one federated identity credential per identity the pools of its attached stacks declare, for the audience `api://AzureADTokenExchange` | `ARM_USE_OIDC`, and from the worker `ARM_OIDC_TOKEN`, write-only |

Every run also receives `ARM_CLIENT_ID`, `ARM_TENANT_ID` and, from the
attachment or the integration's default, `ARM_SUBSCRIPTION_ID`. Entra lets
an application hold 20 federated identity credentials; a write that would
need more answers `409` `invalid-state` and changes nothing.

Entra ID is eventually consistent, so for two minutes after it creates an
application the installation retries a `404`, and a `403
Authorization_RequestDenied`, of any call on that application for up to 30
seconds. The `403` is retried because `Application.ReadWrite.OwnedBy`
covers owned applications alone, and a replica that does not hold the
ownership yet may refuse as it would without the permission. On an older
application both are answered at once.

A new client secret takes a moment to reach every replica too, and Entra
answers `AADSTS7000215`, as for a wrong secret, until it does. For two minutes
after it adds a secret, at creation, a change of type or a rotation, the
server signs in as the application before each handover and retries that
answer every 2 seconds for up to 20, less than the 30 seconds a worker gives a
handover. Any other answer, such as that of a tenant without consent, ends the
wait. The run is handed the secret either way, and a secret Entra still
refuses fails it with Entra's own error. One replica that knows the secret
does not prove that all do, so the wait makes the refusal rare, not
impossible.

A private worker pool declares the platform identity its workers hold in
`identity`, through the worker pool API or, for a Managed Kubernetes pool,
its WorkerPool's `spec.identity`:

| `provider` | `issuer` | `subject` |
|---|---|---|
| `AZURE_MANAGED_IDENTITY` | `https://login.microsoftonline.com/<tenant>/v2.0` | the managed identity's object ID, kept in lower case |
| `GCP_SERVICE_ACCOUNT` | `https://accounts.google.com` | the service account's unique ID |
| `AWS_IAM_ROLE` | the account's outbound identity federation issuer, `https://<id>.tokens.sts.global.api.aws` | the role's ARN, `arn:aws:iam::<account>:role/<name>` |
| `KUBERNETES_SERVICE_ACCOUNT` | the cluster's OIDC issuer URL exactly as its tokens carry it, on AKS with a trailing slash | `system:serviceaccount:<namespace>:<name>` |

An administrator of the pool's space declares it; the worker does not
report it, so a compromised worker cannot widen what an application
trusts. The issuer is an http or https URL of at most 600 characters, and
the subject a GUID, a run of decimal numerals, a role's ARN or a
Kubernetes service account by provider. The issuer is kept as given,
since Entra matches it exactly. Attachment
and integration writes bring a `WORKER_IDENTITY` application's credentials
in line with the pools' identities, and the hourly maintenance pass does
so after a pool's identity changes. Pools that declare the same identity
share one credential.

A pool on AKS declares `KUBERNETES_SERVICE_ACCOUNT`, and the application
trusts the cluster's service account token directly, in one exchange.
`AZURE_MANAGED_IDENTITY` is for a virtual machine or Container Apps, whose
metadata endpoint issues the managed identity's token. On AKS that token
is itself obtained with a federated credential, and Entra refuses it as an
application's client assertion: `AADSTS700231: Token obtained using a
federated identity credential may not be used as a federated identity
credential`. The failure of such a pool's run carries Entra's message and
names the provider to declare.

One declared identity serves an AKS pool's three clouds:

| Integration | What a worker on AKS presents | What the customer trusts |
|---|---|---|
| Azure, `WORKER_IDENTITY` | the projected service account token | infraweave writes the application's credential |
| Google Cloud, `generateCredentialsInWorker` | the same token | a provider of the cluster's issuer that allows the audience `api://AzureADTokenExchange`, and the subject's grant on the service account |
| AWS, `WORKER_CREDENTIALS` | a managed identity's token for an Entra application, which the launcher's own `cloud.aws` settings name and no pool declares | the launchers' AWS role |

AWS refuses no token obtained through a federated credential, so the
managed identity that AKS workload identity gives the launchers assumes
their AWS role whatever the pool declares.

At each phase's handover the server names, in the run specification's
`azureExchange`, the integration, the tenant, the application and the
pool's provider. Before the phase starts, the worker,
`internal/agent/cloudauth` in the launcher's preparation, obtains a token
of its own identity for `api://AzureADTokenExchange` from
`internal/agent/workeridentity`: on an Azure host, azidentity's managed
identity credential; on AKS, the service account token the workload
identity webhook projects for that audience into the file
`AZURE_FEDERATED_TOKEN_FILE` names; on Google Cloud, an ID token from the
metadata server; on AWS, `sts:GetWebIdentityToken` with the host's role
session, RS256 and five minutes, which needs the account's outbound
identity federation on. It presents that token through azidentity's client
assertion credential as the application, and Entra issuing an ARM token
proves the trust before the run's tool depends on it. The run receives
the identity's token itself in `ARM_OIDC_TOKEN`, which the azurerm
provider presents as its client assertion, so neither the server, the
workspace nor any artifact holds a credential. A refusal fails the run in
its preparing state with `Azure integration <name> could not exchange the
worker's identity: Entra ID refused it: AADSTS<code>: <description>.`,
Entra's own description, and never the token.

Entra ID is eventually consistent, so a sign-in soon after the application
gained its credential, or the tenant its service principal, may reach a
replica that holds neither yet. The worker retries a refusal that says so
after waits of 2, 4, 8 and 16 seconds, 30 seconds in all and never past the
run's preparing deadline:

| Code | What Entra does not find |
|---|---|
| `AADSTS70021`, `AADSTS700211`, `AADSTS700213` | a federated credential that matches the token, its issuer or its subject |
| `AADSTS70025` | any federated credential of the application |
| `AADSTS7000229` | the application's service principal in the tenant |

Microsoft names [`AADSTS70021`](https://learn.microsoft.com/en-us/entra/workload-id/workload-identity-federation-considerations#time-for-federated-credential-changes-to-propagate)
for a credential that has not propagated; `AADSTS700211` and
`AADSTS700213` give the same message for one member. The other two describe
an object a replica that lags does not hold. Every one of them is also the
answer to a trust that was never set up, so a lasting refusal fails the run
up to 30 seconds later, with the last answer's code and description. Any
other code fails it at once, `AADSTS700212` included: there a credential
for the issuer and the subject exists, for another audience.

The kubelet replaces a projected token once a fifth of its lifetime is
left, so the worker reads the file at every exchange and keeps no token.
The run holds the token its phase started with, and the azurerm provider
presents it again for each new Azure token until the phase ends, up to the
70 minute run timeout. The webhook's default lifetime of an hour may leave
12 minutes, so the deployments set
`azure.workload.identity/service-account-token-expiration` to 28800
seconds, which leaves at least 96.

A stack on the public pool, or on a pool that declares no identity, fails
its handover with `Azure integration <name> trusts the identity of the
worker pool its stack runs on, and worker pool <pool> declares no
identity.`

### Google Cloud integration credentials

A stack's Google Cloud integration is served as Spacelift's hosted product
serves it, deprecated in favour of the OIDC federation token
([0021](0021-capability-scope-and-supersession.md#deprecated-and-superseded-candidates-pd-02)),
with a second mode that Spacelift does not have (DV-144).
`PUT /stacks/{stackId}/gcp-service-account` (`stackIntegrationGcpCreate`)
creates or replaces it, `DELETE` on the same path
(`stackIntegrationGcpDelete`) removes it, and both answer a
`StackIntegrationGcp`, as Spacelift's do: create the integration
(`StackIntegrationGcp!`), delete it inactive, with `serviceAccountEmail`
null and `tokenScopes` empty. `StackIntegrations.gcp`, a required
`StackIntegrationGcp`, shows it on the stack. Both carry
`deprecated: true` and are authorized as `STACK_GCP_INTEGRATION_CREATE` and
`STACK_GCP_INTEGRATION_DELETE` on the stack. Its `generateCredentialsInWorker`
chooses the mode:

| | Server-minted (`false`, the default) | Worker-generated (`true`) |
|---|---|---|
| Request members | `tokenScopes`: at least one, each an `https://www.googleapis.com/auth/…` URL, none empty or repeated | also `workloadIdentityProvider` (`projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>`) and `serviceAccountEmail`, both required, and `audience`, an application ID URI, which a pool whose identity is `AZURE_MANAGED_IDENTITY` needs |
| Service account | a dedicated one the installation creates in `cloud.gcp.project`: account ID `iw-` and the stack's ULID in lower case, display name the stack's slug cut to 100 characters, description `infraweave-<account slug>-<stack ULID>` | the customer's, which infraweave neither creates nor deletes |
| Who obtains the token | the server, as the installation's Google identity, through IAM Credentials `generateAccessToken` | the stack's private worker, which exchanges its pool identity's token at Google's Security Token Service through the customer's provider and impersonates the customer's account |
| `StackIntegrationGcp` | `activated`, `serviceAccountEmail` (the created account), `tokenScopes`, `generateCredentialsInWorker`, `workloadIdentityProvider` (null) | the same members; `serviceAccountEmail` is the customer's account and `workloadIdentityProvider` the customer's provider |
| Needs `cloud.gcp.project` | yes; without it every operation of the integration answers `installation-unsupported` | no |

With `generateCredentialsInWorker` false, the worker-generated members are
refused. Creating the integration again keeps the service account and
replaces the scopes, as Spacelift's does (report
[12 section 5](../reference/12-cloud-integrations-and-oidc.md#5-gcp-service-account-integration-deprecated)).
The account ID follows from the stack, so a create retried after a lost
response finds the same account: Google answering `409` for it reads the
account back and succeeds. Deleting the integration, or its stack, deletes
the created account and then the integration; Google answering `404` for
the account counts as deleted. Switching an integration between the modes
is refused as invalid input that says to delete it first, because the
switch would orphan the created account.

A create answers once Google Cloud lets the installation read the new
account. Google Cloud IAM is eventually consistent, and Google documents
[waiting 60 seconds or more](https://docs.cloud.google.com/iam/docs/service-accounts-create)
before a new account is used, so the server reads the account every 2
seconds while IAM answers `404`. The create and the wait take at most 45
seconds, which leaves room for the answer within the server's 60 second
write timeout. The integration is stored before the wait, so an account
never lacks one, whether the wait times out, the client disconnects or the
server stops. A timeout answers `upstream-error` with Google's last status,
code and message; sending the create again keeps the account and waits
again, and deleting the integration deletes the account. An account a
create with a lost response left is read before its integration is stored,
which needs its unique ID; until the read succeeds the account keeps the
name the stack gives it, and the next create finds it.

An account infraweave can read is not yet one every Google Cloud service
accepts. Each service learns of it in its own time, so a customer's first
grant to it, or a run's first call with its token, may still be refused for
a while and is worth repeating.

At each phase's handover, a server-minted integration has the server
request a token for its account with the integration's scopes and a
lifetime of 3600 seconds, and hand it to the run as
`GOOGLE_OAUTH_ACCESS_TOKEN`, a secret variable, on the read and the write
side alike: the integration has one account and no sides. The token is
minted per handover and stored nowhere. IAM is eventually consistent, so a
`404` for an account this installation created less than two minutes
earlier is retried for up to 60 seconds.

A worker-generated integration answers no variable. The run
specification's `gcpExchange` names the integration, the provider's
audience (`//iam.googleapis.com/` and the provider's name), the service
account, the scopes, the lifetime of 3600 seconds, the token audience and
the pool's identity provider; none of them is a secret. Before the phase
starts, the worker, `internal/agent/cloudauth` in the launcher's
preparation, obtains a token of its pool's identity from
`internal/agent/workeridentity`: for `GCP_SERVICE_ACCOUNT` and
`AWS_IAM_ROLE` with the audience `https:` followed by the provider's
audience, which is Google's default for a provider, and for
`AZURE_MANAGED_IDENTITY` with the integration's `audience`, because Entra
ID issues a token only for a registered application. The provider's allowed
audiences name the token's `aud`, which is not always that `audience`: an
application that accepts v2.0 tokens is named by its client ID, so the
managed identity's token for `api://AzureADTokenExchange` carries
`fb60f99c-7a34-4190-8149-302f77469936`, Microsoft's public application ID
in every tenant. For `KUBERNETES_SERVICE_ACCOUNT` it presents the projected
token, whose one audience is `api://AzureADTokenExchange` itself whatever
the integration's `audience`, so the provider allows that URI. It exchanges that
token at `{sts}/v1/token` for a federated token with the `cloud-platform`
scope, uses the federated token once to call `generateAccessToken` on the
customer's account with the integration's scopes, and hands the run
`GOOGLE_OAUTH_ACCESS_TOKEN`, masked, unless the run's environment already
sets that name. The federated token is never logged and never reaches the
run. The customer owns the provider, its trust in the pool's identity and
the account's grant to that identity; infraweave creates none of them.

The installation's Google identity is configured under `cloud.gcp`:
`project`, where the stacks' accounts are created, a project of their own
that holds no other account
([0020](0020-reference-deployments-and-packaging.md#installation-identities)),
in which that identity holds `roles/iam.serviceAccountAdmin` and
`roles/iam.serviceAccountTokenCreator`; `identity`, described in
[The server's identity across clouds](#the-servers-identity-across-clouds);
`workload_identity_provider` and `service_account`, required with `aws` and
`azure` and refused with `default`; `audience`, required with `azure` and
refused otherwise; `iam_endpoint`, `iamcredentials_endpoint` and
`sts_endpoint`, https URLs, empty for Google's; and `ca_file`. No key file
is read. A `project` with no usable identity stops the server, naming the
setting. The launcher's `launcher.cloud.gcp.sts_endpoint` and
`launcher.cloud.gcp.iamcredentials_endpoint` (chart `cloud.gcp.stsEndpoint`
and `cloud.gcp.iamCredentialsEndpoint`; https only, empty for Google's)
point the worker's exchange.

A refusal fails the run in its preparing state and names the stack's
Google Cloud integration; no failure holds a token:

| Cause | The failure names |
|---|---|
| Google refuses the server-minted token | Google's HTTP status and `error.status` |
| A worker-generated integration's stack runs on the public pool, on a pool that declares no identity, or on an `AZURE_MANAGED_IDENTITY` pool with no `audience` | the missing identity, at handover |
| Google's Security Token Service refuses the pool's identity | the stage `exchange` and Google's error |
| IAM Credentials refuses the impersonation | the stage `impersonate`, the service account and Google's error |

Creating and deleting the integration are audited under the `STACK`
resource type with the two action names, as setting a stack's legacy AWS
role is; neither entry holds a token.

### The server's identity across clouds

The server signs in to the cloud it is not hosted on with its host's own
identity, never a foreign key or client secret
([0020](0020-reference-deployments-and-packaging.md#hosting-across-aws-and-azure)).
Its tokens come from one seam, `internal/cloud/adapters/hostidentity`, whose
sources answer a token for an audience: the Google metadata server, the
Azure managed identity or workload identity, and AWS's
`sts:GetWebIdentityToken`. An AWS role is assumed with
`sts:AssumeRoleWithWebIdentity` from the source's token, and Entra ID is
signed in to with it as a client assertion.

From AWS, two paths reach Entra ID, and `cloud.azure.identity` chooses:

- `aws`: AWS's outbound identity federation issues the assertion. Its
  issuer is the account's, its subject the host role's ARN, and Entra
  trusts it through a federated identity credential like any other
  issuer. It needs the account to enable the feature, and a regional STS
  endpoint.
- `platform`: the server signs its own assertion with the federation key
  ring ([Signing keys](#signing-keys)): `iss` the public federation
  issuer, `sub` `infraweave.server`, `aud` `api://AzureADTokenExchange`,
  `jti` a fresh ULID, five minutes. A run's federation subject is rendered
  from template segments that admit no `.`, and slugs and ULIDs carry
  none, so no run token can ever carry that subject, and a credential that
  trusts it admits only the server. It needs no AWS feature, but Entra
  must reach the issuer's discovery document and JWKS.

Both ship until the real-cloud proof settles which the AWS reference
deployment documents (RV-30). A worker on AWS uses only the first:
its pool declares `AWS_IAM_ROLE`. The second's worker form, an assertion
of the pool's subject that the server signs for its workers, is not
built; a worker holds no federation key, and the server signing on a
worker's behalf would let a compromised worker obtain Entra tokens for
any application its pool's subject is trusted by.

From Azure, the managed identity's token for an Entra application the
operator registers is a v2.0 token, whose issuer the IAM OIDC provider of
the AWS role's account pins in its
`https://login.microsoftonline.com/<tenant>/v2.0` form, with the
application's client ID its only client ID (RV-31). Entra ID itself is
reached as the operator application on Azure too: `cloud.azure.identity`
`azure` presents the managed identity's token for
`api://AzureADTokenExchange` as the application's client assertion, which
a federated identity credential naming the tenant's v2.0 issuer and the
identity's object ID trusts. On every host the server signs in to Entra
ID as the installation's one operator application, which owns every
application the server creates
([0020](0020-reference-deployments-and-packaging.md#installation-identities)).

Google Cloud is reached as the installation's own service account,
`cloud.gcp.service_account` where one is set, and `cloud.gcp.identity`
chooses how the server obtains its token:

- `default`: Application Default Credentials, the service account of a
  server hosted on Google Cloud, from the metadata server.
- `aws`: the host role's token from `sts:GetWebIdentityToken`, through
  AWS's outbound identity federation, presented at Google's Security
  Token Service for the audience `//iam.googleapis.com/` and
  `cloud.gcp.workload_identity_provider`; the federated token it answers
  impersonates `cloud.gcp.service_account`.
- `azure`: the managed identity's token for the Entra application that
  `cloud.gcp.audience` names, exchanged and used to impersonate in the
  same way.

The provider and the service account trust the host's identity as the
operator configures them; no Google key file is read on any host.

A refusal names the server's identity and the cloud's code with its own
message, never a token: `AWS STS refused the installation's own identity:
<code>: <message>.` and `Entra ID refused the installation's own sign-in:
AADSTS<code>: <description>.`, in an answer naming the integration. Every
other refusal of AWS, Microsoft Graph or Google Cloud, in an answer or a
run's note, carries the cloud's message beside its code the same way.

### Signing keys

- **Table** `signing_keys(id, purpose, algorithm, public_jwk jsonb,
  private_key_sealed, kms_key_ref, state, created_at, activated_at,
  retire_after, retired_at)`. `id` is the `kid`. `private_key_sealed` uses
  0013's column format; `kms_key_ref` replaces it when the key lives in a KMS.
- **Purposes and algorithms.**

  | Purpose | Algorithm | Published |
  |---|---|---|
  | `api-token` (API, organization, CLI, Terraform CLI, MCP access, in-run, worker and run tokens) | ES256 (P-256) | no; worker sessions read the public keys at `/worker/v1/run-token-keys` |
  | `federation` | RS256 (RSA 3072) by default; PS256 and ES256 selectable | yes, `/.well-known/jwks` |

- **Rotation.** States are `next`, `active`, `retiring` and `retired`. A
  daily periodic task, `authn.keys.rotate`, creates a `next` key 7 days before the
  active key turns 90 days old; the `next` key is published in the JWKS for at
  least 48 hours before it signs anything; the old key then becomes
  `retiring` and stays published until every token it signed has expired plus
  24 hours, then `retired`. `auth.signing.rotation: manual` disables the task
  for relying parties that hold an uploaded copy of the JWKS.
- **Algorithms.** `auth.federation.algorithm` picks the federation keys'
  algorithm: `RS256` (RSASSA-PKCS1-v1_5, the default) or `PS256`
  (RSASSA-PSS with a salt as long as the digest), each on RSA 3072, or
  `ES256` on P-256; all sign SHA-256, and FIPS 140-3 approves each
  ([0013](0013-secrets-at-rest.md)). Each `signing_keys` row's `algorithm`
  is its key's. The `api-token` keys sign ES256 whatever the setting.
- **Backends.** `auth.signing.backend: local` (default) generates keys of
  both purposes in process and seals them; `kms` takes operator-supplied
  key references (`awskms`, `gcpkms`, `azurekv`, `vault` transit), signs
  through the KMS, and rotates only when the operator adds a reference.
  Each purpose's first key is created on first use: the first `api-token`
  key when the first token is signed, and the first `federation` key when
  the first federation token is signed or the JWKS is first read, so the
  JWKS is never empty when a token can be presented. The daily rotation
  never creates the first `federation` key: an RSA 3072 key is slow to
  generate, above all under FIPS 140-3, and an installation that never
  federates never pays for one.
  - **References** name one fixed key pair each, because the row's
    `public_jwk` is read once: an AWS KMS key ID or ARN (not an alias), a
    Cloud KMS CryptoKeyVersion, a Key Vault key ID with its version, and a
    Transit key's `<mount>/<name>/<version>`. `kms_key_ref` stores
    `<provider>:<ref>`. Each purpose has its own list of `{provider, ref}`,
    oldest first: `auth.signing.kms_keys` for `api-token` and
    `auth.federation.kms_keys` for `federation`, and no reference is in
    both, since the purposes' keys stay apart. With `kms` and no
    `auth.federation.kms_keys` the start stops, naming the setting, so a
    KMS installation never keeps a federation private key in its database.
  - **Rotation.** The newest reference of a purpose that no key of it holds
    becomes its `next` key and signs once published for 48 hours, as a
    local key does, whatever the active key's age; with no key it is active
    at once. The daily task moves both purposes, each in its own
    transaction, so `rotation: manual` is refused with `kms`.
  - **Start.** Each replica reads every reference's public key at start,
    and a key that cannot sign its purpose's algorithm stops it, naming the
    reference: ECDSA P-256 for `api-token` and for `federation` under
    ES256, and RSA of at least 3072 bits for `federation` under RS256 and
    PS256 (AWS KMS `RSA_3072` or `RSA_4096`; Cloud KMS
    `RSA_SIGN_PKCS1_3072_SHA256` for RS256 and `RSA_SIGN_PSS_3072_SHA256`
    for PS256, or their 4096 forms; a Key Vault RSA key; Transit `rsa-3072`
    or `rsa-4096`). Credentials and clients are the KEK providers'
    ([0013](0013-secrets-at-rest.md)); `vault` keys use
    `secrets.kek.vault`'s address and auth.
- **Verification** caches public keys per replica; an unknown `kid` reloads
  the table at most once a second.

### Configuration

Strict YAML under `auth`: `api_issuer`, `run_api_token.issuer`,
`tokens.<kind>.ttl` (including `oauth_access`, `oauth_refresh`,
`oauth_code` and `federation`, an hour by default), `session.idle_timeout`, `session.max_age`,
`oidc_api_keys.allowed_issuers`, `oidc_api_keys.ca_file`, `federation.issuer`, `federation.jwks_uri`,
`federation.audience`, `federation.algorithm` (`RS256`, `PS256` or
`ES256`), `federation.kms_keys`, `signing.backend`,
`signing.rotation`, `signing.kms_keys`, `operator.keys`. A
`federation.issuer` or `federation.jwks_uri` that is not an absolute
`http` or `https` URL without a query or fragment stops the start, as
does a `federation.issuer` whose path is not segments of letters, digits
and `-._~`, under which the discovery routes are mounted; cloud relying
parties need `https`, which the deployment provides. Identity providers,
MFA enforcement, session limits and break-glass credentials are
organization data, not configuration; the operator API writes the
break-glass credential.


### Policy authorization phase

Organization authentication precedes account admission. In P13b, access evaluates
account LOGIN policies through its own `accessapi.LoginEvaluator`, injected by
app from policies after construction. Session creation, account entry and API key
exchange share the admission contract of 0007, including its root-admin API-key
exception. Scheme/policy mutations and required session revocation commit
together, preserving the caller/editor session as specified. Missing behavior
captures block their affected P13b implementation; P13 adds no login bypass.

## Rationale

- **PD-07: identical formats by default, with a configurable issuer and
  templates (option b).** Trust policies, Vault roles, CloudTrail filters and
  Azure federated credentials are infrastructure customers already wrote for
  Spacelift. Matching the claim names, the default subject template, the
  external ID and the session name lets a migrated stack assume the same
  roles once the customer adds infraweave's issuer to the trust, which they
  must do anyway because the signing key differs. Option (a) would forbid an
  installation's own issuer URL, which a self-hosted product cannot avoid.
  Option (c) would make every migration a trust-policy rewrite for no gain.
- **Authentication at the organization, authorization per account.** An
  organization is one company signing in through one set of identity
  providers, so one sign-in, one MFA rule and one seat per person are what
  the agreement covers. Its accounts are separate business entities, so each
  keeps its own login policies and bindings, and a role in one grants
  nothing in another. A token for one account at a time keeps every
  request inside one data boundary without naming it.
- **Explicit linking.** Merging identities by matching email is the classic
  account-takeover path; requiring a sign-in through each provider proves
  the person controls both.
- **Short-lived JWTs from long-lived keys.** The exchange keeps the key off
  every request and limits a leaked token to hours. 10 hours matches
  Spacelift and outlives a Terraform apply, which matters because the
  provider exchanges once and never refreshes.
- **A session row behind every JWT.** Spacelift lists and revokes sessions by
  JWT ID, which a purely stateless token cannot honour. One cached lookup per
  request buys immediate revocation; the signature check still rejects forged
  tokens before any database access.
- **`aud` as a single URL string.** Both Spacelift clients find the endpoint in
  it, and infraweave's own clients do the same, so a token alone configures a
  client. MCP access tokens name their resource instead, as RFC 8707 and the
  MCP authorization specification require, so a token minted for `/mcp`
  cannot be replayed on the REST API.
- **API-token keys never published.** Only federation keys appear in the
  JWKS, so a cloud trust policy can never accept an API or run token, even
  if a customer writes a loose audience condition. The worker API answers
  the public `api-token` keys to an authenticated worker session alone, so
  a launcher verifies a run token without a public discovery path that a
  trust policy could name.
- **ES256 inside, RS256 outside.** ES256 keys and signatures are small and
  fast for tokens infraweave alone verifies. RS256 is the algorithm every
  relying party in report 12 accepts; Spacelift's own may be PS512 (capture
  C91), which is selectable if needed.
- **SHA-256 for key secrets, PBKDF2 for the break-glass password.** A
  32-byte random secret cannot be brute-forced, so a slow hash adds cost
  without security. A human password can, so it gets a password hash.
  - **PBKDF2-HMAC-SHA256** is the password hash that FIPS 140-3 approves
    (NIST [SP 800-132](https://csrc.nist.gov/pubs/sp/800/132/final)), and
    Go's `crypto/pbkdf2` runs under `GODEBUG=fips140=only` with a SHA-2 hash,
    a salt of at least 128 bits and a key of at least 112 bits
    ([0013](0013-secrets-at-rest.md#fips-140-3)).
  - **600,000 iterations** is OWASP's figure for PBKDF2-HMAC-SHA256 where
    FIPS 140 compliance is required
    ([Password Storage Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html#pbkdf2)).
    NIST [SP 800-63B-4 section 3.1.1.2](https://pages.nist.gov/800-63-4/sp800-63b.html)
    sets no count; it asks for a cost "as high as practical" and a salt of
    at least 32 bits, which the 16-byte salt exceeds. The login is used only
    when SSO is down, so a slow verification costs nothing that matters.
  - **Rejected: argon2id.** It is memory-hard and the stronger choice
    against GPU cracking, but it is not a FIPS-approved algorithm, so it
    could not run in the FIPS 140-3 mode infraweave supports from the start.
  - **Rejected: bcrypt.** Also not FIPS-approved, and it truncates passwords
    at 72 bytes.
- **A break-glass login per organization, held by the operator.** The
  login exists for the moment an organization's identity providers fail
  and its admins cannot sign in, so it must be held by someone the failure
  does not lock out: the operator, whom the organization calls in that
  moment. One credential per organization means using it for one customer
  reaches no other. Giving it the organization admin role and no account
  role keeps the operator's rule (0007): the operator can repair sign-in
  but reads no account's data.
- **Reference SSO operations need the organization role.** They read and
  change the identity providers every account of the organization signs in
  through, so an account admin of one account must not see or change
  them. `oidcSubjectTemplate` reads no provider but the account's own
  federation subject template, which its account admins set, so they read
  it too.
- **A built-in authorization server, minimal.** MCP clients expect metadata
  discovery and dynamic registration, and the console already holds the
  session a consent page needs. PKCE `S256` only, public clients only,
  short access tokens and rotating refresh tokens are the OAuth 2.1 profile
  the MCP specification asks for, and nothing beyond it is served.
- **Redirects: loopback and the account's allowlist.** Loopback covers
  local MCP clients; a hosted client's host is a decision for the account
  that grants it access, so no host is trusted by default.
- **Rejected: an external authorization server** (Dex, Keycloak). It adds a
  stateful dependency beside PostgreSQL for flows a library and a few
  handlers cover.
- **Rejected: HMAC-signed tokens.** They cannot be published for relying
  parties, and every verifier would hold the signing secret.
- **Rejected: PASETO.** Every client and relying party in the research
  expects JWTs.

Departures from Spacelift, for the plan's deviations register:

| Departure | Why |
|---|---|
| The in-run token's `iss` defaults to the public URL and is configurable | The in-run token's issuer is infraweave's public URL like every other infraweave token, and an operator can change it |
| `ApiKeyInput.admin` is not accepted; a `space-admin` binding on the account's top space grants admin | One source of truth for access; the changelog deprecates the flag and decision 0021 excludes it |
| OIDC API key issuers are fetched over HTTPS only, optionally from an allowlist | A self-hosted server fetching user-supplied URLs is an SSRF path |
| Signing keys rotate automatically every 90 days | Self-hosted Spacelift documents no rotation of its JWT signing key, while its AWS module rotates only the master and in-app encryption keys yearly ([24 section 3.5](../reference/24-self-hosted-reference.md#35-encryption-and-kms)); rotation limits key exposure |
| The federation token file is refreshed during long runs | Spacelift does not document reissue (report 12 section 6.1); a run past one hour otherwise loses cloud access |
| Session lifetimes are configuration, by default Spacelift's 10 hours, and an organization may shorten them | Spacelift's web session ends 10 hours after sign-in and no account setting changes it ([32 section 6.6](../reference/32-spacelift-console-survey.md#66-mfa-and-sessions)); a self-hosted operator applies its own session policy |
| Identity providers, MFA, session lifetime and members belong to the organization, and a member enters one account at a time | Spacelift has no organization level; one agreement covering several business entities needs one sign-in and separate authorization |
| Identities from two providers are linked only by an admin and a sign-in through each | Spacelift links external accounts to one user per provider (report 14 section 6.5); infraweave never merges by email |
| The federation audience defaults to the host plus the account slug, and claims name the account's top space by its slug | One installation hosts many accounts under one issuer; Spacelift's account host plays both roles on SaaS |
| The authorization server trusts loopback and the account's allowlist only, with no built-in client hosts | No client host is trusted without the account's decision |
| The break-glass login belongs to an organization, the operator holds it, and it is an organization admin with no account role | An installation-wide admin would reach every customer, and an organization-held credential would be lost with the admins it exists to replace |
| The SSO operations need the organization admin role, reads included, except `oidcSubjectTemplate`, which the account's admins also read | The identity providers are the organization's, shared by all its accounts; the federation subject template is the account's own setting |
| A Google Cloud integration with `generateCredentialsInWorker` has the stack's private worker exchange its pool's identity for a token of the customer's service account (DV-144); Spacelift's integration has no such mode and always generates the token itself | The worker-assumed path reaches Google Cloud as it reaches AWS and Azure, and the server holds no Google credential for that stack |

## Constraints

- **Formats with parity unverified.** The in-run `sub`'s last segment
  (capture C17), the external ID suffix for tasks, destroy runs and test
  runs (C81), the exact `RoleSessionName` (C83), the federation algorithm
  (C91) and whether `legacy`'s space ID has a ULID suffix (C94) are
  infraweave's rule, implemented as this record states; whether Spacelift
  answers the same is unverified, and each is one constant to change if a
  capture shows otherwise.
- **Issuer reachability.** AWS, GCP and Vault fetch the JWKS from the issuer,
  so the public URL must be reachable from them, or the operator uploads the
  JWKS and sets rotation to manual.
- **Trust policies that name `root`.** A trust policy written for a
  Spacelift subject or `spacePath` that names `root` must name the account's
  slug instead; nothing else in the default subject changes.
- **Identity providers carry trust into accounts.** An account admits the
  identities its organization's providers assert, so whoever configures a
  provider, a break-glass session included, can shape the teams a login
  policy sees. Accounts that need to refuse that trust bind users rather
  than teams; the organization's audit trail records every provider
  change.
- **Open client registration.** Anyone can register an OAuth client, as the
  MCP specification expects; a client gains nothing until a member consents
  for an account, and unused clients are deleted after 30 days.
- **Clock skew.** Verification allows 30 seconds of skew on infraweave's own
  tokens and 60 seconds on identity-provider tokens.
- **Spacelift clients still cannot connect** (decision 0001): matching token
  formats serves code inside runs and customer trust policies, not spacectl.

## Verification

- `internal/authn` unit tests: key secret formats and hashing, for account
  and organization keys; exchange failures all answering the same
  `unauthenticated` problem; an organization token and a break-glass
  session refused on an account route; an account admin without the
  organization role refused on the `SSO` tag, reads included; OIDC API key verification with a test issuer served by chi (wrong
  `iss`, `aud`, expired, `alg: none`, `HS256`, unanchored regex attempts,
  unknown `kid` refetch limit); session channel replacement; account
  switching; revocation through `infraweave_invalidate`.
- `TestUnitOAuthServer`: the metadata document; registration refusing a
  non-loopback `http` redirect; `plain` and missing PKCE refused; a code
  used twice; a spent refresh token revoking the grant; `aud` bound to the
  requested resource; a redirect outside the chosen account's allowlist
  refused at consent.
- `TestUnitMemberLinking`: two identities stay two members until linked;
  a link needs a sign-in through each provider within the hour; the merge
  moves identities, users, bindings and personal keys and revokes the
  second member's sessions; two identities with one email are never merged.
- Golden tests for the federation claims, the scope table, the default
  subject template and audience, every placeholder and each validation
  rule, and for the external ID and session name formats.
- Key rotation tests with a fake clock: `next` published 48 hours before use,
  `retiring` kept until the last token expires.
- Break-glass tests: only the operator API sets or replaces the credential;
  an organization admin's attempt answers `403`; a break-glass session
  reaches the `Organization` and `SSO` tags, no account (so not
  `oidcSubjectTemplate`), and takes no seat.
- Break-glass password tests: a known password verifies against a hash made
  by `infraweave auth hash-password`; a wrong one fails; a hash below 600,000
  iterations, with an unknown prefix or with a short salt is refused; all of
  it also under `GODEBUG=fips140=only`.
- Configuration tests: each `auth.tokens.<kind>.ttl` overrides its default,
  a value that is not positive fails the start, and an organization's
  session limit above the installation's is refused.
- Gherkin acceptance against PostgreSQL in testcontainers:
  `test/acceptance/features/auth/api_keys.feature` (create, exchange, reset,
  disable, expiry, organization keys), `auth/sessions.feature` (list,
  delete, forced revocation, account switching, an empty switcher for a
  member no account admits), `auth/oauth_server.feature` (registration,
  consent in a browser session, redeeming, refreshing, a replayed code or
  refresh token revoking the grant, the redirect allowlist at consent, and
  removal from the account ending the grant), `auth/mcp_oauth.feature` (a Go MCP client
  registers, consents in a browser session, calls `/mcp`, refreshes, and is
  refused with a token for another resource), `auth/oidc_federation.feature` (a
  real run's token verified against the served discovery document and JWKS,
  and accepted by a Vault container's `jwt` auth method with
  `bound_claims` on `spacePath`), `runs/signed.feature` (a launcher
  admitting the server's run token through a rotation, and refusing a
  tampered signature or claim, an unrelated installation's key, another
  account's run token and a token of another kind before any container).
- Gherkin acceptance on `gcpfake` and `identityfake`:
  `test/acceptance/features/cloud/gcp_run_credentials.feature` (a stack's
  dedicated service account and its email, the run's token with the
  integration's scopes, a create again keeping the account, deletion of
  the integration and of the stack deleting the account, Google refusing
  the token, a member without write access, and an installation with no
  project) and `cloud/gcp_worker_credentials.feature` (a run on an AWS-,
  Azure- and Google-hosted pool holding a token its worker generated, a
  provider or a service account that refuses the pool's identity, the
  public pool, a pool that declares no identity, and the server holding
  no Google credential).
- Parity checks against captures C17, C81, C83, C91 and C94 once recorded.

## References

- [01 section 7](../reference/01-spacelift-landscape.md#7-authentication): credentials and token facts clients depend on.
- [05](../reference/05-terraform-provider.md#authentication-flow): how the provider reads `aud` and `sub`.
- [06 section 2.3](../reference/06-spacectl-and-clients.md#23-credentials-and-sessions): spacectl's credentials and refresh.
- [12 section 6](../reference/12-cloud-integrations-and-oidc.md#6-the-oidc-federation-token) and [section 7](../reference/12-cloud-integrations-and-oidc.md#7-per-cloud-oidc-setup): the federation token and its relying parties.
- [14 sections 6 to 8 and 10](../reference/14-spaces-rbac-and-identity.md#6-single-sign-on): single sign-on, SCIM and MFA, API keys and sessions.
- [22 section 7.3](../reference/22-intelligence.md#73-authentication) and [23 section 10.4](../reference/23-flows.md#104-live-oauth-authorization-server-metadata): Spacelift's MCP OAuth.
- [24 section 3.5](../reference/24-self-hosted-reference.md#35-encryption-and-kms): self-hosted signing keys.
- [30](../reference/30-open-questions.md#product-decisions): PD-07 and captures C17, C81, C83, C91, C94.
- [GLOSSARY](../../../GLOSSARY.md): organization, account, member.
- [RFC 7519](https://www.rfc-editor.org/rfc/rfc7519) (JWT), [RFC 7517](https://www.rfc-editor.org/rfc/rfc7517) (JWK), [RFC 8252](https://www.rfc-editor.org/rfc/rfc8252) (loopback login for native clients), [RFC 8414](https://www.rfc-editor.org/rfc/rfc8414) (authorization server metadata), [RFC 7591](https://www.rfc-editor.org/rfc/rfc7591) (dynamic client registration), [RFC 8707](https://www.rfc-editor.org/rfc/rfc8707) (resource indicators), [RFC 9728](https://www.rfc-editor.org/rfc/rfc9728) (protected resource metadata).
- MCP authorization: <https://modelcontextprotocol.io/specification/2025-06-18/basic/authorization>.
