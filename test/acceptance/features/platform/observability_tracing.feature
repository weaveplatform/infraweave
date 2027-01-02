@postgres
Feature: Traces
  With the OTLP exporter, the operator's collector receives a trace for each
  sampled request, joined to the queries, storage calls, outgoing requests
  and policy evaluations it caused. A job has a trace of its own, linked to
  the request that asked for it. No span holds a secret, a query's arguments
  or an object.
  ref: decision 0017 § "Traces"

  Scenario: A request and its queries share a trace, which its log line names
    Given an OpenTelemetry collector
    And a running infraweave server that sends the collector a share of 1 of its traces
    When "GET /api/v1/stacks/01KACME000000000000000000A" is sent on the API listener with X-Request-Id "traced"
    Then the collector eventually has the span "GET /api/v1/stacks/{stackId}" with "infraweave.request_id" as "traced"
    And the collector eventually has a child "SELECT" of that span with "db.system.name" as "postgresql"
    And the "request" log line of "traced" names that span's trace
    And no span holds "01KACME000000000000000000A"

  Scenario: A caller's trace is linked, and samples nothing
    Given an OpenTelemetry collector
    And a running infraweave server that sends the collector a share of 1 of its traces
    When "GET /api/v1/stacks/01KACME000000000000000000A" is sent on the API listener with the traceparent "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
    Then the collector eventually has the span "GET /api/v1/stacks/{stackId}" linked to the trace "4bf92f3577b34da6a3ce929d0e0e4736"

  Scenario: A share of 0 exports no trace, whatever the caller asks
    Given an OpenTelemetry collector
    And a running infraweave server that sends the collector a share of 0 of its traces
    When "GET /api/v1/stacks/01KACME000000000000000000A" is sent on the API listener with the traceparent "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
    And the server receives SIGTERM
    Then the server exits 0
    And the collector has no span

  Scenario: A trusted caller's trace is continued
    Given an OpenTelemetry collector
    And a running infraweave server that trusts its callers' traces and sends the collector a share of 0 of its own
    When "GET /api/v1/stacks/01KACME000000000000000000A" is sent on the API listener with the traceparent "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
    Then the collector eventually has the span "GET /api/v1/stacks/{stackId}" in the trace "4bf92f3577b34da6a3ce929d0e0e4736"

  Scenario: Without an exporter a log line still names its trace
    Given an OpenTelemetry collector
    And a running infraweave server that exports no traces to the collector
    When "GET /api/v1/stacks/01KACME000000000000000000A" is sent on the API listener with X-Request-Id "untraced"
    Then the "request" log line of "untraced" names a trace
    When the server receives SIGTERM
    Then the server exits 0
    And the collector has no span

  @objectstore @vcs @notification-policies
  Scenario: A run's webhook is traced through its jobs, policy, storage and delivery
    Given the release indexes serve the recorded fixtures
    And an OpenTelemetry collector
    And a running infraweave server that sends the collector a share of 1 of its traces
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
    And the collector eventually has the span "POST /api/v1/stacks/{stackId}/runs" with "http.response.status_code" as "200"
    And the collector eventually has a job linked to that span
    And the collector eventually has the span "POLICY NOTIFICATION" with "infraweave.policy.outcome" as "NOTIFY"
    And the collector eventually has the span "POST" with "infraweave.dependency" as "webhook"
    And the collector eventually has the span "PUT deliveries" with "infraweave.objectstore.store" as "deliveries"
    And the collector eventually has the span "GET" with "infraweave.dependency" as "vcs.git"
    And no span holds "first-signing-secret"

  @objectstore @vcs @docker @tofu
  Scenario Outline: A run continues the trace of the request that created it, to its tool and its commands
    Given the release indexes serve the recorded fixtures
    And an OpenTelemetry collector
    And a running infraweave server that <exports>
    And the launchers started from now on send their runs' traces to "<launcher>"
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a Git repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforePlan":["echo \"traceparent: $TRACEPARENT\""]},"manageState":true}' through A
    And it answers 201
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And the trace of the last request is kept as "asked"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through A
    And the answer's observabilityStatus.traces is '"AVAILABLE"'
    And token "h" reads the run "run"'s PLANNING log through A, which holds "traceparent: 00-{asked}-" and not "traceparent: \n"
    When token "h" reads the spans of the run "run" that match '{"spanType":"INFRAWEAVE_STATE"}' through A
    Then the answer's spans are "INITIALIZING, PLANNING", 2 in all
    And every span of the answer is in the trace "{asked}"
    When token "h" reads the spans of the run "run" that match '{"state":"PLANNING","spanType":"OPENTOFU_RESOURCE"}' through A
    Then the answer's spans hold "Plan resource instance changes" of the type OPENTOFU_RESOURCE in the state PLANNING
    And every span of the answer is in the trace "{asked}"
    And <collected>
    When token "h" eventually reads the worker metrics of the run "run" through A
    Then the answer's states.1.slowestHooks.0.command is '"echo \"traceparent: $TRACEPARENT\""'
    And the answer's states.1.slowestResources.0.address is '"terraform_data.this"'
    And the answer's slowestProviders is '[]'
    When token "h" sends "GET /api/v1/runs/{run}" through A
    Then the answer's observabilityStatus.metrics is '"AVAILABLE"'
    And the answer's workerFindings.outcome.category is '"Healthy"'

    Examples:
      | exports                                             | launcher    | collected                                                            |
      | exports no traces to the collector                  |             | the collector has no span                                            |
      | sends the collector a share of 1 of its traces      | {collector} | the collector eventually has the run's span "PLANNING" in the trace "{asked}" |
