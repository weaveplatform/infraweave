@postgres
Feature: Logs over OTLP
  With the OTLP exporter, the operator's collector receives each log line of a
  process beside its traces, joined to them by the trace ID. Stdout is written
  either way. A run's output is product data and never leaves with the logs,
  and a collector that is down slows nothing.
  ref: decision 0017 § "Logs over OTLP"

  Scenario: A request's log line reaches the collector in its trace, and stdout
    Given an OpenTelemetry collector
    And a running infraweave server that sends the collector its logs and all its traces
    When "GET /api/v1/stacks/01KACME000000000000000000A" is sent on the API listener with X-Request-Id "traced"
    Then the collector eventually has the span "GET /api/v1/stacks/{stackId}" with "infraweave.request_id" as "traced"
    And the collector eventually has the "request" log record of "traced", in that span's trace
    And the "request" log line of "traced" names that span's trace

  Scenario: Without the exporter no log line leaves
    Given an OpenTelemetry collector
    And a running infraweave server that sends the collector a share of 1 of its traces
    When "GET /api/v1/stacks/01KACME000000000000000000A" is sent on the API listener with X-Request-Id "traced"
    Then the collector eventually has the span "GET /api/v1/stacks/{stackId}" with "infraweave.request_id" as "traced"
    When the server receives SIGTERM
    Then the server exits 0
    And the collector has no log record

  Scenario: A collector that is down is counted, and requests are answered
    Given an OpenTelemetry collector
    And a running infraweave server that sends the collector its logs and all its traces
    When the OpenTelemetry collector stops
    And "GET /api/v1/stacks/01KACME000000000000000000A" is sent on the API listener with X-Request-Id "unheard"
    Then the "request" log line of "unheard" names a trace
    And a scrape of the server eventually shows 'infraweave_telemetry_export_failures_total{signal="logs"}' above 0

  @objectstore @vcs @docker @terraform
  Scenario: A launcher's log lines reach the collector without its runs' output
    Given an OpenTelemetry collector
    And the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Git repository "infra" with the files:
      | main.tf | output "name" {\n  value = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the launchers started from now on send their metrics and logs to "{collector}"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    Then the collector eventually has the "registered" log record of the service "infraweave-launcher"
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"terraform":{}},"beforeInit":["echo said-by-the-run"]},"manageState":true}' through B
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    When the launcher "l" is stopped
    Then the launcher "l" logged "runner output"
    And no log record of the collector holds "runner output"
    And no log record of the collector holds "said-by-the-run"
