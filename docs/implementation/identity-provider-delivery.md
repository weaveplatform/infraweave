# Organization identity provider delivery verification

Delivery gate: [#853](https://github.com/weaveplatform/infraweave/issues/853).
Epic: [#838](https://github.com/weaveplatform/infraweave/issues/838), P23 of the
[plan](plan.md#p23-organization-identity-providers-scim-and-mfa). The audit
names every P23 operation's executed scenarios, the routes beside the API, the
integrated sign-in, seat, provisioning and deactivation proof, the certified
FIPS refusals and the captures still pending. Nothing here claims a live
vendor capture.

## Evidence boundary

Every child implementation of the epic is merged: #840, #842 to #852 and #889.
The audit rests on executed sources only, none of them a synthetic fixture:

| Source | Revision | Result |
| --- | --- | --- |
| Delivery pull request's quality gate, [#952](https://github.com/weaveplatform/infraweave/pull/952), [CI 46535130285](https://github.com/weaveplatform/infraweave/actions/runs/46535130285) | `f41cd0a4` | Every job passed, the blocking lint on its second attempt after a GitHub provider download answered 618: eight acceptance partitions with **1,409 scenarios / 33,050 steps**, every step passed, the `identity` partition **232 / 3,842** among them; the same eight partitions, the native suites and the unit tests under certified FIPS; the three unit-test operating systems; parity; and coverage at **95.3%** (64,194 / 67,386) in total with every package at 90% or more |
| Local `auth/identity_delivery.feature` run, two replicas on PostgreSQL | `f41cd0a4`'s tree | **3 scenarios / 162 steps** passed; the features whose steps changed, `organization/limits`, `auth/sso_groups`, `auth/identity_linking` and `auth/saml`, **31 / 590** |

The `identity` partition's report holds `auth/identity_delivery.feature` with
its 3 scenarios and 162 steps, each passed, in the normal and the certified
FIPS executions alike.

| Partition | Scenarios | Steps |
| --- | ---: | ---: |
| `core` | 394 | 6,012 |
| `identity` | 232 | 3,842 |
| `integrations` | 375 | 10,119 |
| `run-credentials` | 51 | 1,540 |
| `runs` | 101 | 3,519 |
| `terraform` | 141 | 4,283 |
| `terraform-plans` | 53 | 1,496 |
| `terraform-vcs` | 62 | 2,239 |
| **Total** | **1,409** | **33,050** |

Each acceptance report counts only scenarios whose every step passed. A
scenario with no steps, a skipped, pending or undefined step, or an empty
selection fails the report and the capability state check alike.

## Operation matrix

Decision 0016's evidence rule: each operation is served and named by passing
`@case:success`, `@case:denial` (a `403`) and `@case:failure` scenarios. Every
feature below runs in the `identity` partition against two `infraweave all`
replicas on one PostgreSQL. A row's three scenarios are named by their
`@op:` tag; the file is under `test/acceptance/features/`.

### SSO

| Operation | Success | Denial | Failure |
| --- | --- | --- | --- |
| `oidcSettings`, `oidcCreate`, `oidcUpdate`, `oidcDelete` | `auth/sso.feature`: *An organization admin replaces the OIDC settings, enables them with a first sign-in, maps the groups claim and unlinks single sign-on*; `oidcSettings` and `oidcUpdate` also *The break-glass admin reads and changes the OIDC settings* | *An account admin without the organization role is refused every single sign-on operation, and a tier without oidc-sso refuses the OIDC settings* | *A second OIDC provider, a bad host, an invalid claim mapping and missing settings are refused, and an organization token is no credential* |
| `oidcSubjectTemplate` | `auth/oidc_subject_template.feature`: *An account admin reads the default and then the template it set on the other replica, and an organization admin in the account reads the same* | *A member who is neither an account admin nor an organization admin cannot read the template* | *A break-glass session, which is in no account, is no credential, and a tier without oidc-federation refuses the read* |
| `samlSettings`, `samlCreate`, `samlUpdate`, `samlDelete` | `auth/saml.feature`: *An organization admin replaces the SAML settings, enables them with a first sign-in, maps the groups attribute and unlinks single sign-on* | *An account admin without the organization role is refused every SAML operation, and a tier without saml-sso refuses the settings and the sign-in* | *A second SAML provider, aggregate, unparseable or plain-http metadata, an unreachable URL, a missing subject mapping and an invalid claim mapping are refused* |
| `scimSettings`, `createOauthClientForSCIM` | `auth/scim.feature`: *An organization admin creates the SCIM client, which is granted tokens, resets it, which ends the old secret and tokens, and deletes it* | *An account admin without the organization role is refused every SCIM operation, and a tier without scim refuses the settings and the SCIM token* | *A second client, a reset or deletion of none, and an organization with no sign-in provider are refused* |

### Account Settings (P23 part)

| Operation | Success | Denial | Failure |
| --- | --- | --- | --- |
| `hasSSO` | `auth/sso.feature`, the two SSO success scenarios above | The SSO denial scenario above | The SSO failure scenario above |
| `enforceMFA`, `accountToggleEnforcingMFA` | `auth/mfa.feature`: *An organization admin registers keys, enforces MFA after a re-authentication, shortens sessions, and sign-ins wait for a key* | *A member without the organization role is refused enforcement and others' keys, the break-glass admin has no keys of its own, and an organization key is no credential* | *Enforcing needs a recent re-authentication and single sign-on, limits are checked, a cloned key and a member's last key are refused, and a ceremony needs the public URL's Origin and JSON* |
| `accountSetOIDCSubjectTemplate` (supporting, #841) | `auth/oidc_subject_template.feature`: *An account admin sets the subject template on one replica and restores the default on the other* | *A key that writes in the top space but does not administer the account cannot set the template* | *A template with an unknown placeholder, a forbidden character or an unclosed brace is refused, naming it* |

### Auth

| Operation | Success | Denial | Failure |
| --- | --- | --- | --- |
| `oauthRedirect`, `oauthToken` | `auth/github_oauth.feature`: *A client signs in with oauthRedirect and oauthToken at* github.com and GitHub Enterprise Server, *and an admin of the GitHub organization holds organization-admin* | *A user outside the GitHub organization is refused … and signs no one in*; *A tier without the organization feature refuses GitHub's sign-in* | `oauthRedirect`: *A disabled provider is not offered, the installation's sole organization is the default, and an unknown one is not found*; `oauthToken`: *A replayed or foreign state, a wrong temporary token, an unknown field and GitHub failing are refused* |
| `oauthUser` | *A client signs in with a GitHub token it holds at* both layouts | The two denials above | *An unknown token, no token and GitHub failing are refused* |

### Sessions and Security Keys, and the untagged operations

| Operation | Success | Denial | Failure |
| --- | --- | --- | --- |
| `securityKeys`, `securityKeyDelete`, `userSecurityKeyDeleteAll` | `auth/mfa.feature`, the MFA success scenario above | The MFA denial scenario above | The MFA failure scenario above |
| `resetOauthClientForSCIM`, `deleteOauthClientForSCIM` | `auth/scim.feature`, the SCIM success scenario above | The SCIM denial scenario above | The SCIM failure scenario above |
| `identityFederationUnlink` | `auth/identity_linking.feature`: *A member unlinks the identities of a kind but the one it signed in through, and the viewer lists those left* | *The break-glass admin holds no identity to unlink* | *A member's last identity, a kind it holds none of and a provider that is no kind are refused* |

### The `Organization` tag

These operations are infraweave's own and outside the parity surface; the
register's `tag:Organization` records them.

| Operation | Success | Denial | Failure |
| --- | --- | --- | --- |
| `organizationIdentityProviders`, `organizationIdentityProviderCreate` | `auth/identity_providers.feature`: *An organization admin creates an OIDC, a SAML and a GitHub OAuth provider, each disabled and its kind's default* | *An account admin without the organization role is refused every identity provider operation*; `organizationIdentityProviderCreate` also *A tier without saml-sso or oidc-sso refuses those kinds, and admits a GitHub OAuth provider* | *Invalid settings, an immutable setting and an unknown provider are refused, naming the field* |
| `organizationIdentityProviderUpdate`, `organizationIdentityProviderDelete`, `organizationIdentityProviderSetDefault` | *A second provider becomes the default, deleting the default promotes the oldest, and deleting a provider ends its sessions on every replica* | The identity provider denial above | The identity provider failure above |
| `organizationMemberLinkCreate` | `auth/identity_linking.feature`: *An organization admin links two members, the person signs in as each on either replica, and they merge into one seat* | *A member without the organization role opens no link, and a link refuses a third identity and another browser* | *A link of an unknown member, one member twice, a deactivated member or one without an identity is refused, as is a second open link, and an expired link proves nothing* |
| `organizationUpdate`, session lifetime fields | `auth/mfa.feature`, the MFA success scenario (shortens sessions) | The MFA denial scenario | The MFA failure scenario (limits are checked) |

Every operation of the matrix is complete. `api/parity-baseline.deploy.json`
accepts none of them as missing: the SSO tag serves 11 of 11 operations, Auth
6 of 6 and Sessions and Security Keys 5 of 5, each divergence recorded as
DV-110, and the untagged P23 operations are served.

### Routes beside the API

| Route | Success | Refusal | Failure |
| --- | --- | --- | --- |
| `/auth/login/{organization}` and `/auth/login/{organization}/{provider}` | `auth/sso.feature`: *A browser signs in through the in-process issuer on one replica and is signed in on both*; *The organization's pages send the browser to its one provider* | *A tier without oidc-sso refuses a sign-in's start* (403); a disabled provider answers 404 in *The provider's admin login holds organization-admin, and an organization admin enables a provider* | *A provider whose token endpoint is down answers a page, and a groups overage means no groups* |
| `/auth/oidc/callback` | The OIDC sign-in scenarios of `auth/sso.feature` and every OIDC sign-in of the other identity features | *A deactivated member is refused and signs no one in* (403 `member-deactivated`); `auth/scim.feature`'s unprovisioned subject (403 `not-provisioned`) | *An ID token with the fault … is refused and signs no one in*; *A callback is consumed once, only by its browser, and only within 10 minutes* |
| `/auth/oidc/backchannel-logout` | `auth/sso.feature`: *Logout answers the provider's end-session URL, and a back-channel logout ends the sessions on every replica once* | A replayed logout token answers 400 in the same scenario | The same replay |
| `/auth/saml/{organization}/metadata` | `auth/saml.feature`: *The service provider's metadata publishes no encryption key, and its signing key is sealed* | Served without a credential by design | `auth/identity_delivery.feature`: an unknown organization's metadata answers 404 |
| `/auth/saml/{organization}/acs` | *A PERSISTENT NameID signs a member in on one replica and its Teams reach the account it enters* | The SAML denial scenario's tier refusal (403) | *A Response with the fault … is refused and signs no one in*, `sha1` among the faults; *An assertion accepted on one replica is refused on the other, and a Response is consumed once, only by its browser* |
| `/auth/github/callback` | `auth/github_oauth.feature`: *A browser signs in through the sign-in pages and the GitHub callback at* both layouts | *A user outside the GitHub organization is refused* (403) | *A replayed or foreign state, a wrong temporary token, an unknown field and GitHub failing are refused* |
| `/auth/link/{id}` | `auth/identity_linking.feature`, the link success scenario | The link denial scenario (403 `not-linked`, `other-browser`) | The link failure scenario (410 `link-ended`) |
| `/auth/mfa/…` | `auth/mfa.feature`, the MFA success scenario and *Under enforcement a member with no key registers one before its sign-in completes, and the break-glass admin is never asked* | The MFA denial scenario | The MFA failure scenario: a cloned key, a missing Origin and a body that is not JSON |
| `/scim/v2` | `auth/scim.feature`: Entra ID's and Okta's request sequences, provisioning and deactivation | A SCIM token works at `/scim/v2` alone, which accepts no other credential (401); a tier without `scim` (403) | SCIM's own errors: 400 `invalidFilter`, `invalidValue`, `invalidSyntax` and `mutability`, 404, 405 at discovery, 409 `uniqueness`, 415; *A SCIM client narrows answers to the attributes it names, and is refused writes to discovery and the removal of a required attribute* |

## Integrated proof

`auth/identity_delivery.feature` (`@identity @oidc @saml @postgres`) runs three
scenarios against two replicas on one database. The organization holds two
OIDC providers at the in-process issuer and a SAML provider at the in-process
`x/samlidp`, each enabled. The accountAdmin account admits through its managed user
group `platform`, bound to `space-reader` on `legacy`; the otherAccount account
runs `LOGIN_POLICIES` with a policy admitting the groups `["platform"]` as
`space-writer`; a third account, created through `organizationAccountCreate`,
has neither.

| Exit criterion | Scenario | What it shows |
| --- | --- | --- |
| One sign-in reaches every account whose admission admits the member, and no other | *One sign-in reaches exactly the accounts whose admission admits the member, on either replica* | A SAML sign-in with `platform` lists the accountAdmin and otherAccount accounts, enters each on the other replica with exactly the role its admission grants, and the third account answers 404. An OIDC sign-in with `Platform`, matching no group exactly, reaches no account |
| Two unlinked identities hold two seats, linked ones one | *Two unlinked identities of one person hold two seats, and once linked they hold one* | Two OIDC identities enter the accountAdmin account as two more live members, and the organization's usage counts two more seats in it; the admin's link and one sign-in through each provider merge them into one member with two identities and one seat, the other member gone, and a later sign-in through either identity keeps one |
| Provisioning, group assignment, sign-in and deactivation change effective access; deactivation ends every session in every account, and personal keys stop | *SCIM provisioning, group assignment, sign-in and deactivation each change the member's access in every account* | Before provisioning the SAML sign-in is refused `not-provisioned`; after it the member signs in with no account; the identity provider's group assignment is seen at the next sign-in, which reaches both accounts; SCIM deactivation ends the browser session on both replicas, the CLI token entered in the otherAccount account and the personal key's token from the accountAdmin account, the key itself answers 401 and is `DEPROVISIONED`, and a further sign-in is refused `member-deactivated` |

## Certified FIPS refusals

The quality gate runs every unit test under `GODEBUG=fips140=only` and every
acceptance partition against the certified-FIPS build.

| Requirement | Evidence |
| --- | --- |
| A JWKS with `x5c` parses | `TestUnitJWKSCertificateMembers` (`internal/access/internal/adapters/oidc`): keys publishing `x5c`, `x5t` and `x5t#S256` verify tokens; the in-process issuer's JWKS always carries `x5c`, so every OIDC sign-in scenario repeats it under certified FIPS |
| SAML SHA-1 is refused | `TestUnitRefusals` refuses a Response signed or digested with SHA-1 and `TestUnitIdentityProvider` refuses metadata offering SHA-1 alone (`internal/access/internal/adapters/saml`); `auth/saml.feature`'s `sha1` fault example refuses the sign-in |
| Security-key ceremonies pass with FIPS-allowed algorithms | `TestUnitRelyingParty` registers and asserts P-256 and RSA-2048 keys, `TestUnitRelyingPartyRefusals` refuses an `RS1` attestation and `TestUnitCheckAttestation` refuses algorithms outside EdDSA, ES256 and RS256 (`internal/access/internal/core/mfa`); `auth/mfa.feature` runs the ceremonies with `virtualwebauthn` |

## `scim2-tester`

Decision 0016 names a `scim2-tester` compliance run as an optional job.
`go | local-machine · scim-protocol-compliance`
(`.github/workflows/scim-protocol-compliance.yml`) runs it on
pull requests that touch the SCIM service provider and on demand; the
quality gate does not need it. Its `scim-protocol-compliance` capability
profile starts two `infraweave all` replicas on PostgreSQL, enables the
accountAdmin organization's OIDC provider, creates its SCIM client, trades the
client's credentials for a bearer token and runs `scim2-tester` 0.6.6
through `scim2-cli` 0.8.0, pinned by hash in
`test/scim-compliance/requirements.txt`, against `/scim/v2`: discovery,
then create, read, replace, `PATCH` and delete of users and groups. The
job uploads the tester's JSON Lines report as
`scim-protocol-compliance-report`.
The [first passing run](https://github.com/weaveplatform/infraweave/actions/runs/46548720526)
ran on the pull request that adds the job.

Five checks failed against the service provider #850 delivered; each is
fixed, with unit tests and, but the rate limit's, a scenario of
`auth/scim.feature`:

| Check | Fix |
| --- | --- |
| Discovery: the `ServiceProviderConfig` did not validate | The library writes an unset `documentationUri` as `""`, which is no URI; the service provider leaves it out |
| `*_endpoint_methods`: a write to a discovery endpoint answered 200 or 404 | `/ServiceProviderConfig`, `/Schemas` and `/ResourceTypes` refuse every method but `GET` with 405 |
| `crud:read:attributes`: `attributes` and `excludedAttributes` were ignored | Every answer's resources are narrowed to the attributes named in the query or a search's body, always keeping `id` and `schemas`; naming both is 400 `invalidSyntax` |
| A refusal of the shared controls, such as the rate limit's 429, was a problem, not a SCIM error | Under `/scim/v2` a control's problem is answered as a SCIM error with its status, detail and headers, `Retry-After` among them |
| `check_remove_required_attribute`: removing `userName` or a group's `displayName` answered `invalidValue` | 400 `mutability`, as RFC 7644 § 3.5.2.2 has it |

Every other check passes but 72, in three deliberate departures that
`test/scim-compliance/departures.json` records with their reasons; the
step fails on a failed check none of them covers. They depart from what
RFC 7643 and RFC 7644 let a service provider leave out, not from observed
Spacelift behavior: no capture of Spacelift's SCIM service provider
exists, so `docs/data/deviations.json` records none of them.

- **Unkept user attributes** (69 checks): a member keeps `userName`,
  `externalId`, `displayName`, `name`'s `formatted`, `givenName` and
  `familyName`, one primary e-mail address as a work address, and
  `active`. The core User schema's other attributes and the enterprise
  extension's are accepted and answered without, as RFC 7644 § 3.3 lets a
  service provider ignore what it does not keep, so infraweave holds no
  personal data it never reads. A `PATCH` path naming the extension's URI
  alone is 400 `invalidPath`.
- **Group members by value** (3 checks): a group keeps each member as its
  user's id and answers it with the user's own display name; the `$ref`,
  `type` and `display` a client sends are not kept.
- **`active` cannot be removed** (1 check): removing `active` is 400
  `invalidValue`, since it decides whether a member signs in; identity
  providers deactivate with `replace` `active` `false`.

`auth/scim.feature` carries Entra ID's and Okta's request sequences, which pass.

## Registers

| Register | State |
| --- | --- |
| `api/parity-baseline.deploy.json` | Accepts no P23 operation as missing |
| `tag:SSO`, `tag:Auth`, `tag:Sessions and Security Keys` | `implemented`: every operation complete |
| `tag:Account Settings` | `partial`: `hasSSO`, `enforceMFA` and `accountToggleEnforcingMFA` complete; other subjects' settings belong to their phases |
| `tag:Organization` | `implemented`, outside the parity surface |
| DV-110 | Links decisions 0006 and 0007; its text names each account's admission under both schemes |

## Capture provenance

No vendor capture was taken. Each of C14, C118, C120, C121, C282 and C283
records in `docs/data/open-questions.json` that its replay is pending and
which scenarios assert infraweave's own behavior instead. None is described
as a live capture or resolved.

## Remaining boundaries

- The console's SSO, SCIM and security-key pages (P24c) and the provider's
  identity resources (P24).
- The epic stays open until the maintainer closes it; child closure and this
  audit do not close it.
