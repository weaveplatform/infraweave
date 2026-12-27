@postgres @objectstore @vcs @docker @tofu
Feature: A dependant's run receives its upstream's referenced outputs
  A real launcher of a private pool runs each run with the newest
  OpenTofu the version catalogue lists. Stacks net and app share one
  repository, each in its own project root, deploy automatically and keep
  their state in infraweave; app depends on net, its input TF_VAR_vpc
  referencing net's output vpc. A run on net queues a run on app, which
  waits until net's run finishes and then plans with net's output in its
  environment, as its plan's hook prints it. One commit to both stacks,
  triggered on both at once, runs app after net with net's new output.
  The release indexes serve the recorded fixtures; the accountAdmin key is
  space-admin on the account's top space.
  ref: decision 0024

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Git repository "infra" with the files:
      | net/main.tf | output "vpc" {\n  value = "vpc-one"\n}\n |
      | app/main.tf | variable "vpc" {\n  type = string\n}\n\noutput "seen" {\n  value = var.vpc\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the launchers started from now on set the run request limits to 17 per second and a burst of 170
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Net","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","projectRoot":"net","autodeploy":true,"vendorConfig":{"opentofu":{}}},"manageState":true}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"App","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","projectRoot":"app","autodeploy":true,"vendorConfig":{"opentofu":{}},"beforePlan":["echo \"vpc: $TF_VAR_vpc\""]},"manageState":true}' through B
    And it answers 201
    And token "h" eventually reads the stack "net" tracking the commit kept as "seed" through A
    And token "h" eventually reads the stack "app" tracking the commit kept as "seed" through A
    And token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"app","dependsOnStackId":"net"}' through A
    And the answer's id names "dep"
    And token "h" sends "POST /api/v1/stack-dependencies/{dep}/references" with '{"outputName":"vpc","inputName":"TF_VAR_vpc"}' through B
    And it answers 201

  @op:runTrigger @op:runTriggerBatch @op:stack @case:success
  Scenario: One commit to both stacks runs the dependant after the upstream with the new output
    When token "h" sends "POST /api/v1/stacks/net/runs" with '{"commitSha":"{seed}"}' through A
    Then it answers 200
    And the answer's id names "first"
    And token "h" eventually reads the run "first" in the state "FINISHED" through B
    When token "h" sends "GET /api/v1/stacks/app/runs" through B
    Then it answers 200
    And the answer's first run names "firstapp"
    And token "h" eventually reads the run "firstapp" in the state "FINISHED" through A
    And token "h" reads the run "firstapp"'s PLANNING log through B, which holds "vpc: vpc-one" and not "Error"
    When token "h" sends "GET /api/v1/stacks/app" through A
    Then it answers 200
    And the answer depends on "net", whose vendorConfig is of "StackConfigVendorOpenTofu"
    And the answer's runtimeConfig lists "TF_VAR_vpc" as computed from the dependency on "net"
    Given a commit to "main" of "infra" writing the files:
      | net/main.tf | output "vpc" {\n  value = "vpc-two"\n}\n |
      | app/main.tf | variable "vpc" {\n  type = string\n}\n\noutput "seen" {\n  value = "seen ${var.vpc}"\n}\n |
    And the head of "main" of "infra" is kept as "both"
    When token "h" sends "POST /api/v1/runs/batch" with '{"stacks":[{"stack":"app","commitSha":"{both}"},{"stack":"net","commitSha":"{both}"}]}' through B
    Then it answers 200
    And the answer's batch runs name "second, secondnet"
    When token "h" sends "GET /api/v1/runs/{second}" through A
    Then it answers 200
    And the answer's commits is '["{both}"]'
    And token "h" eventually reads the run "second" in the state "FINISHED" through A
    And token "h" reads the run "second"'s PLANNING log through B, which holds "vpc: vpc-two" and not "Error"
    When token "h" sends "GET /api/v1/runs/{secondnet}" through A
    Then the answer's state is '"FINISHED"'
