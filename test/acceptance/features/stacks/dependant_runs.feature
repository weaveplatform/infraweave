@postgres @vcs
Feature: Dependant runs queue with their upstream's
  A tracked run on a stack that other stacks depend on queues a tracked
  run on each dependant at once, triggered by the stack it waits for. The
  dependant's run stays QUEUED while its upstream runs, its history noting
  the run it waits for, and both runs read the link between them. An
  upstream run that ends other than FINISHED skips its dependant's run,
  which ends SKIPPED naming the upstream's end. No worker serves the pool,
  so the upstream's run never finishes here. The accountAdmin key is space-admin on
  the account's top space.

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "chaincsr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Chain workers","space":"legacy","certificateSigningRequest":"{chaincsr}"}' through A
    And it answers 201
    And the answer's id names "chainpool"
    And a Gitea repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{chainpool}"},"manageState":false}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"App","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{chainpool}"},"manageState":false}' through B
    And it answers 201
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
    And token "h" eventually reads the stack "app" tracking the commit kept as "seed" through A
    And token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"app","dependsOnStackId":"infra"}' through A
    And it answers 201

  @op:runTrigger @op:run @case:success
  Scenario: An upstream's run queues its dependant's, which is skipped when the upstream is canceled
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{}' through A
    Then it answers 200
    And the answer's id names "upstream"
    When token "h" sends "GET /api/v1/stacks/app/runs" through B
    Then it answers 200
    And the answer's first run names "dependant"
    When token "h" sends "GET /api/v1/runs/{dependant}" through B
    Then it answers 200
    And the answer's state is '"QUEUED"'
    And the answer's triggeredBy is '"dependencies/infra"'
    And the answer's workflowId is '"{upstream}"'
    And the answer's last state transition's note starts with 'waits for run {upstream} of stack infra'
    When token "h" sends "GET /api/v1/runs/{upstream}" through A
    Then it answers 200
    And the answer's workflowId is '"{upstream}"'
    When token "h" sends "POST /api/v1/stacks/infra/runs/{upstream}/cancel" with '{}' through A
    Then it answers 200
    And token "h" eventually reads the run "dependant" in the state "SKIPPED" through B
    And the answer's last state transition's note is 'upstream run {upstream} of stack infra ended CANCELED'
