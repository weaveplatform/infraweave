@postgres
Feature: The organization's audit trail
  Changes to an organization, its accounts, members and keys are recorded
  in a trail of the organization's own, which its admins list newest first.
  No account's search shows them.
  ref: decision 0015 § "Audit trail"

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone

  @op:organizationAuditTrailEntries @case:success
  Scenario: An organization admin reads what changed, a page at a time
    Given the accountAdmin account's member holds organization-admin
    And the browser sends "PATCH /api/v1/organization" with '{"name":"Acme One"}' through A
    And it answers 200
    And the browser sends "PATCH /api/v1/organization" with '{"name":"Acme Two"}' through B
    And it answers 200
    When the browser sends "GET /api/v1/organization/audit-trail-entries?limit=1" through A
    Then it answers 200
    And the answer's items.0.action is '"organization.update"'
    And the answer's items.0.actorKind is '"user"'
    And the answer's items.0.affectedResource.resourceType is '"ORGANIZATION"'
    And the answer's items.0.body is '"{\"name\": \"Acme Two\"}"'
    When the browser lists the organization's next page of audit entries through B
    Then it answers 200
    And the answer's items.0.body is '"{\"name\": \"Acme One\"}"'
    When token "h" sends "POST /api/v1/audit-trail-entries/search" with '{"predicates":[{"field":"action","constraint":{"stringEquals":["organization.update"]}}]}' through A
    Then the answer's edges is '[]'

  @op:organizationAuditTrailEntries @case:denial
  Scenario: An account admin who is no organization admin is refused
    When the browser sends "GET /api/v1/organization/audit-trail-entries" through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"ORGANIZATION_ADMIN"'

  @op:organizationAuditTrailEntries @case:failure
  Scenario: A cursor of another list is refused, and so is every call without the capability
    Given the accountAdmin account's member holds organization-admin
    When the browser sends "GET /api/v1/organization/audit-trail-entries?cursor=nonsense" through A
    Then it answers a 400 problem "invalid-cursor"
    When both servers restart with the features "audit-trail" switched off
    And the browser sends "GET /api/v1/organization/audit-trail-entries" through B
    Then it answers a 403 problem "feature-disabled"
