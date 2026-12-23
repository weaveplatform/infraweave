@postgres
Feature: Tiers, organization tiers, grants and billing through the operator API
  Tiers, each organization's tier and grants, and the billing switch are
  data the operator edits under /operator/v1. Every edit bumps the
  entitlement version of each organization it touches and notifies
  infraweave_invalidate, so every replica applies it on a later request
  without a restart. Enterprise, what every organization holds while billing
  is off, cannot be edited, and a tier an organization holds cannot be
  deleted.
  ref: decision 0021

  @case:success
  Scenario: A new tier, given to an organization with billing on, applies on another replica
    Given two infraweave servers, A and B, on one database, with an operator key
    When the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through B for token "h"
    Then "GET /api/v1/viewer" through B with token "h" eventually answers 200
    When token "op" creates the tier "Gold" with the feature "stacks" through A
    And token "op" gives the accountAdmin organization the tier "Gold" through A
    And token "op" turns billing on through A
    Then "GET /api/v1/viewer" through B with token "h" eventually answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "viewer"
    And "GET /api/v1/stacks" through B with token "h" eventually answers 200
    When token "op" grants the accountAdmin organization the feature "viewer" through A
    Then "GET /api/v1/viewer" through B with token "h" eventually answers 200
    And "DELETE /operator/v1/organizations/acme/grants/features/viewer" through B with token "op" answers '{"tier":"Gold","version":3,"features":["stacks"],"limits":{},"grants":{"features":[],"limits":[]}}'
    And "GET /api/v1/viewer" through A with token "h" eventually answers a 403 problem "feature-not-in-tier"

  @case:failure
  Scenario: Enterprise cannot be edited, and a tier in use cannot be deleted
    Given two infraweave servers, A and B, on one database, with an operator key
    When the operator key is exchanged through A for token "op"
    And token "op" creates the tier "Gold" with the feature "stacks" through A
    And token "op" gives the accountAdmin organization the tier "Gold" through B
    Then "DELETE /operator/v1/tiers/Gold" through B with token "op" answers a 409 problem "invalid-state"
    And "PUT /operator/v1/tiers/Enterprise" through A with token "op" and '{"features":[],"limits":{}}' answers a 409 problem "invalid-state"
    And "DELETE /operator/v1/tiers/Enterprise" through B with token "op" answers a 409 problem "invalid-state"
    And "POST /operator/v1/tiers" through A with token "op" and '{"name":"Gold","features":[],"limits":{}}' answers a 409 problem "already-exists"
    When token "op" gives the accountAdmin organization the tier "Free" through A
    Then "DELETE /operator/v1/tiers/Gold" through B with token "op" answers '{"name":"Gold","features":["stacks"],"limits":{},"organizations":0,"editable":true}'

  @case:denial
  Scenario: An account's credential cannot reach the operator API
    Given two infraweave servers, A and B, on one database, with an operator key
    When the accountAdmin key is exchanged through A for token "h"
    Then "GET /operator/v1/tiers" through A with token "h" answers a 401 problem "unauthenticated"
    And "PUT /operator/v1/billing" through B with token "h" and '{"enabled":true}' answers a 401 problem "unauthenticated"
    And "PUT /operator/v1/organizations/acme/tier" through B with token "h" and '{"tier":"Free"}' answers a 401 problem "unauthenticated"

  @case:success
  Scenario: A fresh installation seeds four tiers
    Given two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    Then the installation seeds the tiers "Business, Enterprise, Free, Starter"
    And "GET /operator/v1/tiers/Starter%2B" through A with token "op" answers a 404 problem "not-found"

  @op:sessions @op:sessionDelete @op:sessionDeleteAll @case:denial
  Scenario: Starter refuses session listing and revocation
    Given two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through B for token "h"
    When token "op" gives the accountAdmin organization the tier "Starter" through A
    And token "op" turns billing on through A
    Then "GET /api/v1/sessions" through B with token "h" eventually answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "sessions"
    And the answer's tiers is '["Business","Enterprise"]'
    And "DELETE /api/v1/sessions/absent" through A with token "h" answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "sessions"
    And the answer's tiers is '["Business","Enterprise"]'
    And "DELETE /api/v1/sessions" through B with token "h" answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "sessions"
    And the answer's tiers is '["Business","Enterprise"]'

  @op:sessions @op:sessionDelete @op:sessionDeleteAll @case:success
  Scenario: Business admits session listing and revocation
    Given two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through A for token "h"
    And the accountAdmin key is exchanged through A for token "other"
    When token "op" gives the accountAdmin organization the tier "Business" through A
    And token "op" turns billing on through A
    Then "GET /api/v1/sessions" through B with token "h" eventually answers 200
    When token "other"'s session is deleted through A with token "h"
    Then the viewer through B with token "other" answers 401 within a second
    When every session but token "h"'s is deleted through A
    Then the sessions listed through B with token "h" are its own alone

  @op:modules @case:success
  Scenario: Free serves modules
    Given two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through A for token "h"
    When token "op" gives the accountAdmin organization the tier "Free" through A
    And token "op" turns billing on through A
    Then "GET /api/v1/modules" through B with token "h" eventually answers 200

  @op:terraformProviderVersionCreate @case:denial
  Scenario: Free refuses publishing a provider version before it looks anything up
    Given two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through B for token "h"
    When token "op" gives the accountAdmin organization the tier "Free" through A
    And token "op" turns billing on through A
    Then "POST /api/v1/terraform-provider-versions" through B with token "h" eventually answers a 403 problem "feature-not-in-tier"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"nosuch","input":{"number":"1.0.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"0000000000000000000000000000000000000000000000000000000000000000","signatureFileSHA":"0000000000000000000000000000000000000000000000000000000000000000"}}' through A
    Then it answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "terraform-provider-registry"
    And the answer's tiers is '["Business","Enterprise"]'
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{}' through B
    Then it answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "terraform-provider-registry"
    And the answer's tiers is '["Business","Enterprise"]'
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "primary-signs" is kept as "primary"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"old","asciiArmor":"{primary}"}' through A
    And it answers 201
    And the answer's id is kept as the version "oldKey"
    And token "h" sends "POST /api/v1/gpg-keys/{oldKey}/revoke" through B
    And it answers 200
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.0.0","protocolVersions":["6.0"],"signingKeyId":"0123456789ABCDEF","shaSumsFileSHA":"0000000000000000000000000000000000000000000000000000000000000000","signatureFileSHA":"0000000000000000000000000000000000000000000000000000000000000000","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    Then it answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "terraform-provider-registry"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.0.0","protocolVersions":["6.0"],"signingKeyId":"{oldKey}","shaSumsFileSHA":"0000000000000000000000000000000000000000000000000000000000000000","signatureFileSHA":"0000000000000000000000000000000000000000000000000000000000000000","shaSumsFileSize":1,"signatureFileSize":1}}' through B
    Then it answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "terraform-provider-registry"
    When token "op" gives the accountAdmin organization the tier "Starter" through A
    Then "POST /api/v1/terraform-provider-versions" through B with token "h" eventually answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "terraform-provider-registry"
    And the answer's tiers is '["Business","Enterprise"]'
    When token "op" gives the accountAdmin organization the tier "Business" through A
    Then "POST /api/v1/terraform-provider-versions" through B with token "h" eventually answers a 400 problem "invalid-request"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"nosuch","input":{"number":"1.0.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"0000000000000000000000000000000000000000000000000000000000000000","signatureFileSHA":"0000000000000000000000000000000000000000000000000000000000000000","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    Then it answers a 404 problem "not-found"

  @op:terraformProviderCreate @op:terraformProviders @case:success
  Scenario: Free serves Terraform providers
    Given two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through A for token "h"
    When token "op" gives the accountAdmin organization the tier "Free" through A
    And token "op" turns billing on through A
    Then "GET /api/v1/terraform-providers" through B with token "h" eventually answers 200
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    Then it answers 201
    When token "h" sends "PUT /api/v1/terraform-providers/widgets" with '{"space":"legacy","description":"Widgets"}' through B
    Then it answers 200
    When token "h" sends "DELETE /api/v1/terraform-providers/widgets" through A
    Then it answers 200

  # ref: decision 0014 § "Features"
  @op:registryProviderVersions @case:success
  Scenario: Free serves the provider protocol
    Given two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    When token "op" gives the accountAdmin organization the tier "Free" through A
    And token "op" turns billing on through A
    Then "POST /api/v1/terraform-provider-versions" through B with token "h" eventually answers a 403 problem "feature-not-in-tier"
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with the API key token of the accountAdmin key through B
    Then the protocol answers 200 as "application/json" with the body '{"versions":[]}'

  @op:providers @case:success
  Scenario: A VCS provider list is served on every tier
    Given two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through A for token "h"
    When token "op" gives the accountAdmin organization the tier "Free" through A
    And token "op" turns billing on through A
    Then "GET /api/v1/providers" through B with token "h" eventually answers 200

  @op:gpgKeyCreate @op:gpgKeys @case:success
  Scenario: Free serves the account's GPG keys
    Given two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through A for token "h"
    And the GPG key fixture "primary-signs" is kept as "primary"
    When token "op" gives the accountAdmin organization the tier "Free" through A
    And token "op" turns billing on through A
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{primary}"}' through A
    Then it answers 201
    And "GET /api/v1/gpg-keys" through B with token "h" eventually answers 200

  @op:stackScheduledRunCreate @op:stackScheduledRun @op:stackScheduledRunUpdate @op:stackScheduledRunPatch @op:stackScheduledRunDelete @op:stackScheduledTaskCreate @op:stackScheduledTask @op:stackScheduledTaskUpdate @op:stackScheduledTaskPatch @op:stackScheduledTaskDelete @op:stackScheduledDeleteCreate @op:stackScheduledDelete @op:stackScheduledDeleteUpdate @op:stackScheduledDeletePatch @op:stackScheduledDeleteDelete @case:denial
  Scenario: Starter refuses scheduled runs, tasks and deletes
    Given two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through B for token "h"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    When token "op" gives the accountAdmin organization the tier "Starter" through A
    And token "op" turns billing on through A
    Then "GET /api/v1/stacks/infra/scheduled-run?id=01JBQ6Q4V2ZK5Y3W8N7M6P5R4T" through B with token "h" eventually answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "scheduling"
    And the answer's tiers is '["Business","Enterprise"]'
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"Nightly","cronSchedule":["0 2 * * *"]}' through A
    Then it answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "scheduling"
    When token "h" sends "PUT /api/v1/stacks/infra/scheduled-tasks/01JBQ6Q4V2ZK5Y3W8N7M6P5R4T" with '{"command":"make","cronSchedule":["0 2 * * *"]}' through B
    Then it answers a 403 problem "feature-not-in-tier"
    When token "h" sends "PATCH /api/v1/stacks/infra/scheduled-deletes/01JBQ6Q4V2ZK5Y3W8N7M6P5R4T" with '{"shouldDeleteResources":true}' through A
    Then it answers a 403 problem "feature-not-in-tier"
    When token "h" sends "DELETE /api/v1/stacks/infra/scheduled-runs/01JBQ6Q4V2ZK5Y3W8N7M6P5R4T" through B
    Then it answers a 403 problem "feature-not-in-tier"
    And the problem names the feature "scheduling"
