@identity @oidc @postgres
Feature: Provisioning members and groups through SCIM
  An identity provider provisions an organization's members and groups
  through SCIM v2 at /scim/v2. Organization admins in person create the
  SCIM client of the organization's sign-in provider through the SSO tag:
  the default SAML provider when it is enabled, otherwise the default OIDC
  provider. Its secret is answered by the create and by a reset alone,
  and kept only as its SHA-256. The client trades its credentials at the
  token endpoint, by the client credentials grant, for an hour's bearer
  token, which works at /scim/v2 alone; /scim/v2 accepts no other
  credential, and answers SCIM's errors. A provisioned user is a pending
  member whose identity is its userName, or its externalId when the
  provider says so; the member's first sign-in makes it active after the
  seats check. A user made inactive or deleted deactivates its member,
  ending its sessions on every replica and disabling its personal keys.
  Once a provider has a SCIM client, a sign-in of a subject it has not
  provisioned is refused and creates no member. Groups are kept with their
  members and answered with the managed users. Entra ID's and Okta's
  requests are read as they send them.
  ref: decision 0006 § "Human login"
  ref: RFC 7643; RFC 7644

  Background:
    Given two infraweave servers, A and B, on one database, trusting the scenario's OIDC issuers
    And the accountAdmin organization has the OIDC provider "okta" at the in-process issuer, enabled with the admin login "root"
    And the accountAdmin key is exchanged through A for token "h"
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone

  @op:scimSettings @op:createOauthClientForSCIM @op:resetOauthClientForSCIM @op:deleteOauthClientForSCIM @case:success
  Scenario: An organization admin creates the SCIM client, which is granted tokens, resets it, which ends the old secret and tokens, and deletes it
    Given the accountAdmin account's member holds organization-admin
    And the browser asks through A for a CLI token sealed to a new RSA key, as token "adm"
    When token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-1" through A
    Then it answers 201
    And the answer is the SCIM client "c", with its secret
    When token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-1" through B
    Then it answers 201
    When token "adm" sends "GET /api/v1/scim-settings" through B
    Then the answer is the SCIM client "c", without its secret
    And the SCIM client "c" is granted token "scim" through A
    And token "scim" is the SCIM client "c"'s, for an hour, to the SCIM base URL
    And the SCIM client "c" is granted token "scim2" through B with the form credentials
    When token "scim" sends "GET /scim/v2/ServiceProviderConfig" through B
    Then it answers 200 as SCIM
    When token "adm" sends "POST /api/v1/scim-settings/reset" under the idempotency key "reset-1" through B
    Then it answers 200
    And the answer is the SCIM client "c2", with its secret
    And the SCIM client "c" asking for a token through A with Basic credentials is refused with "invalid_client"
    And "GET /scim/v2/Users" through B with token "scim" eventually answers 401
    And "GET /scim/v2/Users" through A with token "scim2" eventually answers 401
    And the SCIM client "c2" is granted token "scim3" through A
    When token "scim3" sends "GET /scim/v2/Users" through B
    Then it answers 200 as SCIM
    When token "adm" sends "DELETE /api/v1/scim-settings" through A
    Then the answer is 'true'
    And the SCIM client "c2" asking for a token through B with Basic credentials is refused with "invalid_client"
    And "GET /scim/v2/Users" through A with token "scim3" eventually answers 401
    When token "adm" sends "GET /api/v1/scim-settings" through B
    Then it answers a 404 problem "not-found"

  @op:scimSettings @op:createOauthClientForSCIM @op:resetOauthClientForSCIM @op:deleteOauthClientForSCIM @case:denial
  Scenario: An account admin without the organization role is refused every SCIM operation, and a tier without scim refuses the settings and the SCIM token
    When the browser sends "GET /api/v1/scim-settings" through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"ORGANIZATION_ADMIN"'
    When the browser sends "POST /api/v1/scim-settings" through B
    Then it answers a 403 problem "forbidden"
    When the browser sends "POST /api/v1/scim-settings/reset" through A
    Then it answers a 403 problem "forbidden"
    When the browser sends "DELETE /api/v1/scim-settings" through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"ORGANIZATION_ADMIN"'
    Given the accountAdmin account's member holds organization-admin
    And the browser asks through A for a CLI token sealed to a new RSA key, as token "adm"
    And token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-1" through A
    And the answer is the SCIM client "c", with its secret
    And the SCIM client "c" is granted token "scim" through B
    And the operator key is exchanged through A for token "op"
    When token "op" creates the tier "Gold" with the feature "account-settings" through A
    And token "op" gives the accountAdmin organization the tier "Gold" through A
    And token "op" turns billing on through A
    Then the browser's "GET /api/v1/scim-settings" with '' through B eventually answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "scim"
    When token "scim" sends "GET /scim/v2/Users" through A
    Then it answers a 403 SCIM error

  @op:scimSettings @op:createOauthClientForSCIM @op:resetOauthClientForSCIM @op:deleteOauthClientForSCIM @case:failure
  Scenario: A second client, a reset or deletion of none, and an organization with no sign-in provider are refused
    Given the accountAdmin account's member holds organization-admin
    And the browser asks through A for a CLI token sealed to a new RSA key, as token "adm"
    When token "adm" sends "GET /api/v1/scim-settings" through A
    Then it answers a 404 problem "not-found"
    When token "adm" sends "POST /api/v1/scim-settings/reset" under the idempotency key "reset-1" through B
    Then it answers a 404 problem "not-found"
    When token "adm" sends "DELETE /api/v1/scim-settings" through A
    Then it answers a 404 problem "not-found"
    When token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-1" through B
    Then it answers 201
    And the answer is the SCIM client "c", with its secret
    When token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-2" through A
    Then it answers a 409 problem "already-exists"
    When token "adm" sends "GET /api/v1/scim-settings" through B
    Then the answer is the SCIM client "c", without its secret
    When token "adm" sends "DELETE /api/v1/oidc" through A
    And token "adm" sends "GET /api/v1/scim-settings" through B
    Then it answers a 422 problem "validation-failed"
    When token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-3" through A
    Then it answers a 422 problem "validation-failed"
    When token "adm" sends "POST /api/v1/scim-settings/reset" under the idempotency key "reset-2" through B
    Then it answers a 422 problem "validation-failed"
    When token "adm" sends "DELETE /api/v1/scim-settings" through A
    Then it answers a 422 problem "validation-failed"

  Scenario: Entra ID provisions an invited member and a group, deactivates, reactivates and deletes the user
    Given the member "kim" is invited to the accountAdmin account
    And the accountAdmin account's member holds organization-admin
    And the browser asks through A for a CLI token sealed to a new RSA key, as token "adm"
    And token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-1" through A
    And the answer is the SCIM client "c", with its secret
    And the SCIM client "c" is granted token "scim" through B
    When token "scim" sends "GET /scim/v2/Users?filter=userName%20eq%20%22kim%22" through A
    Then it answers 200 as SCIM
    And the answer's totalResults is '0'
    When token "scim" sends "POST /scim/v2/Users" with the body '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User","urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"],"externalId":"0a21f0f2","userName":"kim","active":"True","emails":[{"primary":true,"type":"work","value":"kim@example.com"}],"meta":{"resourceType":"User"},"name":{"formatted":"Kim Lee","familyName":"Lee","givenName":"Kim"},"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User":{"department":"ops"},"roles":[]}' as "application/scim+json" through B
    Then it answers 201 as SCIM
    And the answer's userName is '"kim"'
    And the answer's active is 'true'
    And the answer's id names "kimscim"
    And the member "kim" is pending with 1 identity
    When token "scim" sends "POST /scim/v2/Users" with the body '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"KIM"}' as "application/scim+json" through A
    Then it answers a 409 SCIM error "uniqueness"
    When token "scim" sends "GET /scim/v2/Users?filter=userName%20eq%20%22kim%22" through A
    Then the answer's totalResults is '1'
    When token "scim" sends "POST /scim/v2/Groups" with the body '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"externalId":"8aa1a0c0","displayName":"Group1","members":[]}' as "application/scim+json" through A
    Then it answers 201 as SCIM
    And the answer's id names "group1"
    When token "scim" sends "PATCH /scim/v2/Groups/{group1}" with the body '{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"Add","path":"members","value":[{"$ref":null,"value":"{kimscim}"}]}]}' as "application/scim+json" through B
    Then it answers 200 as SCIM
    When token "scim" sends "GET /scim/v2/Groups?filter=members%5Bvalue%20eq%20%22{kimscim}%22%5D" through A
    Then the answer's totalResults is '1'
    When token "h" sends "GET /api/v1/managed-users/{kim}" through A
    Then the answer's scimGroupMemberships is '["Group1"]'
    When token "scim" sends "PATCH /scim/v2/Users/{kimscim}" with the body '{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"Replace","path":"emails[type eq \"work\"].value","value":"lee@example.com"},{"op":"Replace","path":"active","value":"False"}]}' as "application/scim+json" through B
    Then it answers 200 as SCIM
    And the answer's active is 'false'
    And the member "kim" is deactivated with 1 identity
    When token "scim" sends "PATCH /scim/v2/Users/{kimscim}" with the body '{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"Replace","value":{"active":"True","displayName":"Kim"}}]}' as "application/scim+json" through A
    Then it answers 200 as SCIM
    And the member "kim" is pending with 1 identity
    When token "scim" sends "DELETE /scim/v2/Users/{kimscim}" through B
    Then it answers 204 as SCIM
    And the member "kim" is deactivated with 1 identity
    When token "scim" sends "GET /scim/v2/Users/{kimscim}" through A
    Then it answers a 404 SCIM error
    When token "scim" sends "DELETE /scim/v2/Groups/{group1}" through A
    Then it answers 204 as SCIM

  Scenario: Okta provisions a user by externalId, replaces it, deactivates it with a path-less PATCH and manages a group's members
    Given the accountAdmin account's member holds organization-admin
    And the browser asks through A for a CLI token sealed to a new RSA key, as token "adm"
    And the identity provider "okta"'s ID is "okta"
    And token "adm" sends "PATCH /api/v1/organization/identity-providers/{okta}" with '{"settings":{"scimSubject":"externalId"}}' through A
    And the answer's settings hold "scimSubject" as '"externalId"'
    And token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-1" through B
    And the answer is the SCIM client "c", with its secret
    And the SCIM client "c" is granted token "scim" through A with the form credentials
    When token "scim" sends "GET /scim/v2/Users?filter=userName%20eq%20%22ola%40okta.local%22&startIndex=1&count=100" through B
    Then the answer's totalResults is '0'
    When token "scim" sends "POST /scim/v2/Users" with the body '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"ola@okta.local","name":{"givenName":"Ola","familyName":"Nordmann"},"emails":[{"primary":true,"value":"ola@okta.local","type":"work"}],"displayName":"Ola Nordmann","locale":"en-US","externalId":"00ujl29u0le5T6Aj10h7","groups":[],"password":"1mz050nq","active":true}' as "application/json" through A
    Then it answers 201 as SCIM
    And the answer's id names "olascim"
    And the member "ola@okta.local" is pending with 1 identity
    When token "scim" sends "PUT /scim/v2/Users/{olascim}" with the body '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"ola@okta.local","displayName":"Ola N","externalId":"00ujl29u0le5T6Aj10h7","active":true}' as "application/scim+json" through B
    Then it answers 200 as SCIM
    And the answer's displayName is '"Ola N"'
    When token "scim" sends "POST /scim/v2/Groups" with the body '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"Test SCIMv2","members":[{"value":"{olascim}","display":"ola@okta.local"}]}' as "application/scim+json" through A
    Then it answers 201 as SCIM
    And the answer's id names "oktagroup"
    When token "scim" sends "PATCH /scim/v2/Groups/{oktagroup}" with the body '{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"remove","path":"members[value eq \"{olascim}\"]"}]}' as "application/scim+json" through B
    Then it answers 200 as SCIM
    And the answer's members is '[]'
    When token "scim" sends "PATCH /scim/v2/Users/{olascim}" with the body '{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","value":{"active":false}}]}' as "application/scim+json" through A
    Then it answers 200 as SCIM
    And the member "ola@okta.local" is deactivated with 1 identity
    Given the provider "okta" signs in "00ujl29u0le5T6Aj10h7" next with the claims '{"preferred_username":"ola@okta.local"}'
    When the browser starts signing in through the provider "okta" at B
    And the provider sends the browser back to A
    Then the sign-in answers 403 with the code "member-deactivated"

  Scenario: A SCIM client narrows answers to the attributes it names, and is refused writes to discovery and the removal of a required attribute
    Given the accountAdmin account's member holds organization-admin
    And the browser asks through A for a CLI token sealed to a new RSA key, as token "adm"
    And token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-1" through A
    And the answer is the SCIM client "c", with its secret
    And the SCIM client "c" is granted token "scim" through B
    When token "scim" sends "POST /scim/v2/Users" with the body '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"ida","displayName":"Ida","name":{"givenName":"Ida","familyName":"Berg"}}' as "application/scim+json" through A
    Then it answers 201 as SCIM
    And the answer's id names "idascim"
    When token "scim" sends "GET /scim/v2/Users/{idascim}?attributes=name.givenName" through B
    Then it answers 200 as SCIM
    And the answer's name is '{"givenName":"Ida"}'
    And the answer leaves out "displayName"
    When token "scim" sends "GET /scim/v2/Users?filter=userName%20eq%20%22ida%22&excludedAttributes=name" through A
    Then it answers 200 as SCIM
    And the answer's totalResults is '1'
    And the answer leaves out "Berg"
    When token "scim" sends "POST /scim/v2/.search" with the body '{"schemas":["urn:ietf:params:scim:api:messages:2.0:SearchRequest"],"filter":"userName eq \"ida\"","attributes":["userName"]}' as "application/scim+json" through B
    Then it answers 200 as SCIM
    And the answer leaves out "Berg"
    When token "scim" sends "GET /scim/v2/Users?attributes=userName&excludedAttributes=name" through A
    Then it answers a 400 SCIM error "invalidSyntax"
    When token "scim" sends "PATCH /scim/v2/Users/{idascim}" with the body '{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"remove","path":"userName"}]}' as "application/scim+json" through B
    Then it answers a 400 SCIM error "mutability"
    When token "scim" sends "POST /scim/v2/ServiceProviderConfig" with the body '{}' as "application/scim+json" through A
    Then it answers a 405 SCIM error
    When token "scim" sends "GET /scim/v2/ServiceProviderConfig" through B
    Then it answers 200 as SCIM
    And the answer leaves out "documentationUri"

  Scenario: A provisioned member signs in, and deactivating it ends its sessions on every replica and disables its personal keys
    Given the accountAdmin account's member holds organization-admin
    And the browser asks through A for a CLI token sealed to a new RSA key, as token "adm"
    And the member "nora" is invited to the accountAdmin account
    And token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-1" through A
    And the answer is the SCIM client "c", with its secret
    And the SCIM client "c" is granted token "scim" through B
    When token "scim" sends "POST /scim/v2/Users" with the body '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"nora","externalId":"e-nora","active":true}' as "application/scim+json" through A
    Then it answers 201 as SCIM
    And the answer's id names "norascim"
    And the member "nora" is pending with 1 identity
    Given the provider "okta" signs in "nora" next with the claims '{"preferred_username":"nora"}'
    When the browser signs in through the provider "okta" at B
    Then the browser's session is "nora"'s, signed in through "okta" with the teams ""
    And the member "nora" is active with 1 identity
    When token "h" sends "GET /api/v1/managed-users/{nora}" through A
    Then the answer's scimGroupMemberships is '[]'
    When the browser switches to the accountAdmin account through A
    And the browser sends "POST /api/v1/personal-api-keys" with '{"name":"laptop"}' through B
    Then it answers 201
    And the answer's key is the key "laptop"
    And the key "laptop" exchanges through A for token "p"
    When token "scim" sends "PATCH /scim/v2/Users/{norascim}" with the body '{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"active","value":false}]}' as "application/scim+json" through B
    Then it answers 200 as SCIM
    And the browser's session is refused through A within a second
    And "GET /api/v1/viewer" through B with token "p" eventually answers 401
    And exchanging the key "laptop" answers a 401 problem "unauthenticated"
    When token "h" sends "GET /api/v1/api-keys/{laptop}" through A
    Then the answer's disabledReason is '"DEPROVISIONED"'
    When token "scim" sends "PATCH /scim/v2/Users/{norascim}" with the body '{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"replace","path":"active","value":true}]}' as "application/scim+json" through A
    Then the member "nora" is active with 1 identity

  Scenario: A subject the SCIM client has not provisioned is refused, and signs in once the client is deleted
    Given the accountAdmin account's member holds organization-admin
    And the browser asks through A for a CLI token sealed to a new RSA key, as token "adm"
    And token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-1" through A
    And the answer is the SCIM client "c", with its secret
    And the provider "okta" signs in "zed" next with the claims '{"preferred_username":"zed"}'
    When the browser starts signing in through the provider "okta" at A
    And the provider sends the browser back to B
    Then the sign-in answers 403 with the code "not-provisioned"
    And no member "zed" exists
    When token "adm" sends "DELETE /api/v1/scim-settings" through B
    And the provider "okta" signs in "zed" next with the claims '{"preferred_username":"zed"}'
    And the browser signs in through the provider "okta" at A
    Then the browser's session is "zed"'s, signed in through "okta" with the teams ""
    And the member "zed" is active with 1 identity

  Scenario: A SCIM token works at /scim/v2 alone, which accepts no other credential and answers SCIM's errors
    Given the accountAdmin account's member holds organization-admin
    And the browser asks through A for a CLI token sealed to a new RSA key, as token "adm"
    And token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-1" through A
    And the answer is the SCIM client "c", with its secret
    And the SCIM client "c" is granted token "scim" through B
    And the SCIM client "c" asking for a token through A with both credentials is refused with "invalid_request"
    When token "scim" sends "GET /api/v1/viewer" through A
    Then it answers a 401 problem "unauthenticated"
    When token "h" sends "GET /scim/v2/Users" through B
    Then it answers a 401 SCIM error
    When token "adm" sends "GET /scim/v2/Users" through A
    Then it answers a 401 SCIM error
    When the browser sends "GET /scim/v2/Users" through B
    Then it answers a 401 SCIM error
    When token "scim" sends "POST /scim/v2/Users" with the body '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"text"}' as "text/plain" through A
    Then it answers a 415 SCIM error
    When token "scim" sends "GET /scim/v2/Users?filter=title%20eq%20%22x%22" through B
    Then it answers a 400 SCIM error "invalidFilter"
    When token "scim" sends "GET /scim/v2/Users?filter=userName%20sw%20%22x%22" through A
    Then it answers a 400 SCIM error "invalidFilter"
    When token "scim" sends "POST /scim/v2/Users" with the body '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"displayName":"no userName"}' as "application/scim+json" through B
    Then it answers a 400 SCIM error "invalidValue"
    When token "scim" sends "GET /scim/v2/Users/01M8PFXZ5MSXCF3X9S85A12M1J" through A
    Then it answers a 404 SCIM error
    When token "scim" sends "GET /scim/v2/Schemas" through B
    Then it answers 200 as SCIM
    When token "scim" sends "GET /scim/v2/ResourceTypes" through A
    Then it answers 200 as SCIM
    When token "scim" sends "POST /scim/v2/.search" with the body '{"schemas":["urn:ietf:params:scim:api:messages:2.0:SearchRequest"],"startIndex":1,"count":10}' as "application/scim+json" through B
    Then it answers 200 as SCIM
    And the answer's totalResults is '0'
