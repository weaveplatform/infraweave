@postgres
Feature: The audit trail's OpenTelemetry destinations
  An account sends its audit trail to any number of OpenTelemetry collectors,
  as log records over HTTP. A destination gets the entries in the order they
  were recorded, in batches of up to its size. A collector that keeps refusing
  them pauses its destination, which goes on where it was once it is resumed.
  One an admin paused goes on with the next entry.
  ref: decision 0015 § "Destinations"

  Rule: An admin sets destinations up

    Background:
      Given two infraweave servers, A and B, on one database
      And the accountAdmin key is exchanged through A for token "h"
      And a webhook receiver "hook"

    @op:auditTrailDestinationCreate @op:auditTrailDestinations @op:auditTrailDestinationUpdate @op:auditTrailDestinationPatch @op:auditTrailDestinationDelete @case:success
    Scenario: A destination gets every entry from its own creation on
      When token "h" sends "POST /api/v1/audit-trail-destinations" with '{"endpoint":"{hook}/v1/logs","headers":{"entries":[{"key":"X-Api-Key","value":"first-header-value"}]}}' through A
      Then it answers 201
      And the answer's id names "logs"
      And the answer's batchSize is '100'
      And the answer's endpoint is '"{hook}/v1/logs"'
      And the answer's headerNames is '["x-api-key"]'
      And the answer's protocol is '"OTLP_HTTP"'
      And the answer's state is '"ACTIVE"'
      And the receiver "hook" has eventually collected the batches "test;audit_trail_destination.create"
      When token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      Then the receiver "hook" has eventually collected the batches "test;audit_trail_destination.create;Team"
      And request 3 of the receiver "hook" has the header "X-Api-Key" '["first-header-value"]'
      And the last record the receiver "hook" collected has account "acme"
      And the last record the receiver "hook" collected has action "space.create"
      And the last record the receiver "hook" collected has actor "api::01KACME0000000000000000003"
      And the last record the receiver "hook" collected has context.mutation "spaceCreate"
      When token "h" sends "PUT /api/v1/audit-trail-destinations/{logs}" with '{"batchSize":7,"setHeaders":{"entries":[{"key":"X-Team","value":"second-header-value"}]}}' through B
      Then it answers 200
      And the answer's batchSize is '7'
      And the answer's headerNames is '["x-api-key","x-team"]'
      And the receiver "hook" has eventually collected the batches "test;audit_trail_destination.create;Team;test;audit_trail_destination.update"
      When token "h" sends "PATCH /api/v1/audit-trail-destinations/{logs}" with '{"removeHeaderNames":["X-API-KEY"],"batchSize":null}' through A
      Then it answers 200
      And the answer's headerNames is '["x-team"]'
      When token "h" sends "DELETE /api/v1/audit-trail-destinations/{logs}" through B
      Then it answers 200
      When token "h" sends "GET /api/v1/audit-trail-destinations" through A
      Then it answers 200
      And the answer is '[]'
      And no answer of the scenario, log line of A or B, audit entry or event holds "first-header-value"
      And no answer of the scenario, log line of A or B, audit entry or event holds "second-header-value"

    @op:auditTrailDestinationUpdate @op:auditTrailDestinationPatch @op:auditTrailDestinationDelete @case:failure
    Scenario: A change of a version the destination has moved past is refused
      Given token "h" sends "POST /api/v1/audit-trail-destinations" with '{"endpoint":"{hook}"}' through A
      And the answer's id names "logs"
      And token "h" sends "PATCH /api/v1/audit-trail-destinations/{logs}" with '{"batchSize":5}' through B
      And the answer's ETag is kept as "first"
      When token "h" sends "PUT /api/v1/audit-trail-destinations/{logs}" with '{"batchSize":6}' if matching the ETag "first" through A
      Then it answers 200
      When token "h" sends "PUT /api/v1/audit-trail-destinations/{logs}" with '{"batchSize":7}' if matching the ETag "first" through B
      Then it answers a 412 problem "precondition-failed"
      When token "h" sends "PATCH /api/v1/audit-trail-destinations/{logs}" with '{"batchSize":7}' if matching the ETag "first" through A
      Then it answers a 412 problem "precondition-failed"
      When token "h" sends "DELETE /api/v1/audit-trail-destinations/{logs}" if matching the ETag "first" through B
      Then it answers a 412 problem "precondition-failed"
      When token "h" sends "GET /api/v1/audit-trail-destinations" through A
      Then the answer's 0.batchSize is '6'

    @op:auditTrailDestinationUpdate @case:failure
    Scenario: A header reaches no other server than the one it was given for
      Given token "h" sends "POST /api/v1/audit-trail-destinations" with '{"endpoint":"{hook}/v1/logs","headers":{"entries":[{"key":"X-Api-Key","value":"first-header-value"}]}}' through A
      And it answers 201
      And the answer's id names "logs"
      And a webhook receiver "other"
      When token "h" sends "PUT /api/v1/audit-trail-destinations/{logs}" with '{"endpoint":"{other}/v1/logs"}' through B
      Then it answers a 422 problem "validation-failed"
      And the receiver "other" got 0 requests
      When token "h" sends "PUT /api/v1/audit-trail-destinations/{logs}" with '{"endpoint":"{other}/v1/logs","setHeaders":{"entries":[{"key":"x-api-key","value":"third-header-value"}]}}' through B
      Then it answers 200
      And request 1 of the receiver "other" has the header "X-Api-Key" '["third-header-value"]'
      When the receiver "other" answers 404
      And token "h" sends "PUT /api/v1/audit-trail-destinations/{logs}" with '{"endpoint":"{other}/elsewhere"}' through A
      Then it answers a 422 problem "webhook-verification-failed"
      When token "h" sends "GET /api/v1/audit-trail-destinations" through B
      Then the answer's 0.endpoint is '"{other}/v1/logs"'

    @op:auditTrailDestinationCreate @op:auditTrailDestinations @case:failure
    Scenario: A collector that refuses the test event, or that no request may reach, is not saved
      Given the receiver "hook" refuses what it is sent with 401 and "the key is unknown"
      When token "h" sends "POST /api/v1/audit-trail-destinations" with '{"endpoint":"{hook}"}' through A
      Then it answers a 422 problem "webhook-verification-failed"
      And the problem's detail names "HTTP 401: the key is unknown"
      Given a webhook receiver "inside" on the loopback address
      When token "h" sends "POST /api/v1/audit-trail-destinations" with '{"endpoint":"{inside}"}' through B
      Then it answers a 422 problem "webhook-verification-failed"
      And the problem's detail names "blocked"
      And the receiver "inside" got 0 requests
      And "POST /api/v1/audit-trail-destinations" through A with token "h" and '{"endpoint":"not a url"}' answers a 422 problem "validation-failed"
      And "POST /api/v1/audit-trail-destinations" through A with token "h" and '{"endpoint":"https://otel.example.com","batchSize":1001}' answers a 400 problem "invalid-request"
      And "POST /api/v1/audit-trail-destinations" through A with token "h" and '{"endpoint":"https://otel.example.com","headers":{"entries":[{"key":"Content-Type","value":"b"}]}}' answers a 422 problem "validation-failed"
      When token "h" sends "GET /api/v1/audit-trail-destinations" through B
      Then it answers 200
      And the answer is '[]'

    @op:auditTrailDestinationUpdate @op:auditTrailDestinationPatch @op:auditTrailDestinationDelete @op:auditTrailDestinationPause @op:auditTrailDestinationResume @op:auditTrailDestinationTest @case:failure
    Scenario: A destination the account does not have is not found
      Then "PUT /api/v1/audit-trail-destinations/01KACME0000000000000000009" through A with token "h" and '{"batchSize":1}' answers a 404 problem "not-found"
      And "PATCH /api/v1/audit-trail-destinations/01KACME0000000000000000009" through B with token "h" and '{"batchSize":1}' answers a 404 problem "not-found"
      And "DELETE /api/v1/audit-trail-destinations/nowhere" through B with token "h" answers a 404 problem "not-found"
      And "POST /api/v1/audit-trail-destinations/01KACME0000000000000000009/pause" through A with token "h" answers a 404 problem "not-found"
      And "POST /api/v1/audit-trail-destinations/01KACME0000000000000000009/resume" through B with token "h" answers a 404 problem "not-found"
      And "POST /api/v1/audit-trail-destinations/01KACME0000000000000000009/test" through A with token "h" answers a 404 problem "not-found"

    @op:auditTrailDestinations @op:auditTrailDestinationCreate @op:auditTrailDestinationUpdate @op:auditTrailDestinationPatch @op:auditTrailDestinationDelete @op:auditTrailDestinationPause @op:auditTrailDestinationResume @op:auditTrailDestinationTest @case:denial
    Scenario: Only an account admin reads or changes destinations
      Given the noRole key is exchanged through A for token "m"
      Then "GET /api/v1/audit-trail-destinations" through A with token "m" answers a 403 problem "forbidden"
      And "POST /api/v1/audit-trail-destinations" through B with token "m" and '{"endpoint":"https://otel.example.com"}' answers a 403 problem "forbidden"
      And "PUT /api/v1/audit-trail-destinations/01KACME0000000000000000009" through A with token "m" and '{"batchSize":1}' answers a 403 problem "forbidden"
      And "PATCH /api/v1/audit-trail-destinations/01KACME0000000000000000009" through B with token "m" and '{"batchSize":1}' answers a 403 problem "forbidden"
      And "DELETE /api/v1/audit-trail-destinations/01KACME0000000000000000009" through B with token "m" answers a 403 problem "forbidden"
      And "POST /api/v1/audit-trail-destinations/01KACME0000000000000000009/pause" through A with token "m" answers a 403 problem "forbidden"
      And "POST /api/v1/audit-trail-destinations/01KACME0000000000000000009/resume" through B with token "m" answers a 403 problem "forbidden"
      And "POST /api/v1/audit-trail-destinations/01KACME0000000000000000009/test" through A with token "m" answers a 403 problem "forbidden"

    @op:auditTrailDestinationPause @op:auditTrailDestinationResume @op:auditTrailDestinationTest @case:success
    Scenario: A destination an admin paused never gets what it missed
      Given token "h" sends "POST /api/v1/audit-trail-destinations" with '{"endpoint":"{hook}"}' through A
      And it answers 201
      And the answer's id names "logs"
      And the receiver "hook" has eventually collected the batches "test;audit_trail_destination.create"
      When token "h" sends "POST /api/v1/audit-trail-destinations/{logs}/pause" through B
      Then it answers 200
      And the answer's state is '"PAUSED"'
      And the answer's pauseReason is '"REQUESTED"'
      And the answer leaves out "pauseError"
      When token "h" sends "POST /api/v1/audit-trail-destinations/{logs}/pause" through A
      Then it answers 200
      And the accountAdmin account's audit trail holds 1 "audit_trail_destination.pause"
      When token "h" sends "POST /api/v1/spaces" with '{"name":"Missed","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      And the receiver "hook" refuses what it is sent with 401 and "the key is unknown"
      And token "h" sends "POST /api/v1/audit-trail-destinations/{logs}/test" through B
      Then it answers 200
      And the answer's error.httpStatus is '401'
      And the answer's error.message is '"the key is unknown"'
      When the receiver "hook" answers 200
      And token "h" sends "POST /api/v1/audit-trail-destinations/{logs}/test" through A
      Then it answers 200
      And the answer leaves out "error"
      When token "h" sends "GET /api/v1/audit-trail-destinations" through B
      Then the answer's 0.state is '"PAUSED"'
      When token "h" sends "POST /api/v1/audit-trail-destinations/{logs}/resume" through B
      Then it answers 200
      And the answer's state is '"ACTIVE"'
      And the answer leaves out "pauseReason"
      And the receiver "hook" has eventually collected the batches "test;audit_trail_destination.create;test;test;audit_trail_destination.resume"
      When token "h" sends "POST /api/v1/spaces" with '{"name":"Later","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      Then the receiver "hook" has eventually collected the batches "test;audit_trail_destination.create;test;test;audit_trail_destination.resume;Later"

  Rule: Entries arrive in order, in batches

    @op:auditTrailDestinationCreate @case:success
    Scenario: What waited arrives in batches of the destination's size
      Given two infraweave servers, A and B, on one database
      And the accountAdmin key is exchanged through A for token "h"
      And a webhook receiver "hook"
      And token "h" sends "POST /api/v1/audit-trail-destinations" with '{"endpoint":"{hook}","batchSize":3}' through A
      And it answers 201
      And the receiver "hook" has eventually collected the batches "test;audit_trail_destination.create"
      When both servers restart with the features "audit-trail" switched off
      And token "h" sends "POST /api/v1/spaces" with '{"name":"One","description":"","inheritEntities":true,"parentSpace":"acme"}' through B
      And token "h" sends "POST /api/v1/spaces" with '{"name":"Two","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      And token "h" sends "POST /api/v1/spaces" with '{"name":"Three","description":"","inheritEntities":true,"parentSpace":"acme"}' through B
      And token "h" sends "POST /api/v1/spaces" with '{"name":"Four","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      And token "h" sends "POST /api/v1/spaces" with '{"name":"Five","description":"","inheritEntities":true,"parentSpace":"acme"}' through B
      And token "h" sends "POST /api/v1/spaces" with '{"name":"Six","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      And token "h" sends "POST /api/v1/spaces" with '{"name":"Seven","description":"","inheritEntities":true,"parentSpace":"acme"}' through B
      And both servers restart with every feature switched on
      Then the receiver "hook" has eventually collected the batches "test;audit_trail_destination.create;One,Two,Three;Four,Five,Six;Seven"

    @op:auditTrailDestinationCreate @case:success
    Scenario: A batch whose server is killed before it is answered is sent again
      Given two infraweave servers, A and B, on one database, whose jobs are leased for 3 seconds
      And the accountAdmin key is exchanged through A for token "h"
      And a webhook receiver "hook"
      And token "h" sends "POST /api/v1/audit-trail-destinations" with '{"endpoint":"{hook}"}' through A
      And the receiver "hook" has eventually collected the batches "test;audit_trail_destination.create"
      And the receiver "hook" answers 503 with the Retry-After "1", then holds its answer, then answers 200
      When token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      Then the receiver "hook" eventually got 4 requests
      When the server sending to a webhook is killed
      Then the receiver "hook" has eventually collected the batches "test;audit_trail_destination.create;Team;Team;Team"

    @op:auditTrailDestinationResume @op:auditTrailDestinations @case:success @case:failure
    Scenario: A destination whose collector keeps failing is paused and misses nothing
      Given two infraweave servers, A and B, on one database, with the settings '{"audit":{"destination":{"max_attempts":2}}}'
      And the accountAdmin key is exchanged through A for token "h"
      And a webhook receiver "hook"
      And token "h" sends "POST /api/v1/audit-trail-destinations" with '{"endpoint":"{hook}"}' through A
      And the answer's id names "logs"
      And the receiver "hook" has eventually collected the batches "test;audit_trail_destination.create"
      And the receiver "hook" always answers 503 with the Retry-After "1"
      When token "h" sends "POST /api/v1/spaces" with '{"name":"First","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      Then token "h" eventually reads the destination "logs" paused as "DELIVERY_FAILING" after the status 503, through B
      And the account's inbox eventually holds 1 entry titled 'An audit trail destination was paused.'
      When token "h" sends "POST /api/v1/spaces" with '{"name":"Second","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      And the receiver "hook" answers 200
      And token "h" sends "POST /api/v1/audit-trail-destinations/{logs}/resume" through A
      Then it answers 200
      And the receiver "hook" has eventually collected the batches "test;audit_trail_destination.create;First;First;First,Second,audit_trail_destination.resume"

    @op:auditTrailDestinations @case:failure
    Scenario: A destination whose collector refuses its key three times is paused
      Given two infraweave servers, A and B, on one database
      And the accountAdmin key is exchanged through A for token "h"
      And a webhook receiver "hook"
      And token "h" sends "POST /api/v1/audit-trail-destinations" with '{"endpoint":"{hook}"}' through A
      And the answer's id names "logs"
      And the receiver "hook" has eventually collected the batches "test;audit_trail_destination.create"
      And the receiver "hook" refuses what it is sent with 401 and "the key is unknown"
      When token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      Then token "h" eventually reads the destination "logs" paused as "SETTINGS_REJECTED" after the status 401, through B
      And the receiver "hook" got 5 requests
      When token "h" sends "GET /api/v1/audit-trail-destinations" through A
      Then the answer's 0.pauseError.message is '"the key is unknown"'
