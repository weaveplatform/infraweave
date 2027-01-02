@postgres
Feature: Observability and health
  Every infraweave process logs JSON lines to stdout with the standard
  fields, gives every request an ID it echoes and logs, and
  answers /livez, /startupz and /readyz on the admin listener alone. On
  SIGTERM, /readyz fails at once, the listeners keep accepting for
  server.shutdown.ready_delay, in-flight requests drain and the process
  exits 0; a second signal exits 1 at once. A request that needs
  PostgreSQL while it is unreachable answers 503 service-unavailable with
  Retry-After, which pkg/sdk retries. Each scenario runs its own infraweave
  all, or infraweave scheduler, on a database of its own.
  ref: decision 0017

  Scenario: The probes pass once the schema is migrated
    Given a running infraweave server
    Then "GET /startupz?verbose" on the admin listener eventually reports the check "schema" as ok
    And "GET /readyz?verbose" on the admin listener eventually reports the check "postgres" as ok
    And "GET /livez" on the admin listener answers 200

  Scenario: Readiness follows PostgreSQL while liveness does not
    Given a running infraweave server on a PostgreSQL of its own
    When its PostgreSQL stops answering
    Then "GET /readyz?verbose" on the admin listener eventually reports the check "postgres" as fail
    And "GET /readyz" on the admin listener eventually answers 503
    And "GET /livez" on the admin listener answers 200
    When its PostgreSQL answers again
    Then "GET /readyz" on the admin listener eventually answers 200

  Scenario: Log lines carry the standard fields and the request ID
    Given a running infraweave server
    When "GET /api/v1/metrics" is sent on the API listener with X-Request-Id "scenario-request-1"
    Then the response carries X-Request-Id "scenario-request-1"
    And the server logs a "request" line with request_id "scenario-request-1", route "/api/v1/metrics" and status 501
    And every line the server logged has the standard fields with mode "serve,scheduler"
    When "GET /api/v1/metrics" is sent on the API listener with X-Request-Id "not a valid id"
    Then the response carries a generated X-Request-Id

  Scenario: A server logs its commit and its FIPS 140-3 mode and module as it starts
    Given a running infraweave server
    Then the server "A" logged its commit and its FIPS 140-3 mode and module as it started

  Scenario: SIGTERM drains a request in flight
    Given a running infraweave server whose shutdown ready delay is 3s
    And the accountAdmin tenant holds the stack "probe"
    And "POST /api/v1/stacks/probe/webhooks-integrations" with an Idempotency-Key is in flight with half its body
    When the server receives SIGTERM
    Then "GET /readyz" on the admin listener eventually answers 503
    And the API listener eventually refuses connections
    When the rest of the body arrives
    Then the request in flight is answered 201
    And the server exits 0

  Scenario: A second signal exits at once
    Given a running infraweave server whose shutdown ready delay is 10m
    When the server receives SIGTERM
    Then "GET /readyz" on the admin listener eventually answers 503
    When the server receives SIGTERM
    Then the server exits 1

  Scenario: infraweave scheduler serves only the admin listener
    Given a running infraweave scheduler
    Then it bound no API listener
    And "GET /readyz" on the admin listener eventually answers 200
    And every line the server logged has the standard fields with mode "scheduler"

  Scenario: A request answers 503 while PostgreSQL is down and succeeds once it is back
    Given a running infraweave server on a PostgreSQL of its own
    And the accountAdmin tenant holds the stack "probe"
    When its PostgreSQL stops
    Then "POST /api/v1/stacks/probe/webhooks-integrations" with an Idempotency-Key answers a 503 problem "service-unavailable" with Retry-After
    When its PostgreSQL starts again
    Then "POST /api/v1/stacks/probe/webhooks-integrations" with an Idempotency-Key eventually answers 201

  Scenario: pkg/sdk's default retries ride out a short PostgreSQL outage
    Given a running infraweave server on a PostgreSQL of its own
    And the accountAdmin tenant holds the stack "probe"
    When its PostgreSQL stops
    And "POST /api/v1/stacks/probe/webhooks-integrations" with an Idempotency-Key is sent with the SDK's default retries
    And the server logs a 503 for a POST
    And its PostgreSQL starts again
    Then the request sent with the default retries is answered 201

  Scenario: No profile is served until an operator asks for it
    Given a running infraweave server
    Then "GET /debug/pprof/heap" on the admin listener answers 404
    And "GET /debug/pprof/heap" on the API listener answers 404

  Scenario: The admin listener alone serves profiles once enabled
    Given a running infraweave server whose admin listener serves profiles
    Then "GET /debug/pprof/heap" on the admin listener answers a Go profile
    And "GET /debug/pprof/" on the admin listener answers 200
    And "GET /debug/pprof/heap" on the API listener answers 404

  @objectstore
  Scenario: A server whose object store stops answering stays ready and says so
    Given the scenario's servers reach the object store through a relay of their own
    And a running infraweave server
    Then "GET /startupz" on the admin listener eventually answers 200
    And a scrape of the server eventually shows 'infraweave_health_check{check="objectstore"}' at 1
    When the scenario's object store stops answering
    Then "GET /readyz?verbose" on the admin listener eventually reports the check "objectstore" as degraded
    And "GET /readyz" on the admin listener answers 200
    And a scrape of the server eventually shows 'infraweave_health_check{check="objectstore"}' at 0
    When the scenario's object store answers again
    Then a scrape of the server eventually shows 'infraweave_health_check{check="objectstore"}' at 1

  Scenario: A scheduler that claims no jobs is not ready
    Given a running infraweave scheduler
    Then "GET /readyz" on the admin listener eventually answers 200
    When another client locks the jobs table
    Then "GET /readyz?verbose" on the admin listener eventually reports the check "queue_claims" as fail
    And "GET /readyz" on the admin listener answers 503
    When the jobs table is unlocked
    Then "GET /readyz" on the admin listener eventually answers 200
