@postgres @objectstore @vcs
Feature: A run shows where its time went
  Once a run of OpenTofu ends, the spans its worker recorded are measured:
  each state's length, its slowest hooks and resources, the slowest provider
  and module installs, and what failed. The figures stand beside the 95th
  percentile of the stack's recent runs, once three of them applied, and the
  run says how it went and what stands out. Terraform and other tools record
  no spans to measure. The accountAdmin key is space-admin on the account's
  top space; the noRole key holds no binding.
  ref: decision 0017 § "Run diagnostics"
  ref: decision 0016

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And the noRole key is exchanged through A for token "m"
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "cert"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":false}' through B
    And the launcher "l" registers with the key of "csr" and the certificate "cert" through A
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "READY" through A
    And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
    And the answer assigns the run "run", its run token kept as "rt"
    And token "rt" sends "GET /worker/v1/runs/{run}/spec" through A
    And the specification's sealed part opens with the key of "csr" to an in-run API token, kept as "it"
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"started","state":"INITIALIZING","stateVersion":3}' through B

  @op:runWorkerMetrics @op:run @case:success
  Scenario: A failed run is measured once it has ended
    When token "h" sends "GET /api/v1/runs/{run}" through A
    Then the answer's observabilityStatus.metrics is '"PROCESSING"'
    And the answer leaves out "workerFindings"
    When token "rt" uploads the spans of INITIALIZING of the run "run" in state version 4 through A:
      | name             | parent       | start      | lasts | attribute                                                                                                  |
      | INITIALIZING     |              | 1798800000 | 20s   | infraweave.span.type=INFRAWEAVE_STATE                                                                      |
      | before_init 1    | INITIALIZING | 1798800001 | 2s    | infraweave.span.type=INFRAWEAVE_HOOK; infraweave.hook.command=make keys                                    |
      | Install Provider | INITIALIZING | 1798800004 | 8s    | opentofu.provider.address=registry.opentofu.org/hashicorp/aws; opentofu.provider.version=6.1.0             |
      | Install Mirror   | INITIALIZING | 1798800012 | 1s    | opentofu.provider.address=registry.terraform.io/hashicorp/aws; opentofu.provider.version=6.1.0             |
      | Install Module   | INITIALIZING | 1798800014 | 3s    | opentofu.module.source=./modules/web                                                                       |
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"INITIALIZING","stateVersion":4}' through A
    And the answer's state is '"PLANNING"'
    And token "rt" uploads the spans of PLANNING of the run "run" in state version 5 through B:
      | name                           | parent   | start      | lasts | error      | attribute                                            |
      | PLANNING                       |          | 1798800020 | 40s   | it failed  | infraweave.span.type=INFRAWEAVE_STATE                |
      | Plan resource instance changes | PLANNING | 1798800021 | 30s   | no such id | opentofu.resource_instance.address=aws_vpc.main      |
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"failed","state":"PLANNING","stateVersion":5}' through B
    And token "h" eventually reads the worker metrics of the run "run" through B
    Then the answer's comparison is '{"windowDays":30,"runCount":0,"requiredRunCount":3}'
    And the answer's duration is '{"seconds":60}'
    And the answer's failedResources is '{"count":1,"breakdown":[{"runState":"PLANNING","resourceType":"aws_vpc","count":1}]}'
    And the answer's slowestProviders is '[{"address":"registry.opentofu.org/hashicorp/aws","installDurationSeconds":8},{"address":"registry.terraform.io/hashicorp/aws","installDurationSeconds":1}]'
    And the answer's slowestModules is '[{"source":"./modules/web","local":true,"installDurationSeconds":3}]'
    And the answer's states.0 is '{"runState":"INITIALIZING","failed":false,"duration":{"seconds":20},"errors":[],"slowestHooks":[{"phase":"before","command":"make keys","durationSeconds":2}]}'
    And the answer's states.1 is '{"runState":"PLANNING","failed":true,"duration":{"seconds":40},"errors":[{"message":"no such id","resourceAddress":"aws_vpc.main"}],"slowestHooks":[],"slowestResources":[{"address":"aws_vpc.main","resourceType":"aws_vpc","durationSeconds":30,"failed":true}]}'
    When token "h" sends "GET /api/v1/runs/{run}" through A
    Then the answer's observabilityStatus is '{"traces":"AVAILABLE","metrics":"AVAILABLE"}'
    And the answer's workerFindings.outcome.category is '"Failed"'
    And the answer's workerFindings.outcome.title is '"Failed during planning"'
    And the answer's workerFindings.findings.0.type is '"ProviderRegistryDuplicate"'
    When token "h" sends "POST /api/v1/stacks/infra/runs/{run}/logs-delete" through B
    Then it answers 200
    When token "h" sends "GET /api/v1/runs/{run}/worker-metrics" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/runs/{run}" through A
    Then the answer's observabilityStatus.metrics is '"UNAVAILABLE"'

  @op:runWorkerMetrics @case:denial
  Scenario: The run's own in-run API token does not read its metrics
    When token "it" sends "GET /api/v1/runs/{run}/worker-metrics" through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"SPACE_READ"'

  @op:runWorkerMetrics @case:failure
  Scenario: A run without metrics, one the caller cannot read and a window out of range are refused
    When token "h" sends "GET /api/v1/runs/{run}/worker-metrics" through A
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/runs/{run}/worker-metrics" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/runs/01JBQ6Q4V2ZK5Y3W8N7M6P5R4T/worker-metrics" through B
    Then it answers a 404 problem "not-found"
    When token "h" reads the worker metrics of the run "run" over 91 days through A
    Then it answers a 400 problem "invalid-request"
    When token "h" reads the worker metrics of the run "run" over 0 days through B
    Then it answers a 400 problem "invalid-request"
