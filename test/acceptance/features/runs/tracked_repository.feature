@postgres @vcs
Feature: A run of a tracked repository
  A stack tracks the head of its branch in a Git repository the server
  reaches. A run triggered on the tracked commit is queued with that
  commit, reads as itself by its ID, and cancels while it waits. A task
  queued first takes the stack's run lock and no pool takes the task, so
  the tracked run stays QUEUED behind it.
  ref: decision 0008

  @op:runTrigger @op:run @op:runCancel @case:success @target:deployed
  Scenario: An account admin queues a run on the tracked commit, reads it and cancels it
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a Gitea repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{space}"},"manageState":false}' through A
    And it answers 201
    And token "h" eventually reads the stack "{prefix}infra" tracking the commit kept as "seed" through B
    And token "h" sends "POST /api/v1/stacks/{prefix}infra/tasks" with '{"command":"terraform output"}' through A
    And it answers 201
    And the answer's id names "holder"
    And token "h" eventually reads the run "holder" in the state "READY" through B
    When token "h" sends "POST /api/v1/stacks/{prefix}infra/runs" with '{"commitSha":"{seed}"}' through A
    Then it answers 200
    And the answer's state is '"QUEUED"'
    And the answer's id names "run"
    When token "h" sends "GET /api/v1/runs/{run}" through B
    Then it answers 200
    And the answer's state is '"QUEUED"'
    When token "h" sends "POST /api/v1/stacks/{prefix}infra/runs/{run}/cancel" with '{}' through A
    Then it answers 200
    And the answer's state is '"CANCELED"'
