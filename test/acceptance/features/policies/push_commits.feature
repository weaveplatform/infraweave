@policy-push-commits @postgres @objectstore @github @gitlab
Feature: Native push commit collections retain completeness
  The fake provider's signed delivery uses metadata from actual Git objects.
  GitLab's documented newest-twenty limit never becomes a complete policy list.
  ref: decision 0009
  ref: decision 0012
  ref: decision 0016

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"

  Scenario Outline: <provider> projects complete commit facts and omits <omission>
    Given a "<provider>" plan-comment stack "infra" using "terraform" with labels '[]'
    And token "h" sends "POST /api/v1/policies" with '{"name":"Native commits","type":"GIT_PUSH","body":"package infraweave\npropose if { count(input.push.commits) == 2; every c in input.push.commits { c.affected_files == [\"main.tf\"]; c.hash != \"\"; c.created_at > 0; c.message != \"\"; c.author != \"\"; c.branch == \"feature\" } }\n"}' through A
    And it answers 201
    And the answer's id names "policy"
    And token "h" sends "PUT /api/v1/stacks/infra/policies/{policy}" through B
    And it answers 200
    And the event repository prepares <commits> real native commits on "feature" as "collected"
    When the event fixture pushes "native" from "seed" to "collected" on "feature" with "valid" verification through B and receives 202
    Then event delivery "native" settles with <runs> new runs
    And event delivery "native" retains <retained> native commits with omission "<omission>"

    Examples:
      | provider | commits | runs | retained | omission              |
      | GitHub   | 2       | 1    | 2        |                       |
      | GitLab   | 2       | 1    | 2        |                       |
      | GitLab   | 21      | 0    | 20       | provider-commit-limit |

  Scenario Outline: <provider> keeps a reverted native path in affected files and stack counts
    Given a "<provider>" plan-comment stack "infra" using "terraform" with labels '[]'
    And token "h" sends "POST /api/v1/policies" with '{"name":"Reverted native path","type":"GIT_PUSH","body":"package infraweave\ntrack if { input.push.affected_files == [\"main.tf\"]; input.push.affected_stacks_count == 1; count(input.push.commits) == 2 }\n"}' through A
    And it answers 201
    And the answer's id names "policy"
    And token "h" sends "PUT /api/v1/stacks/infra/policies/{policy}" through B
    And it answers 200
    And the event repository prepares a real native edit and revert on "feature" as "collected"
    When the event fixture pushes "native" from "seed" to "collected" on "feature" with "valid" verification through B and receives 202
    Then event delivery "native" settles with 1 new runs
    And event delivery "native" retains 2 native commits with omission ""

    Examples:
      | provider |
      | GitHub   |
      | GitLab   |

  @op:githubEnterpriseIntegrationPatch
  Scenario: An App that triggers a run per commit runs every commit of a push, oldest first, once
    Given a "GitHub" plan-comment stack "infra" using "terraform" with labels '[]'
    And the event fixture's integration is kept as "app"
    And token "h" sends "PATCH /api/v1/github-enterprise-integrations/{app}" with '{"triggerRunPerCommit":true}' through A
    And it answers 200
    And the event repository prepares 3 real native commits on "main" as "collected"
    And the event repository's native commits are kept as "one, two, collected"
    When the event fixture pushes "native" from "seed" to "collected" on "main" with "valid" verification through B and receives 202
    Then event delivery "native" settles with 3 new runs
    And the "TRACKED" event run on stack "infra" for commit "one" is kept as "firstRun"
    And the "TRACKED" event run on stack "infra" for commit "two" is kept as "secondRun"
    And the "TRACKED" event run on stack "infra" for commit "collected" is kept as "thirdRun"
    And the runs "firstRun, secondRun, thirdRun" were created in that order
    And the runs "firstRun, secondRun, thirdRun" report one GitHub check each on the commits "one, two, collected"
    And token "h" sends "GET /api/v1/runs/{secondRun}" through A
    And the answer's commits is '["{two}"]'
    And token "h" sends "GET /api/v1/stacks/infra" through A
    And the answer tracks the commit kept as "collected" at the branch head kept as "collected"
    When the event fixture pushes "again" from "seed" to "collected" on "main" with "valid" verification through A and receives 202
    Then event delivery "again" settles with 0 new runs
    When the event fixture pushes "branch" from "seed" to "collected" on "feature" with "valid" verification through B and receives 202
    Then event delivery "branch" settles with 3 new runs
    And the "PROPOSED" event run on stack "infra" for commit "one" is kept as "firstProposal"

  @op:run @op:runTrigger
  Scenario: A run names every commit its push bundled, and one started by hand its own
    Given a "GitHub" plan-comment stack "infra" using "terraform" with labels '[]'
    And the event repository prepares 3 real native commits on "main" as "collected"
    And the event repository's native commits are kept as "one, two, collected"
    When the event fixture pushes "native" from "seed" to "collected" on "main" with "valid" verification through B and receives 202
    Then event delivery "native" settles with 1 new runs
    And the "TRACKED" event run on stack "infra" for commit "collected" is kept as "pushed"
    When token "h" sends "GET /api/v1/runs/{pushed}" through A
    Then it answers 200
    And the answer's commits is '["{one}","{two}","{collected}"]'
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{two}"}' through B
    Then it answers 200
    And the answer's id names "manual"
    When token "h" sends "GET /api/v1/runs/{manual}" through A
    Then the answer's commits is '["{two}"]'
