@identity @oidc @saml @postgres
Feature: Organization identity providers end to end
  An organization signs its people in through its own identity providers,
  and each of its accounts admits them through its own admission. Two
  application replicas share one database, and the organization holds two
  OIDC providers and a SAML provider, each enabled. The accountAdmin account admits
  through its managed user groups, the otherAccount account through a login
  policy, and a third account, created by an organization admin, through
  neither. One sign-in reaches exactly the accounts whose admission admits
  the member, on either replica, and the third answers not found. A
  person's identities at two providers are two members and two seats until
  an organization admin links them into one member and one seat. A SCIM
  client of the SAML provider provisions the member, who then signs in;
  the groups its identity provider assigns reach the accounts at its next
  sign-in, and its deactivation ends every session of the member in every
  account on both replicas and stops its personal keys working.
  ref: decision 0006 § "Authentication at the organization, authorization per account"
  ref: decision 0007 § "Schemes and login"
  ref: RFC 7644

  Background:
    Given two infraweave servers, A and B, on one database, trusting the scenario's OIDC issuers and SAML identity provider, with an expensive budget of 60
    And the accountAdmin organization has the OIDC provider "okta" at the in-process issuer, enabled with the admin login "root"
    And the accountAdmin organization has the OIDC provider "entra" at the in-process issuer, enabled with the admin login "root"
    And the accountAdmin organization has the SAML provider "adfs" with the NameID format "PERSISTENT", enabled with the admin login "root"
    And the accountAdmin key is exchanged through A for token "h"
    And the otherAccount key is exchanged through B for token "s"
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the accountAdmin account's member holds organization-admin
    And the browser asks through A for a CLI token sealed to a new RSA key, as token "adm"
    And the member "alice" is kept as "alice"
    And token "adm" sends "POST /api/v1/organization/accounts" with '{"slug":"acme-ops","name":"Ops","admin":"{alice}"}' through B
    And it answers 201
    And the answer's id names "ops"
    And token "h" sends "POST /api/v1/managed-user-groups" with '{"groupName":"platform","roleBindings":[{"roleID":"space-reader","spaceID":"legacy"}]}' through A
    And it answers 201
    And token "s" sends "POST /api/v1/policies" with '{"name":"Platform","type":"LOGIN","body":"package infraweave\nallow if { input.session.member; input.session.teams == [\"platform\"] }\nroles[\"legacy\"][\"space-writer\"] if { true }\n"}' through B
    And it answers 201
    And token "s" sends "POST /api/v1/account/update-authorization-scheme" with '{"schema":"LOGIN_POLICIES"}' through A
    And it answers 200

  Scenario: One sign-in reaches exactly the accounts whose admission admits the member, on either replica
    Given the provider "adfs" signs in "nora" next with the claims '{"Teams":["platform"]}'
    When the browser signs in through the provider "adfs" at A
    Then the browser's session is "nora"'s, signed in through "adfs" with the teams "platform"
    And the browser's account switcher through B lists "acme, acme-dev"
    When the browser switches to the accountAdmin account through B
    Then the browser's read of the space "legacy" through A allows exactly the role "space-reader"'s actions
    When the browser switches to the otherAccount account through A
    Then the browser's read of the space "legacy" through B allows exactly the role "space-writer"'s actions
    When the browser sends "POST /api/v1/auth/session/account" with '{"account":"{ops}"}' through B
    Then it answers a 404 problem "not-found"
    Given the provider "okta" signs in "nora-oidc" next with the claims '{"preferred_username":"nora-oidc","groups":["Platform"]}'
    When the browser signs in through the provider "okta" at B
    Then the browser's account switcher through A lists no account
    And switching the browser to the accountAdmin account through B answers a 404 problem "not-found"
    And switching the browser to the otherAccount account through A answers a 404 problem "not-found"
    When the browser sends "POST /api/v1/auth/session/account" with '{"account":"{ops}"}' through A
    Then it answers a 404 problem "not-found"
    When the browser sends "GET /auth/saml/no-such-organization/metadata" through B
    Then it answers 404

  Scenario: Two unlinked identities of one person hold two seats, and once linked they hold one
    Given the accountAdmin organization's live members are counted
    And the usage read through A with token "adm" counts 2 seats in "acme" and 1 in "acme-dev"
    And the provider "okta" signs in "ada-sub" next with the claims '{"preferred_username":"ada","groups":["platform"]}'
    And the browser signs in through the provider "okta" at A
    And the browser switches to the accountAdmin account through B
    And the provider "entra" signs in "ada-ent" next with the claims '{"preferred_username":"ada2","groups":["platform"]}'
    And the browser signs in through the provider "entra" at B
    And the browser switches to the accountAdmin account through A
    Then the member "ada" is active with 1 identity
    And the member "ada2" is active with 1 identity
    And the accountAdmin organization has 2 more live members than counted
    And the usage read through B with token "adm" counts 4 seats in "acme" and 1 in "acme-dev"
    Given the member "ada" is kept as "ada"
    And the member "ada2" is kept as "ada2"
    When token "adm" sends "POST /api/v1/organization/members/{ada}/links" with '{"otherMemberId":"{ada2}"}' through A
    Then it answers 201
    And the answer's link is kept as "lk"
    Given the provider "entra" signs in "ada-ent" next with the claims '{"preferred_username":"ada2","groups":["platform"]}'
    When the browser signs in through the provider "entra" at B for the link "lk"
    Then the sign-in sends the browser back to the link "lk"
    Given the provider "okta" signs in "ada-sub" next with the claims '{"preferred_username":"ada","groups":["platform"]}'
    When the browser signs in through the provider "okta" at A for the link "lk"
    Then the sign-in sends the browser back to the link "lk"
    And the member "ada" is active with 2 identities
    And no member "ada2" exists
    And the accountAdmin organization has 1 more live member than counted
    And the usage read through A with token "adm" counts 3 seats in "acme" and 1 in "acme-dev"
    When the browser switches to the accountAdmin account through B
    And the browser sends "GET /api/v1/viewer" through A
    Then the answer's identity is '{"id":"{ada}","federations":[{"provider":"OIDC","externalID":"ada-sub","externalUsername":"ada"},{"provider":"OIDC","externalID":"ada-ent","externalUsername":"ada2"}]}'
    Given the provider "entra" signs in "ada-ent" next with the claims '{"preferred_username":"ada2","groups":["platform"]}'
    When the browser signs in through the provider "entra" at A
    Then the browser's session is "ada2"'s, signed in through "entra" with the teams "platform"
    And the accountAdmin organization has 1 more live member than counted
    And the usage read through B with token "adm" counts 3 seats in "acme" and 1 in "acme-dev"

  Scenario: SCIM provisioning, group assignment, sign-in and deactivation each change the member's access in every account
    Given token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-1" through A
    And the answer is the SCIM client "c", with its secret
    And the SCIM client "c" is granted token "scim" through B
    And the provider "adfs" signs in "nora" next with the claims '{"Teams":["platform"]}'
    When the browser starts signing in through the provider "adfs" at A
    And the provider sends the browser back to B
    Then the sign-in answers 403 with the code "not-provisioned"
    And no member "nora" exists
    When token "scim" sends "POST /scim/v2/Users" with the body '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"nora","externalId":"e-nora","active":true}' as "application/scim+json" through A
    Then it answers 201 as SCIM
    And the answer's id names "norascim"
    And the member "nora" is pending with 1 identity
    And the member "nora" is kept as "nora"
    Given the provider "adfs" signs in "nora" next with the claims '{"Teams":[]}'
    When the browser signs in through the provider "adfs" at B
    Then the browser's session is "nora"'s, signed in through "adfs" with the teams ""
    And the member "nora" is active with 1 identity
    And the browser's account switcher through A lists no account
    When token "scim" sends "POST /scim/v2/Groups" with the body '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"platform","members":[{"value":"{norascim}"}]}' as "application/scim+json" through B
    Then it answers 201 as SCIM
    And the browser's account switcher through B lists no account
    Given the provider "adfs" signs in "nora" next with the claims '{"Teams":["platform"]}'
    When the browser signs in through the provider "adfs" at A
    Then the browser's account switcher through B lists "acme, acme-dev"
    When the browser switches to the accountAdmin account through A
    And token "h" sends "GET /api/v1/managed-users/{nora}" through B
    Then the answer's scimGroupMemberships is '["platform"]'
    And the answer's latestGroups is '["platform"]'
    When the browser sends "POST /api/v1/personal-api-keys" with '{"name":"laptop"}' through B
    Then it answers 201
    And the answer's key is the key "laptop"
    And the key "laptop" exchanges through A for token "p"
    When the browser switches to the otherAccount account through B
    And the browser asks through A for a CLI token sealed to a new RSA key, as token "cli"
    Then the viewer through B with token "cli" answers 200
    And the viewer through A with token "p" answers 200
    When token "scim" sends "PATCH /scim/v2/Users/{norascim}" with the body '{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"active","value":false}]}' as "application/scim+json" through B
    Then it answers 200 as SCIM
    And the member "nora" is deactivated with 1 identity
    And the browser's session is refused through A within a second
    And the browser's session is refused through B within a second
    And the viewer through A with token "cli" answers 401 within a second
    And the viewer through B with token "p" answers 401 within a second
    And exchanging the key "laptop" answers a 401 problem "unauthenticated"
    When token "h" sends "GET /api/v1/api-keys/{laptop}" through A
    Then the answer's disabledReason is '"DEPROVISIONED"'
    Given the provider "adfs" signs in "nora" next with the claims '{"Teams":["platform"]}'
    When the browser starts signing in through the provider "adfs" at B
    And the provider sends the browser back to A
    Then the sign-in answers 403 with the code "member-deactivated"
    And the viewer through A with token "adm" answers 200
