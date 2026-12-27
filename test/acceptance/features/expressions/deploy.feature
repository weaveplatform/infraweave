@postgres @vcs
Feature: Environment templates rendered into a run's specification
  A variable's ${{ … }} templates render when a worker of the run's
  private pool fetches the run's specification with its run token, against
  the variables the stack resolves to, the stack and the run. A value that
  reads a write-only variable is itself a secret: it arrives write-only,
  by name alone, and its value only in the sealed part, which the pool's
  private key opens for the run's state version, with the in-run API token
  and the run's artifact key. The accountAdmin key is space-admin on the account's
  top space. Stack infra lives in legacy and runs on the pool, with the
  variables REGION, URL, the write-only TOKEN and AUTH, which reads it.
  infraweave's own metadata variables arrive beside them: a run triggered
  on the stack is for its tracked branch and previews no local workspace.
  The release indexes serve the recorded fixtures, so the run's
  specification names a Terraform release. A stack that depends on
  another receives each upstream output its references name under the
  reference's input name, or, for a reference with an expression, the
  expression's result over value and outputs; a sensitive output arrives
  write-only and sealed, and the stack's runtimeConfig lists each such
  input as computed from its dependency.
  The text a notification policy writes holds templates too, over the event
  and the logs of its run.
  ref: decision 0024
  ref: decision 0008
  ref: decision 0015

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "first"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And token "h" sends "POST /api/v1/stacks/infra/configs" with '{"id":"REGION","type":"ENVIRONMENT_VARIABLE","value":"eu","writeOnly":false}' through A
    And token "h" sends "POST /api/v1/stacks/infra/configs" with '{"id":"TOKEN","type":"ENVIRONMENT_VARIABLE","value":"s3cret","writeOnly":true}' through B
    And token "h" sends "POST /api/v1/stacks/infra/configs" with '{"id":"URL","type":"ENVIRONMENT_VARIABLE","value":"https://${{ env.REGION }}.example.com/${{ stack.id }}/${{ run.type }}","writeOnly":false}' through A
    And token "h" sends "POST /api/v1/stacks/infra/configs" with '{"id":"AUTH","type":"ENVIRONMENT_VARIABLE","value":"Bearer ${{ env.TOKEN }}","writeOnly":false}' through B
    And the launcher "l" registers with the key of "csr" and the certificate "first" through A

  @case:success
  Scenario: A worker's run specification arrives rendered, and a value that reads a secret arrives sealed and write-only
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "READY" through A
    And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
    Then the answer assigns the run "run", its run token kept as "rt"
    When token "rt" sends "GET /worker/v1/runs/{run}/spec" through A
    Then it answers 200
    And the specification's variable "REGION" is "eu"
    And the specification's variable "URL" is "https://eu.example.com/infra/TRACKED"
    And the specification's variable "TF_VAR_infraweave_account_name" is "acme"
    And the specification's variable "TF_VAR_infraweave_commit_branch" is "main"
    And the specification's variable "TF_VAR_infraweave_local_preview" is "false"
    And the specification's variable "TOKEN" is write-only
    And the specification's variable "AUTH" is write-only
    And the answer leaves out "s3cret"
    And the specification's sealed part opens with the key of "csr" to the secret "AUTH" as "Bearer s3cret"
    When token "rt" sends "GET /worker/v1/runs/{run}/spec" through B
    Then the specification's sealed part opens with the key of "csr" to the secret "TOKEN" as "s3cret"

  @op:stackDependenciesAddReferences @op:stack @op:runTrigger @case:success
  Scenario: A dependant's run specification receives its upstream's referenced outputs, an expression's result in place of its output, and a sensitive one sealed
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Net","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy"},"manageState":false}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/stacks/net/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "netrun"
    And token "h" sends "POST /api/v1/stacks/net/runs/{netrun}/cancel" with '{}' through A
    And the run "netrun" kept its stack's output "vpc" as '"vpc-0a1b"'
    And the run "netrun" kept its stack's output "key" as '"k3y-s3cret"' sensitive
    And token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"infra","dependsOnStackId":"net"}' through A
    And the answer's id names "dep"
    And token "h" sends "POST /api/v1/stack-dependencies/{dep}/references/batch" with '{"references":[{"outputName":"vpc","inputName":"TF_VAR_vpc"},{"outputName":"vpc","inputName":"VPC_UPPER","expression":"value.upperAscii() + \"@\" + outputs.vpc"},{"outputName":"key","inputName":"TF_VAR_key"}]}' through B
    And it answers 201
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then it answers 200
    And the answer's runtimeConfig lists "VPC_UPPER" as computed from the dependency on "net"
    And the answer's runtimeConfig lists "TF_VAR_key" as computed from the dependency on "net"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "READY" through A
    And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
    Then the answer assigns the run "run", its run token kept as "rt"
    When token "rt" sends "GET /worker/v1/runs/{run}/spec" through A
    Then it answers 200
    And the specification's variable "TF_VAR_vpc" is "vpc-0a1b"
    And the specification's variable "VPC_UPPER" is "VPC-0A1B@vpc-0a1b"
    And the specification's variable "REGION" is "eu"
    And the specification's variable "TF_VAR_key" is write-only
    And the answer leaves out "k3y-s3cret"
    And the specification's sealed part opens with the key of "csr" to the secret "TF_VAR_key" as "k3y-s3cret"

  @objectstore @notification-policies @op:policyCreatev2 @op:searchNotifications @case:success
  Scenario: A policy's notification arrives rendered from the event and the planning log, as the worker masked it
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Watcher","type":"NOTIFICATION","space":"legacy","body":"package infraweave\ninbox contains {\"title\": \"${{ event.run_updated.stack.name }} is ${{ event.run_updated.state.lowerAscii() }}\", \"body\": \"${{ logs(planning) }}\"} if input.run_updated.state == \"UNCONFIRMED\"\n"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "READY" through A
    And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
    And the answer assigns the run "run", its run token kept as "rt"
    And token "rt" sends "GET /worker/v1/runs/{run}/spec" through A
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"started","state":"INITIALIZING","stateVersion":3}' through B
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"INITIALIZING","stateVersion":4}' through B
    And the answer's state is '"PLANNING"'
    When token "rt" writes log chunk 0 of the run "run" in state version 5 at 1800000010 holding "Plan: \x1b[32m1 to add\x1b[0m\nBearer ***\n" through A
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":1,"change":0,"delete":0,"import":0,"outputs":false}}' through B
    Then the answer's state is '"UNCONFIRMED"'
    And token "h" eventually finds 1 open notification of "stack/infra", kept as "entry", through A
    And the notification "entry" has the title "Infra is unconfirmed" and occurred 1 time
    And the notification "entry" has the body:
      """
      Plan: 1 to add
      Bearer ***
      No plan policies to evaluate
      """

  @case:denial
  Scenario: A run token reads only its run's specification, and a worker's session token reads none
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "READY" through B
    And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through A
    Then the answer assigns the run "run", its run token kept as "rt"
    When token "l" sends "GET /worker/v1/runs/{run}/spec" through B
    Then it answers a 401 problem "unauthenticated"
    When token "rt" sends "POST /worker/v1/poll" with '{"busy":true}' through A
    Then it answers a 401 problem "unauthenticated"
    When token "rt" sends "GET /worker/v1/runs/01KACME000000000000000000A/spec" through B
    Then it answers a 401 problem "unauthenticated"
    When token "h" sends "GET /worker/v1/runs/{run}/spec" through A
    Then it answers a 401 problem "unauthenticated"
