@identity @saml @postgres
Feature: Sign-in through an organization's SAML provider
  A browser signs in to an organization through its enabled SAML provider
  with SAML 2.0 Web Browser SSO, infraweave the service provider. The start
  stores the request, its state the RelayState and its nonce the
  AuthnRequest's ID, bound to the browser by the __Host-infraweave_sso
  cookie, and sends the browser to the identity provider with an
  AuthnRequest signed with RSA-SHA256 under the provider's sealed RSA-2048
  key. The identity provider's form posts its Response to the
  organization's assertion consumer service, which consumes the request
  once, within 10 minutes, only from that browser. infraweave verifies the
  Response with crewjam/saml: it must answer the request from the
  provider's identity provider, be current within a minute's skew, carry
  no SHA-1 signature or digest, and hold an assertion the organization
  has not accepted before on any replica. A Response that answers no
  request is never accepted: it sends the browser to start a sign-in
  through the provider its issuer names. A PERSISTENT NameID is the
  member's subject; under TRANSIENT and EMAIL_ADDRESS the mapped subject
  attribute is, and a sign-in without it is refused. The Teams attribute
  gives the session's groups. Each refusal is a page naming its code and
  creates no session. The service provider's metadata, its entity ID its
  own URL, names its assertion consumer service with HTTP-POST and its
  signing certificate, and no encryption key. Organization admins in person
  configure the default SAML provider through the SSO tag: saving it reads
  the identity provider's metadata once, refusing metadata that names
  several identity providers, the saving admin's enabling sign-in turns
  single sign-on on, a new claim mapping applies at the next sign-in, and
  deleting it unlinks single sign-on, ending its sessions on every replica.
  The identity provider is the scenario's own, in process, whose faults a
  step chooses.
  ref: decision 0006 § "Human login"

  Background:
    Given two infraweave servers, A and B, on one database, trusting the scenario's SAML identity provider

  Scenario: A PERSISTENT NameID signs a member in on one replica and its Teams reach the account it enters
    Given the accountAdmin organization has the SAML provider "adfs" with the NameID format "PERSISTENT", enabled with the admin login "root"
    And the accountAdmin key is exchanged through A for token "h"
    And the member "nora" is invited to the accountAdmin account
    And the provider "adfs" signs in "nora" next with the claims '{"Teams":["ops","dev"]}'
    When the browser starts signing in through the provider "adfs" at A with "return_to=%2Fstacks"
    And the provider sends the browser back to B
    Then the sign-in sends the browser to "/stacks"
    And the browser's session is "nora"'s, signed in through "adfs" with the teams "ops,dev"
    And the member "nora" is active with 1 identity
    And the identity provider asked for PERSISTENT NameIDs in requests signed with RSA-SHA256
    When the browser switches to the accountAdmin account through B
    And the browser sends "GET /api/v1/viewer" through A
    Then the answer's teams is '["ops","dev"]'
    And the answer's identityProvider is '"SAML"'
    When token "h" sends "GET /api/v1/managed-users/{nora}" through B
    Then the answer's latestGroups is '["ops","dev"]'

  Scenario: A TRANSIENT NameID signs in by the mapped subject attribute, and a Response without it is refused
    Given the accountAdmin organization has the SAML provider "adfs" with the NameID format "TRANSIENT", enabled with the admin login "root"
    And the provider "adfs" takes the subject from the claim "uid"
    And the provider "adfs" signs in "transient-1" next with the claims '{"uid":"u-42","Teams":["ops"]}'
    When the browser signs in through the provider "adfs" at A
    And the provider "adfs" signs in "transient-2" next with the claims '{"uid":"u-42","Teams":["dev"]}'
    And the browser signs in through the provider "adfs" at B
    Then the browser's session is "u-42"'s, signed in through "adfs" with the teams "dev"
    And the member "u-42" is active with 1 identity
    And the identity provider asked for TRANSIENT NameIDs in requests signed with RSA-SHA256
    Given the provider "adfs" signs in "transient-3" next with the claims '{"Teams":["ops"]}'
    When the browser starts signing in through the provider "adfs" at A
    And the provider sends the browser back to A
    Then the sign-in answers 401 with the code "unauthenticated"
    And 2 sessions were signed in through "adfs"

  Scenario Outline: A Response with the fault "<fault>" is refused and signs no one in
    Given the accountAdmin organization has the SAML provider "adfs" with the NameID format "PERSISTENT", enabled with the admin login "root"
    And the provider "adfs" signs in "mallory" next with the fault "<fault>"
    When the browser starts signing in through the provider "adfs" at A
    And the provider sends the browser back to B
    Then the sign-in answers 401 with the code "unauthenticated"
    And no session was signed in through "adfs"

    Examples:
      | fault                |
      | sha1                 |
      | wrong-in-response-to |
      | wrong-issuer         |
      | expired              |

  Scenario: An assertion accepted on one replica is refused on the other, and a Response is consumed once, only by its browser
    Given the accountAdmin organization has the SAML provider "adfs" with the NameID format "PERSISTENT", enabled with the admin login "root"
    And the provider "adfs" signs in "nora" next with the claims '{}'
    And the browser signs in through the provider "adfs" at A
    And the provider "adfs" signs in "nora" next with the fault "replayed-assertion"
    When the browser starts signing in through the provider "adfs" at B
    And the provider sends the browser back to B
    Then the sign-in answers 401 with the code "unauthenticated"
    And 1 session was signed in through "adfs"
    Given the provider "adfs" signs in "nora" next with the claims '{}'
    When the browser starts signing in through the provider "adfs" at A
    And another browser posts the Response to A
    Then the sign-in answers 400 with the code "invalid-request"
    When the browser posts the Response to B again
    Then the sign-in sends the browser to "/"
    When the browser posts the Response to A again
    Then the sign-in answers 400 with the code "invalid-request"
    And 2 sessions were signed in through "adfs"

  Scenario: An unsolicited Response starts a sign-in through the provider its issuer names
    Given the accountAdmin organization has the SAML provider "adfs" with the NameID format "PERSISTENT", enabled with the admin login "root"
    When the identity provider posts an unsolicited Response for "nora" to A
    Then the sign-in sends the browser with 303 to "/auth/login/acme/{adfs}"
    And no session was signed in through "adfs"

  Scenario: The service provider's metadata publishes no encryption key, and its signing key is sealed
    Given the accountAdmin organization has the SAML provider "adfs" with the NameID format "PERSISTENT", disabled
    Then the service provider metadata through B names its assertion consumer service and no encryption key
    And the provider "adfs"'s signing key is sealed and no setting holds it
    When the browser starts signing in through the provider "adfs" at A
    Then the sign-in answers 404 with the code "not-found"

  @op:samlSettings @op:samlCreate @op:samlUpdate @op:samlDelete @case:success
  Scenario: An organization admin replaces the SAML settings, enables them with a first sign-in, maps the groups attribute and unlinks single sign-on
    Given the accountAdmin organization has the SAML provider "adfs" with the NameID format "PERSISTENT", enabled with the admin login "root"
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the accountAdmin account's member holds organization-admin
    And the browser asks through A for a CLI token sealed to a new RSA key, as token "adm"
    When token "adm" sends "GET /api/v1/saml/settings" through B
    Then the answer's adminLogin is '"root"'
    And the answer's nameIDFormat is '"PERSISTENT"'
    And the answer's idpMetadataURL is 'null'
    When token "adm" sends "DELETE /api/v1/saml" through A
    Then the answer's adminLogin is '"root"'
    When token "adm" creates the SAML settings "okta" from the identity provider's metadata URL with the NameID format "PERSISTENT" through B
    Then it answers 201
    And the answer's adminLogin is 'null'
    And the answer's idpMetadataURL is '"{saml metadata url}"'
    And the answer's idpMetadata is 'null'
    And the answer's claimMapping is '{"entries":[]}'
    And the provider "okta"'s signing key is sealed and no setting holds it
    When token "adm" sends "GET /api/v1/has-sso" through A
    Then the answer is 'false'
    When the browser starts signing in through the provider "okta" at A
    Then the sign-in answers 404 with the code "not-found"
    Given the provider "okta" signs in "ada" next with the claims '{}'
    When the browser starts signing in through the provider "okta" at B with "purpose=enable"
    And the provider sends the browser back to A
    Then the sign-in sends the browser to "/"
    And the provider "okta" is enabled with the admin login "ada"
    And the accountAdmin organization's trail holds 1 "identity_provider.enable" entry
    When token "adm" sends "GET /api/v1/has-sso" through B
    Then the answer is 'true'
    When token "adm" sends "PUT /api/v1/saml" with '{"claimMapping":{"entries":[{"name":"groups","value":"memberOf"}]}}' through A
    Then the answer's claimMapping is '{"entries":[{"name":"groups","value":"memberOf"}]}'
    Given the provider "okta" signs in "nora" next with the claims '{"memberOf":["ops"],"Teams":["dev"]}'
    When the browser signs in through the provider "okta" at B
    Then the browser's session is "nora"'s, signed in through "okta" with the teams "ops"
    And the member "nora" is active with 1 identity
    When token "adm" sends "DELETE /api/v1/saml" through B
    Then the answer's adminLogin is '"ada"'
    And the browser's session is refused through A within a second
    And no live session is signed in through "okta"
    And the member "nora" is active with 0 identities
    When token "adm" sends "GET /api/v1/has-sso" through A
    Then the answer is 'false'

  @op:samlSettings @op:samlCreate @op:samlUpdate @op:samlDelete @case:denial
  Scenario: An account admin without the organization role is refused every SAML operation, and a tier without saml-sso refuses the settings and the sign-in
    Given the accountAdmin organization has the SAML provider "adfs" with the NameID format "PERSISTENT", enabled with the admin login "root"
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    When the browser sends "GET /api/v1/saml/settings" through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"ORGANIZATION_ADMIN"'
    When the browser sends "POST /api/v1/saml" with '{"metadata":"https://idp.example.com/metadata","dynamic":true}' through B
    Then it answers a 403 problem "forbidden"
    When the browser sends "PUT /api/v1/saml" with '{}' through A
    Then it answers a 403 problem "forbidden"
    When the browser sends "DELETE /api/v1/saml" through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"ORGANIZATION_ADMIN"'
    And the accountAdmin organization's trail holds 0 "identity_provider.delete" entries
    Given the accountAdmin account's member holds organization-admin
    And the operator key is exchanged through A for token "op"
    When token "op" creates the tier "Gold" with the feature "account-settings" through A
    And token "op" gives the accountAdmin organization the tier "Gold" through A
    And token "op" turns billing on through A
    Then the browser's "GET /api/v1/saml/settings" with '' through B eventually answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "saml-sso"
    And starting a sign-in through the provider "adfs" at A eventually answers 403 with the code "feature-not-in-tier"

  @op:samlSettings @op:samlCreate @op:samlUpdate @op:samlDelete @case:failure
  Scenario: A second SAML provider, aggregate, unparseable or plain-http metadata, an unreachable URL, a missing subject mapping and an invalid claim mapping are refused
    Given the accountAdmin organization has the SAML provider "adfs" with the NameID format "PERSISTENT", enabled with the admin login "root"
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the accountAdmin account's member holds organization-admin
    When the browser sends "POST /api/v1/saml" with '{"metadata":"{saml metadata url}","dynamic":true,"nameIDFormat":"PERSISTENT"}' through A
    Then it answers a 409 problem "already-exists"
    When the browser sends "PUT /api/v1/saml" with '{"claimMapping":{"entries":[{"name":"teams","value":"memberOf"}]}}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "claimMapping.entries[0].name"
    When the browser sends "DELETE /api/v1/saml" through A
    Then it answers 200
    When the browser sends "POST /api/v1/saml" with '{"metadata":"http://idp.example.com/metadata","dynamic":true,"nameIDFormat":"PERSISTENT"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "metadata"
    When the browser sends "POST /api/v1/saml" with '{"metadata":"{saml metadata url}","dynamic":true}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "claimMapping"
    When the browser sends "POST /api/v1/saml" with '{"metadata":"<EntityDescriptor","dynamic":false,"nameIDFormat":"PERSISTENT"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "metadata"
    When the browser creates the SAML settings "agg" from the identity provider's aggregate metadata with the NameID format "PERSISTENT" through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "metadata"
    When the browser sends "POST /api/v1/saml" with '{"metadata":"https://127.0.0.1:9/metadata","dynamic":true,"nameIDFormat":"PERSISTENT"}' through B
    Then it answers a 502 problem "upstream-error"
    When the browser sends "POST /api/v1/saml" with '{"metadata":"{saml metadata url}","dynamic":true,"colour":"red"}' through A
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/colour" as "unknown-field"
    When the browser sends "GET /api/v1/saml/settings" through B
    Then it answers a 404 problem "not-found"
    When the browser sends "PUT /api/v1/saml" with '{}' through A
    Then it answers a 404 problem "not-found"
    When the browser sends "DELETE /api/v1/saml" through B
    Then it answers a 404 problem "not-found"
    And the accountAdmin organization's trail holds 0 "identity_provider.create" entries
