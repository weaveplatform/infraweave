@identity @oidc @postgres
Feature: MFA with security keys and the organization's session lifetime
  A member registers security keys, WebAuthn credentials of the public
  URL's host, through the ceremonies under /auth/mfa, which the browser
  holding a session or a sign-in awaiting its key begins and finishes with
  the public URL's Origin and JSON. A key's signature counter that does
  not increase is a cloned key's and is refused. An organization admin
  enforces MFA once it has an enabled OIDC or SAML provider, from a
  session re-authenticated through its provider within 10 minutes or as
  the break-glass admin; enabling it ends every other session of the
  organization. Under enforcement each OIDC, SAML or GitHub sign-in waits
  at the security key page until the member asserts with a key, and a
  member with none registers one first; the break-glass admin is never
  asked. A member's last key is kept while MFA is enforced. The
  organization's session lifetime and idle timeout shorten each later
  sign-in's session.
  ref: decision 0006 § "Human login"

  Background:
    Given two infraweave servers, A and B, on one database, trusting the scenario's OIDC issuers, with an expensive budget of 200
    And the accountAdmin organization has the OIDC provider "okta" at the in-process issuer, enabled with the admin login "root"
    And the password "correct horse" hashed by infraweave auth hash-password
    And the operator key is exchanged through A for token "op"
    And token "op" sets the break-glass login of "acme" to "admin" through A
    And the provider "okta" signs in "root" next with the claims '{"preferred_username":"root"}'
    And the browser signs in through the provider "okta" at A

  @op:enforceMFA @op:accountToggleEnforcingMFA @op:securityKeys @op:securityKeyDelete @op:userSecurityKeyDeleteAll @op:organizationUpdate @case:success
  Scenario: An organization admin registers keys, enforces MFA after a re-authentication, shortens sessions, and sign-ins wait for a key
    When the browser sends "GET /api/v1/enforce-mfa" through B
    Then the answer is 'false'
    When the browser registers the P-256 security key "yubi" through A
    And the browser registers the RSA-2048 security key "spare" through B
    And the browser sends "GET /api/v1/security-keys" through A
    Then the answer lists the security keys "yubi,spare"
    And the accountAdmin organization's trail holds 2 "security_key.create" entries
    When the browser asserts with the security key "yubi" through B
    Then the assertion sends the browser to ""
    And the browser's session records a security key assertion
    Given the provider "okta" signs in "root" next with the claims '{"preferred_username":"root"}'
    When the browser starts signing in through the provider "okta" at A with "purpose=reauthenticate"
    And the provider sends the browser back to B
    Then the sign-in sends the browser to "/auth/mfa"
    And the security key page through A asks the browser to assert
    When the browser asserts with the security key "spare" through B
    Then the assertion sends the browser to "/"
    When the browser sends "POST /api/v1/account/toggle-enforcing-mfa" through A
    Then the answer is 'true'
    And the accountAdmin organization's trail holds 1 "organization.mfa_enforce" entry
    When the browser sends "GET /api/v1/enforce-mfa" through B
    Then the answer is 'true'
    When the browser sends "PATCH /api/v1/organization" with '{"sessionMaxAge":7200,"sessionIdleTimeout":600}' through A
    Then the answer's sessionMaxAge is '7200'
    And the answer's sessionIdleTimeout is '600'
    And the answer's mfaEnforced is 'true'
    Given the provider "okta" signs in "root" next with the claims '{"preferred_username":"root"}'
    When the browser starts signing in through the provider "okta" at B with "return_to=%2Fstacks"
    And the provider sends the browser back to A
    Then the sign-in sends the browser to "/auth/mfa"
    And the security key page through B asks the browser to assert
    When the browser asserts with the security key "yubi" through A
    Then the assertion sends the browser to "/stacks"
    And the browser's session records a security key assertion
    And the browser's session lasts 7200 seconds from its sign-in and 600 seconds unused
    When the browser sends "DELETE /api/v1/security-keys/{spare}" through B
    Then the answer's name is '"spare"'
    When the browser sends "PATCH /api/v1/organization" with '{"sessionMaxAge":null}' through A
    Then the answer's sessionMaxAge is 'null'
    And the answer's sessionIdleTimeout is '600'
    When the browser signs in to "acme" as "admin" with the password "correct horse" through B
    And the browser sends "POST /api/v1/account/toggle-enforcing-mfa" through A
    Then the answer is 'false'
    Given the provider "okta" signs in "root" next with the claims '{"preferred_username":"root"}'
    And the browser signs in through the provider "okta" at B
    When the browser sends "DELETE /api/v1/security-keys" through A
    Then the answer lists the security keys "yubi"
    When the browser sends "GET /api/v1/security-keys" through B
    Then the answer lists the security keys ""

  Scenario: Under enforcement a member with no key registers one before its sign-in completes, and the break-glass admin is never asked
    Given the browser signs in to "acme" as "admin" with the password "correct horse" through B
    And the browser sends "POST /api/v1/account/toggle-enforcing-mfa" through A
    And the answer is 'true'
    And the provider "okta" signs in "nora" next with the claims '{"preferred_username":"nora"}'
    When the browser starts signing in through the provider "okta" at A with "return_to=%2Fstacks"
    And the provider sends the browser back to B
    Then the sign-in sends the browser to "/auth/mfa"
    And the security key page through A asks the browser to register
    When the browser begins a security key assertion through B
    Then it answers a 409 problem "invalid-state"
    When the browser registers the P-256 security key "nk" through B
    Then the security key page through A asks the browser to assert
    When the browser asserts with the security key "nk" through A
    Then the assertion sends the browser to "/stacks"
    And the browser's session is "nora"'s, signed in through "okta" with the teams ""
    And the browser's session records a security key assertion
    When the browser sends "GET /api/v1/security-keys" through B
    Then the answer lists the security keys "nk"
    When the browser signs in to "acme" as "admin" with the password "correct horse" through A
    And the browser sends "GET /api/v1/security-keys" through B
    Then the answer lists the security keys "nk", none the caller's

  @op:enforceMFA @op:accountToggleEnforcingMFA @op:securityKeys @op:securityKeyDelete @op:userSecurityKeyDeleteAll @op:organizationUpdate @case:denial
  Scenario: A member without the organization role is refused enforcement and others' keys, the break-glass admin has no keys of its own, and an organization key is no credential
    Given the browser registers the P-256 security key "yubi" through A
    And the provider "okta" signs in "nora" next with the claims '{"preferred_username":"nora"}'
    And the browser signs in through the provider "okta" at B
    When the browser sends "GET /api/v1/enforce-mfa" through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"ORGANIZATION_ADMIN"'
    When the browser sends "POST /api/v1/account/toggle-enforcing-mfa" through B
    Then it answers a 403 problem "forbidden"
    When the browser sends "PATCH /api/v1/organization" with '{"sessionMaxAge":3600}' through A
    Then it answers a 403 problem "forbidden"
    When the browser sends "GET /api/v1/security-keys" through B
    Then the answer lists the security keys ""
    When the browser sends "DELETE /api/v1/security-keys/{yubi}" through A
    Then it answers a 404 problem "not-found"
    When the browser signs in to "acme" as "admin" with the password "correct horse" through B
    And the browser sends "DELETE /api/v1/security-keys" through A
    Then it answers a 403 problem "forbidden"
    When the browser begins a security key registration through B
    Then it answers a 403 problem "forbidden"
    When the browser sends "GET /api/v1/security-keys" through A
    Then the answer lists the security keys "yubi", none the caller's
    When the browser creates the organization key "k" through A
    And the organization key "k" exchanges through B for token "org"
    And token "org" sends "GET /api/v1/security-keys" through A
    Then it answers a 401 problem "unauthenticated"
    When token "org" sends "DELETE /api/v1/security-keys/{yubi}" through B
    Then it answers a 401 problem "unauthenticated"
    When token "org" sends "DELETE /api/v1/security-keys" through A
    Then it answers a 401 problem "unauthenticated"
    When token "org" sends "GET /api/v1/enforce-mfa" through B
    Then it answers a 401 problem "unauthenticated"
    When token "org" sends "POST /api/v1/account/toggle-enforcing-mfa" through A
    Then it answers a 401 problem "unauthenticated"

  @op:enforceMFA @op:accountToggleEnforcingMFA @op:securityKeys @op:securityKeyDelete @op:userSecurityKeyDeleteAll @op:organizationUpdate @case:failure
  Scenario: Enforcing needs a recent re-authentication and single sign-on, limits are checked, a cloned key and a member's last key are refused, and a ceremony needs the public URL's Origin and JSON
    When the browser sends "POST /api/v1/account/toggle-enforcing-mfa" through B
    Then it answers a 403 problem "forbidden"
    And the problem's detail names "re-authentication"
    When the browser sends "PATCH /api/v1/organization" with '{"sessionMaxAge":0}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "sessionMaxAge"
    When the browser sends "PATCH /api/v1/organization" with '{"sessionIdleTimeout":31536000}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "sessionIdleTimeout"
    When the browser sends "PATCH /api/v1/organization" with '{"sessionIdleTimeout":1.5}' through A
    Then it answers a 400 problem "invalid-request"
    When the browser sends "DELETE /api/v1/security-keys/01ARZ3NDEKTSV4RRFFQ69G5FAV" through A
    Then it answers a 404 problem "not-found"
    When the browser begins a security key registration through B without an Origin
    Then it answers a 403 problem "forbidden"
    When the browser begins a security key registration through A with the content type "application/x-www-form-urlencoded"
    Then it answers a 415 problem "unsupported-media-type"
    When the browser registers the P-256 security key "yubi" through A
    And the browser asserts with the security key "yubi" through B
    Then the assertion sends the browser to ""
    When the browser asserts with the security key "yubi" through A without moving its counter
    Then it answers a 403 problem "forbidden"
    And the problem's detail names "counter"
    When the browser signs in to "acme" as "admin" with the password "correct horse" through B
    And the browser sends "POST /api/v1/account/toggle-enforcing-mfa" through A
    Then the answer is 'true'
    Given the provider "okta" signs in "root" next with the claims '{"preferred_username":"root"}'
    When the browser starts signing in through the provider "okta" at A
    And the provider sends the browser back to B
    Then the sign-in sends the browser to "/auth/mfa"
    When the browser asserts with the security key "yubi" through A
    Then the assertion sends the browser to "/"
    When the browser sends "DELETE /api/v1/security-keys/{yubi}" through B
    Then it answers a 422 problem "validation-failed"
    When the browser sends "DELETE /api/v1/security-keys" through A
    Then it answers a 422 problem "validation-failed"
    When the browser signs in to "acme" as "admin" with the password "correct horse" through B
    And the browser sends "DELETE /api/v1/oidc" through A
    And the browser sends "POST /api/v1/account/toggle-enforcing-mfa" through B
    Then the answer is 'false'
    When the browser sends "POST /api/v1/account/toggle-enforcing-mfa" through A
    Then it answers a 422 problem "validation-failed"
