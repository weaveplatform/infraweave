@postgres @vcs
Feature: A tracked run reads the deployment's Git repository
  A stack tracks the commit of its configured branch. Its run reads the
  same commit from the repository the server can reach.
  ref: decision 0008

  @op:runTrigger @op:run @op:runCancel @case:success @target:deployed
  Scenario: An account admin queues and cancels a run on the tracked commit
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a Gitea repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{space}"},"manageState":false}' through A
    And it answers 201
    And token "h" eventually reads the stack "{prefix}infra" tracking the commit kept as "seed" through B
    When token "h" sends "POST /api/v1/stacks/{prefix}infra/runs" with '{"commitSha":"{seed}"}' through A
    Then it answers 200
    And the answer's state is '"QUEUED"'
    And the answer's id names "run"
    When token "h" sends "GET /api/v1/stacks/{prefix}infra/runs/{run}" through B
    Then it answers 200
    And the answer's commits is '["{seed}"]'
    When token "h" sends "POST /api/v1/stacks/{prefix}infra/runs/{run}/cancel" with '{}' through A
    Then it answers 200
    And the answer's state is '"CANCELED"'
