@postgres
Feature: The audit trail's search
  An account admin searches the account's audit trail: 50 entries a page,
  newest first, filtered by time, action, event type, actor, and the type
  and ID of the affected and the related resource. Every resource is named
  by the ID the API gives it. Entries are kept for audit.retention, which
  auditTrailRetentionDays answers in days.
  ref: decision 0015 § "Audit trail"

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"

  @op:searchAuditTrailEntries @op:searchAuditTrailEntriesSuggestions @case:success
  Scenario: An admin finds who changed a space
    Given token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "team"
    And token "h" sends "PUT /api/v1/spaces/{team}" with '{"name":"Team","description":"Ours","inheritEntities":true,"parentSpace":"acme"}' through B
    And it answers 200
    When token "h" sends "POST /api/v1/audit-trail-entries/search" with '{"predicates":[{"field":"affected_resource_id","constraint":{"stringEquals":["{team}"]}}]}' through B
    Then it answers 200
    And the answer's edges.0.node.action is '"space.update"'
    And the answer's edges.0.node.eventType is '"UPDATE"'
    And the answer's edges.0.node.actor is '{"username":"api::01KACME0000000000000000003"}'
    And the answer's edges.0.node.affectedResource is '{"metadata":{"id":"{team}","kind":"AuditTrailSpaceMetadata","name":"Team"},"resourceId":"{team}","resourceType":"SPACE"}'
    And the answer's edges.1.node.action is '"space.create"'
    And the answer's edges.1.node.eventType is '"CREATE"'
    And the answer's pageInfo.hasNextPage is 'false'
    When token "h" sends "POST /api/v1/audit-trail-entries/search" with '{"predicates":[{"field":"affected_resource_id","constraint":{"stringEquals":["{team}"]}},{"field":"event_type","constraint":{"enumEquals":["CREATE"]}}]}' through A
    Then the answer's edges.0.node.action is '"space.create"'
    When token "h" sends "POST /api/v1/audit-trail-entries/search/suggestions" with '{"fields":["affected_resource_type"]}' through A
    Then it answers 200
    And the answer's filteredCount is '2'

  @op:searchAuditTrailEntries @case:success
  Scenario: The trail is read 50 entries at a time
    Given the accountAdmin account's audit trail holds 120 older entries
    When token "h" sends "POST /api/v1/audit-trail-entries/search" with '{}' through A
    Then the answer holds 50 audit entries, newest first
    When token "h" sends "POST /api/v1/audit-trail-entries/search" with '{"after":"{next}"}' through B
    Then the answer holds 50 audit entries, newest first
    When token "h" sends "POST /api/v1/audit-trail-entries/search" with '{"after":"{next}"}' through A
    Then the answer holds 20 audit entries, newest first
    And the answer's pageInfo.hasNextPage is 'false'

  @op:auditTrailRetentionDays @case:success
  Scenario: An admin reads how long entries are kept
    Then "GET /api/v1/audit-trail/retention-days" through A with token "h" answers '30'

  @op:searchAuditTrailEntries @op:searchAuditTrailEntriesSuggestions @op:auditTrailRetentionDays @case:denial
  Scenario: Only the account's own admins read its trail
    Given the noRole key is exchanged through A for token "m"
    And the otherAccount key is exchanged through A for token "sib"
    And the accountAdmin account's audit trail holds 3 older entries
    Then "POST /api/v1/audit-trail-entries/search" through A with token "m" and '{}' answers a 403 problem "forbidden"
    And "POST /api/v1/audit-trail-entries/search/suggestions" through B with token "m" and '{}' answers a 403 problem "forbidden"
    And "GET /api/v1/audit-trail/retention-days" through A with token "m" answers a 403 problem "forbidden"
    When token "sib" sends "POST /api/v1/audit-trail-entries/search" with '{}' through A
    Then it answers 200
    And the answer's edges is '[]'

  @op:searchAuditTrailEntries @op:searchAuditTrailEntriesSuggestions @case:failure
  Scenario: A cursor or a field the search doesn't know is refused
    Then "POST /api/v1/audit-trail-entries/search" through A with token "h" and '{"after":"nonsense"}' answers a 400 problem "invalid-cursor"
    And "POST /api/v1/audit-trail-entries/search" through A with token "h" and '{"predicates":[{"field":"colour","constraint":{"stringEquals":["red"]}}]}' answers a 422 problem "validation-failed"
    And "POST /api/v1/audit-trail-entries/search/suggestions" through B with token "h" and '{"predicates":[{"field":"colour","constraint":{"stringEquals":["red"]}}]}' answers a 422 problem "validation-failed"

  @op:searchAuditTrailEntries @op:searchAuditTrailEntriesSuggestions @op:auditTrailRetentionDays @case:failure
  Scenario: Without the capability the trail is not served and still fills
    When both servers restart with the features "audit-trail" switched off
    Then "POST /api/v1/audit-trail-entries/search" through A with token "h" and '{}' answers a 403 problem "feature-disabled"
    And "POST /api/v1/audit-trail-entries/search/suggestions" through B with token "h" and '{}' answers a 403 problem "feature-disabled"
    And "GET /api/v1/audit-trail/retention-days" through A with token "h" answers a 403 problem "feature-disabled"
    When token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    Then the accountAdmin account's audit trail holds "space.create"
