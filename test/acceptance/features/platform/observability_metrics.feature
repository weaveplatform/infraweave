@postgres
Feature: Metrics
  Every server mode serves its metrics in the Prometheus format at GET
  /metrics on the admin listener, and nowhere else. With the OTLP exporter it
  also pushes them to the operator's collector, the last time as it stops. A
  figure that lives in the database is read on a timer, never by a scrape.
  ref: decision 0017 § "Metrics"

  Scenario: The admin listener alone serves the metrics
    Given a running infraweave server
    Then a scrape of the server eventually shows "infraweave_build_info" at 1
    And a scrape of the server eventually shows 'infraweave_queue_oldest_pending_seconds{queue="maintenance"}'
    And "GET /metrics" on the API listener answers a 404 problem

  Scenario: A scheduler serves its metrics
    Given a running infraweave scheduler
    Then a scrape of the server eventually shows 'infraweave_queue_attempts_total{kind="queue.prune",outcome="succeeded"}' at 1

  Scenario: A held ID whose row is gone shows in the orphan gauge
    Given a running infraweave server
    And a state lock is held for a stack and a run that are gone
    When the "integrity.orphans" periodic task falls due
    Then a scrape of the server eventually shows 'infraweave_integrity_orphans{column="state_locks(account_id, run_id)"}' at 1
    And a scrape of the server eventually shows 'infraweave_state_locks' at 1

  Scenario: The OTLP exporter pushes the same metrics as the server stops
    Given an OpenTelemetry collector
    And a running infraweave server that pushes its metrics to the collector by "http/protobuf"
    Then a scrape of the server eventually shows "infraweave_build_info" at 1
    When the server receives SIGTERM
    Then the server exits 0
    And the collector has the metric "infraweave.build.info"
    And the collector has the metric "infraweave.queue.attempts"

  Scenario: The process, its requests and its database show what they use
    Given a running infraweave server
    Then a scrape of the server eventually shows "go_goroutine_count" above 0
    And a scrape of the server eventually shows "process_memory_usage_bytes" above 0
    And a scrape of the server eventually shows "infraweave_db_size_bytes" above 0
    And a scrape of the server eventually shows "infraweave_db_pool_acquire_duration_seconds" above 0
    When "GET /api/v1/stacks/01KACME000000000000000000A" is sent on the API listener with X-Request-Id "one"
    Then a scrape of the server eventually shows 'http_server_request_duration_seconds{http_request_method="GET",http_response_status_code="404",http_route="/api/v1/stacks/{stackId}"}' at 1
    And no label of the scrape but worker_pool_id holds an ID

  Scenario: A latency leads to the trace of a request or a job that had it
    Given an OpenTelemetry collector
    And a running infraweave server that sends the collector its metrics and all its traces
    When "GET /api/v1/stacks/01KACME000000000000000000A" is sent on the API listener with X-Request-Id "one"
    Then an OpenMetrics scrape eventually links "http_server_request_duration_seconds" to a span of the collector named "GET /api/v1/stacks/{stackId}"
    And an OpenMetrics scrape eventually links "infraweave_queue_job_duration_seconds" to a span of the collector named "JOB queue.prune"
    When the server receives SIGTERM
    Then the server exits 0
    And the collector's metric "http.server.request.duration" links to a span it has named "GET /api/v1/stacks/{stackId}"
    And the collector's metric "infraweave.queue.job.duration" links to a span it has named "JOB queue.prune"

  Scenario: A latency leads to no trace when none is sampled
    Given an OpenTelemetry collector
    And a running infraweave server that sends the collector a share of 0 of its traces
    When "GET /api/v1/stacks/01KACME000000000000000000A" is sent on the API listener with X-Request-Id "one"
    Then an OpenMetrics scrape eventually shows "http_server_request_duration_seconds" and links nothing to a trace

  Scenario: Stored objects show by store
    Given a running infraweave server
    Then a scrape of the server eventually shows 'infraweave_objectstore_bytes{store="states"}' at 0
    When an object of 1024 bytes is stored in "states"
    Then a scrape of the server eventually shows 'infraweave_objectstore_bytes{store="states"}' at 1024
    And a scrape of the server eventually shows 'infraweave_objectstore_objects{store="states"}' at 1

  Scenario: Jobs show how long they took and which died
    Given two infraweave all instances, A and B, on one database with a 2-second queue lease and an operator key
    And each platform periodic task has run once across both instances
    Then a scrape of the server eventually shows 'infraweave_queue_dead{queue="maintenance"}' at 0
    When the idempotency_keys table is renamed away
    And the "idempotency.purge" periodic task falls due
    Then the newest "idempotency.purge" job eventually dies after 5 attempts with an error naming "idempotency_keys"
    And a scrape of the server eventually shows 'infraweave_queue_dead{queue="maintenance"}' at 1
    And a scrape of the server eventually shows 'infraweave_queue_job_duration_seconds{kind="queue.prune",queue="maintenance"}' above 0

  Scenario: A scrape answers while PostgreSQL is down
    Given a running infraweave server on a PostgreSQL of its own
    Then a scrape of the server eventually shows "infraweave_db_size_bytes" above 0
    When its PostgreSQL stops
    Then a scrape of the server eventually shows "infraweave_db_size_bytes" above 0
    And a scrape of the server eventually shows "infraweave_build_info" at 1

  @objectstore @vcs @notification-policies
  Scenario: A webhook delivery is counted once
    Given the release indexes serve the recorded fixtures
    And a running infraweave server
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through A
    And it answers 201
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
    And a webhook receiver "hook"
    And the receiver "hook" repeats what it is sent with the status 200
    And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Hook","space":"legacy","endpoint":"{hook}/run","enabled":true,"labels":["ops"],"secret":"first-signing-secret"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/policies" with '{"name":"Caller","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nwebhook contains {\"endpoint_id\": hook.id} if {\n  input.run_updated.state == \"READY\"\n  some hook in input.webhook_endpoints\n}\n"}' through A
    And it answers 201
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
    Then it answers 200
    And the receiver "hook" eventually got 1 request
    And a scrape of the server eventually shows 'infraweave_events_deliveries_total{outcome="delivered",sink="webhook"}' at 1
    And a scrape of the server eventually shows 'infraweave_runs_transitions_total{from="QUEUED",run_type="TRACKED",to="READY"}' at 1
    And a scrape of the server eventually shows 'infraweave_policy_evaluations_total{outcome="NOTIFY",type="NOTIFICATION"}' at 1
    And no label of the scrape but worker_pool_id holds an ID

  Scenario: Two accounts' metrics differ only by their labels
    Given two infraweave servers, A and B, on one database, with an operator key
    And the accountAdmin key is exchanged through A for token "h"
    And the otherAccount key is exchanged through A for token "o"
    And the otherOrg key is exchanged through A for token "g"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And 3 days ago the account "acme" had a PROPOSED run "plan" of the stack "infra" on a public worker that was "QUEUED 600, PLANNING 90"
    And 3 days ago the account "acme-dev" had a TRACKED run "apply" of the stack "other" on the pool "theirs" that was "QUEUED 60, APPLYING 30"
    Then the scrape of the accounts shows 'infraweave_current_billing_period_used_public_seconds{account="acme",organization="acme"}' at 90
    And the scrape of the accounts shows 'infraweave_current_billing_period_used_public_seconds{account="acme-dev",organization="acme"}' at 0
    And the scrape of the accounts shows 'infraweave_current_billing_period_used_private_seconds{account="acme",organization="acme"}' at 0
    And the scrape of the accounts shows 'infraweave_current_billing_period_used_private_seconds{account="acme-dev",organization="acme"}' at 30
    And the scrape of the accounts shows 'infraweave_current_billing_period_used_seats{account="globex",organization="globex"}'
    And the scrape of the accounts shows 'infraweave_worker_pool_workers{account="acme",organization="acme",worker_pool_id="{pool}",worker_pool_name="Builders"}' at 0
    And the scrape of the accounts shows 'infraweave_public_worker_pool_runs_pending{account="acme-dev",organization="acme"}' at 0
    And the scrape of the accounts shows 'infraweave_scrape_collector_success{collector="usage"}' at 1
    And "GET /metrics/accounts" on the API listener answers a 404 problem

  Scenario: The accounts' metrics can be turned off
    Given an infraweave server that serves no account metrics
    Then "GET /metrics/accounts" on the admin listener answers 404
