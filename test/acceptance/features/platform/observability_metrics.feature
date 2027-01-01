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
