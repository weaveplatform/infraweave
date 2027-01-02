@postgres @objectstore @vcs
Feature: A run's spans are listed once its worker has recorded them
  A worker records the OpenTelemetry spans of each state of a run before it
  reports the state's end. A caller who can read the run lists them oldest
  first, 50 a page, and narrows them by trace, parent, type, state, name,
  length and failure, and once the run ends downloads them all as a file that
  Jaeger opens. The run says how complete they are. Here the scenario
  is the worker. The accountAdmin key is space-admin on the account's top
  space; the noRole key holds no binding.
  ref: decision 0008 § "Logs and artifacts"
  ref: decision 0016

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And the noRole key is exchanged through A for token "m"
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "cert"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And the launcher "l" registers with the key of "csr" and the certificate "cert" through A
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "READY" through A
    And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
    And the answer assigns the run "run", its run token kept as "rt"
    And token "rt" sends "GET /worker/v1/runs/{run}/spec" through A
    And the specification's sealed part opens with the key of "csr" to an in-run API token, kept as "it"
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"started","state":"INITIALIZING","stateVersion":3}' through B
    And token "rt" uploads the spans of INITIALIZING of the run "run" in state version 4 through A:
      | name         | parent | start      | lasts | attribute                            |
      | run          |        | 1798800000 | 10s   | infraweave.span.type=INFRAWEAVE_ROOT |
      | INITIALIZING | run    | 1798800001 | 9s    | infraweave.span.type=INFRAWEAVE_STATE |
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"INITIALIZING","stateVersion":4}' through A
    And the answer's state is '"PLANNING"'

  @op:runTraceSpans @op:run @case:success
  Scenario: A run's spans are paged and filtered, and its status follows the run
    When token "h" sends "GET /api/v1/runs/{run}" through A
    Then the answer's observabilityStatus is '{"traces":"PARTIAL_DATA_AVAILABLE","metrics":"NOT_ELIGIBLE_TERRAFORM_VENDOR"}'
    And the answer's otelTraceForJaegerDownloadURL is '{"deleted":false,"expired":false,"ongoing":true}'
    When token "rt" uploads the spans of PLANNING of the run "run" in state version 5 through B:
      | name                            | count | parent   | start      | lasts | error      | attribute                                                |
      | run                             |       |          | 1798800000 | 60s   |            | infraweave.span.type=INFRAWEAVE_ROOT                     |
      | PLANNING                        |       | run      | 1798800010 | 50s   | it failed  | infraweave.span.type=INFRAWEAVE_STATE                    |
      | before_plan 1                   |       | PLANNING | 1798800011 | 1s    |            | infraweave.span.type=INFRAWEAVE_HOOK                     |
      | Plan resource instance changes  |       | PLANNING | 1798800020 | 30s   | no such id | opentofu.resource_instance.address=terraform_data.this   |
      | step {n}                        | 60    | PLANNING | 1798800030 | 10ms  |            |                                                          |
    And token "h" reads the spans of the run "run" that match '{"spanType":"INFRAWEAVE_STATE"}' through A
    Then the answer's spans are "INITIALIZING, PLANNING", 2 in all
    And the answer's spans.1.childCount is '62'
    And the answer's spans.1.status is '"ERROR"'
    And the answer's spans.1.statusMessage is '"it failed"'
    And the answer's spans.1.durationSeconds is '50'
    And the answer's spans.1.startTime is '1798800010'
    And the answer's spans.1.attributes is '"{\"infraweave.span.type\":\"INFRAWEAVE_STATE\"}"'
    And the answer's spans.1.events is '"[]"'
    And the answer's spans.1.scope is '"scenario"'
    And the answer's spans.0.status is '"UNSET"'
    When token "h" reads the spans of the run "run" that match '{"errorsOnly":true,"minDurationSeconds":30,"nameContains":"RESOURCE"}' through B
    Then the answer's spans are "Plan resource instance changes", 1 in all
    And the answer's spans hold "Plan resource instance changes" of the type OPENTOFU_RESOURCE in the state PLANNING
    When token "h" reads the spans of the run "run" that match '{"state":"INITIALIZING"}' through A
    Then the answer's spans are "run, INITIALIZING", 2 in all
    And the answer's spans.0.durationSeconds is '60'
    And the answer leaves out "nextToken"
    When token "h" reads the spans of the run "run" through A
    Then the answer's hasMore is 'true'
    And the answer's totalCount is '65'
    And the answer's nextToken is kept as "more"
    When token "h" reads the spans of the run "run" that match '{"token":"{more}"}' through B
    Then the answer's hasMore is 'false'
    And the answer's spans are "step 45, step 46, step 47, step 48, step 49, step 50, step 51, step 52, step 53, step 54, step 55, step 56, step 57, step 58, step 59", 65 in all
    When token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"failed","state":"PLANNING","stateVersion":5}' through B
    And token "h" eventually reads the run "run" in the state "FAILED" through A
    Then the answer's observabilityStatus is '{"traces":"AVAILABLE","metrics":"NOT_ELIGIBLE_TERRAFORM_VENDOR"}'
    And the answer leaves out "workerFindings.findings"
    When token "h" sends "GET /api/v1/runs/{run}/worker-metrics" through A
    Then it answers a 404 problem "not-found"
    And token "h" eventually downloads the Jaeger file of the run "run" through B, which holds 65 spans, "PLANNING" below "run" among them
    When token "h" sends "POST /api/v1/stacks/infra/runs/{run}/logs-delete" through B
    Then it answers 200
    When token "h" reads the spans of the run "run" through A
    Then the answer's spans are "", 0 in all
    When token "h" sends "GET /api/v1/runs/{run}" through A
    Then the answer's observabilityStatus is '{"traces":"UNAVAILABLE","metrics":"NOT_ELIGIBLE_TERRAFORM_VENDOR"}'
    And the answer's otelTraceForJaegerDownloadURL is '{"deleted":true,"expired":true,"ongoing":false}'

  @op:runTraceSpans @case:denial
  Scenario: The run's own in-run API token does not read its spans
    When token "it" reads the spans of the run "run" through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"SPACE_READ"'

  @op:runTraceSpans @case:failure
  Scenario: A caller who cannot read the run, an unknown run and a malformed token are refused
    When token "m" reads the spans of the run "run" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/runs/01JBQ6Q4V2ZK5Y3W8N7M6P5R4T/trace-spans" through B
    Then it answers a 404 problem "not-found"
    When token "h" reads the spans of the run "run" that match '{"token":"later"}' through A
    Then it answers a 400 problem "invalid-cursor"
