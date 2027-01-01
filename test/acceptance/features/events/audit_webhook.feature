@postgres
Feature: The audit trail's webhook
  An account has one audit webhook. Every entry of its trail is sent there,
  signed, one at a time and in the order they were recorded. An entry the
  endpoint refuses is sent again, under the same delivery ID and before any
  later one, until it arrives or audit.webhook.max_attempts is reached.
  Saving an enabled webhook first sends the endpoint a test delivery.
  ref: decision 0015 § "Audit trail"

  Rule: An admin sets the webhook up

    Background:
      Given two infraweave servers, A and B, on one database
      And the accountAdmin key is exchanged through A for token "h"

    @op:auditTrailSetWebhook @op:auditTrailWebhook @op:auditTrailWebhookSetHeaders @op:auditTrailWebhookDeleteHeaders @op:auditTrailDeleteWebhook @case:success
    Scenario: What an admin changes reaches the webhook, with every secret hashed
      Given a webhook receiver "hook"
      When token "h" sends "POST /api/v1/audit-trail/set-webhook" with '{"enabled":true,"endpoint":"{hook}/trail","secret":"first-signing-secret","customHeaders":{"entries":[{"key":"X-Team","value":"first-header-value"}]}}' through A
      Then it answers 200
      And the answer's customHeaders is '["X-Team"]'
      And the answer's enabled is 'true'
      And the answer's endpoint is '"{hook}/trail"'
      And the answer's includeRuns is 'false'
      And the answer's retryOnFailure is 'false'
      And the answer's secret is '""'
      And the receiver "hook" is eventually told, in this order, of "audit_trail_webhook.set,audit_trail_webhook.set"
      And request 1 of the receiver "hook" is a "POST" to "/trail" signed with "first-signing-secret"
      And request 1 of the receiver "hook" has the header "X-Team" '["first-header-value"]'
      And request 1 of the receiver "hook" has the header "X-Infraweave-Event" '["audit_trail"]'
      When token "h" sends "POST /api/v1/audit-trail/webhook-set-headers" with '{"customHeaders":{"entries":[{"key":"X-Other","value":"second-header-value"}]}}' through B
      Then it answers 200
      And the answer's customHeaders is '["X-Other","X-Team"]'
      When token "h" sends "POST /api/v1/audit-trail/webhook-delete-headers" with '{"customHeaderKeys":["X-Team","X-None"]}' through A
      Then it answers 200
      And the answer's customHeaders is '["X-Other"]'
      When token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through B
      Then the receiver "hook" is eventually told, in this order, of "audit_trail_webhook.set,audit_trail_webhook.set,audit_trail_webhook.set_headers,audit_trail_webhook.delete_headers,space.create"
      And request 5 of the receiver "hook" has the header "X-Other" '["second-header-value"]'
      And request 5 of the receiver "hook" has the header "X-Team" 'null'
      And the body of request 5 of the receiver "hook" has account '"acme"'
      And the body of request 5 of the receiver "hook" has actor '"api::01KACME0000000000000000003"'
      And the body of request 5 of the receiver "hook" has context.mutation '"spaceCreate"'
      And the body of request 5 of the receiver "hook" has data.name '"Team"'
      When token "h" sends "GET /api/v1/audit-trail/webhook" through B
      Then it answers 200
      And the answer's customHeaders is '["X-Other"]'
      And the answer's secret is '""'
      When token "h" sends "POST /api/v1/audit-trail/delete-webhook" with '{}' through A
      Then it answers 200
      And the answer's endpoint is '"{hook}/trail"'
      And the receiver "hook" is eventually told, in this order, of "audit_trail_webhook.set,audit_trail_webhook.set,audit_trail_webhook.set_headers,audit_trail_webhook.delete_headers,space.create,audit_trail_webhook.delete"
      And "GET /api/v1/audit-trail/webhook" through B with token "h" answers a 404 problem "not-found"
      And no answer of the scenario, log line of A or B, audit entry or event holds "first-signing-secret"
      And no answer of the scenario, log line of A or B, audit entry or event holds "first-header-value"
      And no answer of the scenario, log line of A or B, audit entry or event holds "second-header-value"

    @op:auditTrailSetWebhook @case:failure
    Scenario: An endpoint that refuses the test delivery is not saved
      Given a webhook receiver "hook"
      And the receiver "hook" answers 404
      When token "h" sends "POST /api/v1/audit-trail/set-webhook" with '{"enabled":true,"endpoint":"{hook}"}' through A
      Then it answers a 422 problem "webhook-verification-failed"
      And the problem's detail names "404"
      And "GET /api/v1/audit-trail/webhook" through B with token "h" answers a 404 problem "not-found"
      When token "h" sends "POST /api/v1/audit-trail/set-webhook" with '{"enabled":false,"endpoint":"{hook}"}' through A
      Then it answers 200
      And the answer's enabled is 'false'
      And the receiver "hook" got 1 requests

    @op:auditTrailWebhook @op:auditTrailSetWebhook @op:auditTrailDeleteWebhook @op:auditTrailWebhookSetHeaders @op:auditTrailWebhookDeleteHeaders @case:failure
    Scenario: Without a webhook there is nothing to change, and a text that is no URL is refused
      Then "GET /api/v1/audit-trail/webhook" through A with token "h" answers a 404 problem "not-found"
      And "POST /api/v1/audit-trail/delete-webhook" through A with token "h" and '{}' answers a 404 problem "not-found"
      And "POST /api/v1/audit-trail/webhook-set-headers" through A with token "h" and '{"customHeaders":{"entries":[{"key":"X-A","value":"b"}]}}' answers a 404 problem "not-found"
      And "POST /api/v1/audit-trail/webhook-delete-headers" through A with token "h" and '{"customHeaderKeys":["X-A"]}' answers a 404 problem "not-found"
      And "GET /api/v1/audit-trail/webhook/deliveries" through B with token "h" answers a 404 problem "not-found"
      And "GET /api/v1/audit-trail/webhook/delivery-details?key=01KACME0000000000000000009" through A with token "h" answers a 404 problem "not-found"
      And "POST /api/v1/audit-trail/set-webhook" through A with token "h" and '{"enabled":true,"endpoint":"not a url"}' answers a 422 problem "validation-failed"

    @op:auditTrailWebhook @op:auditTrailSetWebhook @op:auditTrailDeleteWebhook @op:auditTrailWebhookSetHeaders @op:auditTrailWebhookDeleteHeaders @op:auditTrailWebhookDeliveries @op:auditTrailWebhookDeliveryDetails @case:denial
    Scenario: Only an account admin reads or changes the webhook
      Given the noRole key is exchanged through A for token "m"
      Then "GET /api/v1/audit-trail/webhook" through A with token "m" answers a 403 problem "forbidden"
      And "POST /api/v1/audit-trail/set-webhook" through B with token "m" and '{"enabled":false,"endpoint":"https://hooks.example.com"}' answers a 403 problem "forbidden"
      And "POST /api/v1/audit-trail/delete-webhook" through A with token "m" and '{}' answers a 403 problem "forbidden"
      And "POST /api/v1/audit-trail/webhook-set-headers" through B with token "m" and '{"customHeaders":{"entries":[]}}' answers a 403 problem "forbidden"
      And "POST /api/v1/audit-trail/webhook-delete-headers" through A with token "m" and '{"customHeaderKeys":[]}' answers a 403 problem "forbidden"
      And "GET /api/v1/audit-trail/webhook/deliveries" through B with token "m" answers a 403 problem "forbidden"
      And "GET /api/v1/audit-trail/webhook/delivery-details?key=01KACME0000000000000000009" through A with token "m" answers a 403 problem "forbidden"

    @op:auditTrailSetWebhook @case:failure
    Scenario: Nothing ships without the capability, and everything that waited ships once it is back
      Given a webhook receiver "hook"
      And token "h" sends "POST /api/v1/audit-trail/set-webhook" with '{"enabled":true,"endpoint":"{hook}"}' through A
      And it answers 200
      And the receiver "hook" is eventually told, in this order, of "audit_trail_webhook.set,audit_trail_webhook.set"
      When both servers restart with the features "audit-trail" switched off
      Then "GET /api/v1/audit-trail/webhook" through A with token "h" answers a 403 problem "feature-disabled"
      When token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      Then the accountAdmin account's audit trail holds "space.create"
      And an audit shipment of the account has eventually ended
      And the receiver "hook" got 2 requests
      When both servers restart with every feature switched on
      Then the receiver "hook" is eventually told, in this order, of "audit_trail_webhook.set,audit_trail_webhook.set,space.create"

  Rule: Entries arrive in the order they were recorded

    @op:auditTrailSetWebhook @case:success
    Scenario: An endpoint that fails three times gets every entry, the first one first
      Given two infraweave servers, A and B, on one database
      And the accountAdmin key is exchanged through A for token "h"
      And a webhook receiver "hook"
      And token "h" sends "POST /api/v1/audit-trail/set-webhook" with '{"enabled":true,"endpoint":"{hook}"}' through A
      And the receiver "hook" is eventually told, in this order, of "audit_trail_webhook.set,audit_trail_webhook.set"
      And the receiver "hook" answers 503 3 times with the Retry-After "1", then answers 200
      When token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      And the answer's id is the space "team"
      And token "h" sends "PUT /api/v1/spaces/{team}" with '{"name":"Team","description":"Ours","inheritEntities":true,"parentSpace":"acme"}' through B
      And token "h" sends "DELETE /api/v1/spaces/{team}" through A
      Then the receiver "hook" is eventually told, in this order, of "audit_trail_webhook.set,audit_trail_webhook.set,space.create,space.update,space.delete"
      And the receiver "hook" got 8 requests

    @op:auditTrailSetWebhook @case:success
    Scenario: An entry whose server is killed before it is answered is sent again under the same ID
      Given two infraweave servers, A and B, on one database, whose jobs are leased for 3 seconds
      And the accountAdmin key is exchanged through A for token "h"
      And a webhook receiver "hook"
      And token "h" sends "POST /api/v1/audit-trail/set-webhook" with '{"enabled":true,"endpoint":"{hook}"}' through A
      And the receiver "hook" is eventually told, in this order, of "audit_trail_webhook.set,audit_trail_webhook.set"
      And the receiver "hook" answers 503 with the Retry-After "1", then holds its answer, then answers 200
      When token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      Then the receiver "hook" eventually got 4 requests
      When the server sending to a webhook is killed
      Then the receiver "hook" eventually got 5 requests
      And the receiver "hook" is eventually told, in this order, of "audit_trail_webhook.set,audit_trail_webhook.set,space.create"

    @op:auditTrailSetWebhook @op:auditTrailWebhookDeliveries @op:auditTrailWebhookDeliveryDetails @case:success @case:failure
    Scenario: An entry that fails at every attempt is given up, and the next one arrives
      Given two infraweave servers, A and B, on one database, with the settings '{"audit":{"webhook":{"max_attempts":2}}}'
      And the accountAdmin key is exchanged through A for token "h"
      And a webhook receiver "hook"
      And token "h" sends "POST /api/v1/audit-trail/set-webhook" with '{"enabled":true,"endpoint":"{hook}"}' through A
      And the receiver "hook" is eventually told, in this order, of "audit_trail_webhook.set,audit_trail_webhook.set"
      And the receiver "hook" answers 503 2 times with the Retry-After "1", then answers 200
      When token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      And the answer's id is the space "team"
      And token "h" sends "DELETE /api/v1/spaces/{team}" through B
      Then the receiver "hook" is eventually told, in this order, of "audit_trail_webhook.set,audit_trail_webhook.set,space.create,space.delete"
      And the receiver "hook" got 5 requests
      And token "h" eventually reads 4 deliveries of the audit webhook, newest first with the statuses "200,503,503,200", through B
      When token "h" sends "GET /api/v1/audit-trail/webhook/delivery-details?key={delivery}" through A
      Then it answers 200
      And the delivery answered has the request header "X-Infraweave-Event" "audit_trail"
      And the account's inbox eventually holds 1 entry titled 'An audit trail entry was not delivered to the audit webhook.'

  @objectstore @vcs
  Rule: Run state changes are sent to a webhook that includes them

    @op:auditTrailSetWebhook @op:searchAuditTrailEntries @case:success
    Scenario: A run's states reach the webhook and not the trail
      Given the release indexes serve the recorded fixtures
      And two infraweave servers, A and B, on one database
      And the accountAdmin key is exchanged through A for token "h"
      And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
      And a certificate signing request for a P-256 key is kept as "csr"
      And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"{top}","certificateSigningRequest":"{csr}"}' through A
      And the answer's id names "pool"
      And a Git repository "infra" with the files:
        | main.tf | terraform {} |
      And the head of "main" of "infra" is kept as "seed"
      And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{top}","workerPool":"{pool}"},"manageState":false}' through A
      And it answers 201
      And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
      And a webhook receiver "hook"
      And token "h" sends "POST /api/v1/audit-trail/set-webhook" with '{"enabled":true,"endpoint":"{hook}","includeRuns":true}' through A
      And it answers 200
      And the answer's includeRuns is 'true'
      And the receiver "hook" is eventually told, in this order, of "audit_trail_webhook.set,audit_trail_webhook.set"
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      Then it answers 200
      And the answer's id names "run"
      And the receiver "hook" is eventually sent the audit trail's "run.state_changed" of the run "run" in the states "QUEUED,READY"
      When token "h" sends "POST /api/v1/audit-trail-entries/search" with '{"predicates":[{"field":"action","constraint":{"stringEquals":["run.state_changed"]}}]}' through B
      Then it answers 200
      And the answer's edges is '[]'
