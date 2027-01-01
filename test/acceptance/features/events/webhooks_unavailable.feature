@postgres
Feature: Webhooks while PostgreSQL is down
  Every webhook operation answers 503 service-unavailable while PostgreSQL
  is unreachable. The caller's token authenticates from the replica's
  session cache. The server runs on a PostgreSQL of its own, which the
  scenario stops.
  ref: decision 0006

  @op:namedWebhooksIntegrationCreate @op:namedWebhooksIntegration @op:namedWebhooksIntegrationUpdate @op:namedWebhooksIntegrationPatch @op:namedWebhooksIntegrationDelete @op:namedWebhooksIntegrationSetHeaders @op:namedWebhooksIntegrationDeleteHeaders @op:namedWebhooksIntegrationDeliveries @op:namedWebhooksIntegrationDeliveryDetails @op:searchNamedWebhooksIntegrations @op:searchNamedWebhooksIntegrationsSuggestions @case:failure
  Scenario: Webhook operations answer 503 while PostgreSQL is down
    Given a running infraweave server on a PostgreSQL of its own
    When the accountAdmin key is exchanged through A for token "admin"
    Then the viewer through A with token "admin" answers 200
    When its PostgreSQL stops
    Then "POST /api/v1/named-webhooks-integrations" through A with token "admin" and '{"name":"Pager","space":"legacy","endpoint":"https://hooks.example.com","enabled":true,"labels":[]}' answers a 503 problem "service-unavailable"
    And "GET /api/v1/named-webhooks-integrations/pager" through A with token "admin" answers a 503 problem "service-unavailable"
    And "PUT /api/v1/named-webhooks-integrations/pager" through A with token "admin" and '{"name":"Pager","space":"legacy","endpoint":"https://hooks.example.com","enabled":true,"labels":[]}' answers a 503 problem "service-unavailable"
    And "PATCH /api/v1/named-webhooks-integrations/pager" through A with token "admin" and '{"enabled":false}' answers a 503 problem "service-unavailable"
    And "DELETE /api/v1/named-webhooks-integrations/pager" through A with token "admin" answers a 503 problem "service-unavailable"
    And "POST /api/v1/named-webhooks-integrations/pager/set-headers" through A with token "admin" and '{"entries":[]}' answers a 503 problem "service-unavailable"
    And "POST /api/v1/named-webhooks-integrations/pager/delete-headers" through A with token "admin" and '{"headerKeys":[]}' answers a 503 problem "service-unavailable"
    And "POST /api/v1/named-webhooks-integrations/search" through A with token "admin" and '{}' answers a 503 problem "service-unavailable"
    And "POST /api/v1/named-webhooks-integrations/search/suggestions" through A with token "admin" and '{}' answers a 503 problem "service-unavailable"
    And "GET /api/v1/named-webhooks-integrations/pager/deliveries" through A with token "admin" answers a 503 problem "service-unavailable"
    And "GET /api/v1/named-webhooks-integrations/pager/delivery-details?key=01KACME0000000000000000009" through A with token "admin" answers a 503 problem "service-unavailable"

  @op:webhooksIntegrationCreate @op:webhooksIntegration @op:webhooksIntegrationUpdate @op:webhooksIntegrationPatch @op:webhooksIntegrationDelete @op:webhooksIntegrationDeliveries @op:webhooksIntegrationDeliveryDetails @case:failure
  Scenario: The webhooks of a stack answer 503 while PostgreSQL is down
    Given a running infraweave server on a PostgreSQL of its own
    When the accountAdmin key is exchanged through A for token "admin"
    Then the viewer through A with token "admin" answers 200
    When its PostgreSQL stops
    Then "POST /api/v1/stacks/infra/webhooks-integrations" through A with token "admin" and '{"endpoint":"https://hooks.example.com","enabled":true}' answers a 503 problem "service-unavailable"
    And "GET /api/v1/stacks/infra/webhooks-integrations/01KACME0000000000000000009" through A with token "admin" answers a 503 problem "service-unavailable"
    And "PUT /api/v1/stacks/infra/webhooks-integrations/01KACME0000000000000000009" through A with token "admin" and '{"endpoint":"https://hooks.example.com","enabled":true}' answers a 503 problem "service-unavailable"
    And "PATCH /api/v1/stacks/infra/webhooks-integrations/01KACME0000000000000000009" through A with token "admin" and '{"enabled":false}' answers a 503 problem "service-unavailable"
    And "DELETE /api/v1/stacks/infra/webhooks-integrations/01KACME0000000000000000009" through A with token "admin" answers a 503 problem "service-unavailable"
    And "GET /api/v1/stacks/infra/webhooks-integrations/01KACME0000000000000000009/deliveries" through A with token "admin" answers a 503 problem "service-unavailable"
    And "GET /api/v1/stacks/infra/webhooks-integrations/01KACME0000000000000000009/delivery-details?key=01KACME0000000000000000009" through A with token "admin" answers a 503 problem "service-unavailable"

  @op:auditTrailWebhook @op:auditTrailSetWebhook @op:auditTrailDeleteWebhook @op:auditTrailWebhookSetHeaders @op:auditTrailWebhookDeleteHeaders @op:auditTrailWebhookDeliveries @op:auditTrailWebhookDeliveryDetails @case:failure
  Scenario: The audit trail's webhook answers 503 while PostgreSQL is down
    Given a running infraweave server on a PostgreSQL of its own
    When the accountAdmin key is exchanged through A for token "admin"
    Then the viewer through A with token "admin" answers 200
    When its PostgreSQL stops
    Then "GET /api/v1/audit-trail/webhook" through A with token "admin" answers a 503 problem "service-unavailable"
    And "POST /api/v1/audit-trail/set-webhook" through A with token "admin" and '{"enabled":false,"endpoint":"https://hooks.example.com"}' answers a 503 problem "service-unavailable"
    And "POST /api/v1/audit-trail/delete-webhook" through A with token "admin" and '{}' answers a 503 problem "service-unavailable"
    And "POST /api/v1/audit-trail/webhook-set-headers" through A with token "admin" and '{"customHeaders":{"entries":[{"key":"X-A","value":"1"}]}}' answers a 503 problem "service-unavailable"
    And "POST /api/v1/audit-trail/webhook-delete-headers" through A with token "admin" and '{"customHeaderKeys":["X-A"]}' answers a 503 problem "service-unavailable"
    And "GET /api/v1/audit-trail/webhook/deliveries" through A with token "admin" answers a 503 problem "service-unavailable"
    And "GET /api/v1/audit-trail/webhook/delivery-details?key=01KACME0000000000000000009" through A with token "admin" answers a 503 problem "service-unavailable"

  @op:auditTrailDestinations @op:auditTrailDestinationUpdate @op:auditTrailDestinationDelete @op:auditTrailDestinationPause @op:auditTrailDestinationResume @op:auditTrailDestinationTest @case:failure
  Scenario: The audit trail's destinations answer 503 while PostgreSQL is down
    Given a running infraweave server on a PostgreSQL of its own
    When the accountAdmin key is exchanged through A for token "admin"
    Then the viewer through A with token "admin" answers 200
    When its PostgreSQL stops
    Then "GET /api/v1/audit-trail-destinations" through A with token "admin" answers a 503 problem "service-unavailable"
    And "PUT /api/v1/audit-trail-destinations/01KACME0000000000000000009" through A with token "admin" and '{"batchSize":1}' answers a 503 problem "service-unavailable"
    And "DELETE /api/v1/audit-trail-destinations/01KACME0000000000000000009" through A with token "admin" answers a 503 problem "service-unavailable"
    And "POST /api/v1/audit-trail-destinations/01KACME0000000000000000009/pause" through A with token "admin" answers a 503 problem "service-unavailable"
    And "POST /api/v1/audit-trail-destinations/01KACME0000000000000000009/resume" through A with token "admin" answers a 503 problem "service-unavailable"
    And "POST /api/v1/audit-trail-destinations/01KACME0000000000000000009/test" through A with token "admin" answers a 503 problem "service-unavailable"
