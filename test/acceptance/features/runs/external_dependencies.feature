@policy-push @postgres @objectstore @github
Feature: Runs wait on the external dependencies their push policy names
  A push policy's external_dependency names reach the runs it creates, each
  PENDING. A run waits in QUEUED until every one is FINISHED or SKIPPED, and
  one FAILED fails it with a note naming the dependency. One mark resolves
  every run of the account that carries the ID, and needs SPACE_WRITE in the
  space of each one's stack. An ID no run carries is marked too, and once an
  ID is completed every later mark is refused. The accountAdmin key is space-admin
  on the account's top space; the noRole key holds only the bindings a
  scenario gives it.
  ref: decision 0008
  ref: decision 0009
  ref: capture C168

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a "GitHub" plan-comment stack "infra" using "terraform" with labels '[]'
    And token "h" sends "POST /api/v1/policies" with '{"name":"Wait for CI","type":"GIT_PUSH","body":"package infraweave\ntrack := true\nexternal_dependency contains \"ci-build\"\nexternal_dependency contains \"ci-tests\"\n"}' through A
    And it answers 201
    And the answer's id names "policy"
    And token "h" sends "PUT /api/v1/stacks/infra/policies/{policy}" through B
    And it answers 200
    And the event repository commits "pushed" on "main"
    And the event fixture pushes "push" from "seed" to "pushed" on "main" with "valid" verification through A and receives 202
    And event delivery "push" settles with 1 new runs
    And the "TRACKED" event run on stack "infra" for commit "pushed" is kept as "run"

  @op:runExternalDependencyMarkAsCompleted @op:run @case:success
  Scenario: The run waits until both dependencies are done, a skipped one counting as done
    Given token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through B
    And it answers 200
    And the answer's id names "probe"
    And token "h" eventually reads the run "probe" in the state "READY" through A
    When token "h" sends "GET /api/v1/runs/{run}" through B
    Then the answer's state is '"QUEUED"'
    And the answer's external dependencies are "ci-build:PENDING,ci-tests:PENDING"
    When token "h" sends "POST /api/v1/run-external-dependencies/ci-build/complete" with '{"status":"FINISHED"}' through A
    Then it answers 200
    And the answer's phantom is 'false'
    And the answer's status is '"FINISHED"'
    When token "h" sends "GET /api/v1/runs/{run}" through B
    Then the answer's state is '"QUEUED"'
    And the answer's external dependencies are "ci-build:FINISHED,ci-tests:PENDING"
    When token "h" sends "POST /api/v1/run-external-dependencies/ci-tests/complete" with '{"status":"SKIPPED"}' through B
    Then it answers 200
    And token "h" eventually reads the run "run" in the state "READY" through A
    And the answer's external dependencies are "ci-build:FINISHED,ci-tests:SKIPPED"
    And the accountAdmin account's audit trail holds by the accountAdmin key:
      | action                           | of        | times |
      | run.complete_external_dependency | RUN {run} | 2     |

  @op:runExternalDependencyMarkAsCompleted @case:failure
  Scenario: A failed dependency fails the run with a note naming it, and a completed one takes no other mark
    When token "h" sends "POST /api/v1/run-external-dependencies/ci-tests/complete" with '{"status":"FAILED"}' through A
    Then it answers 200
    And token "h" eventually reads the run "run" in the state "FAILED" through B
    And the answer's last state transition's note is 'external dependency "ci-tests" failed'
    And the answer's external dependencies are "ci-build:PENDING,ci-tests:FAILED"
    When token "h" sends "POST /api/v1/run-external-dependencies/ci-tests/complete" with '{"status":"FINISHED"}' through B
    Then it answers a 409 problem "invalid-state"
    When token "h" sends "POST /api/v1/run-external-dependencies/ci-tests/complete" with '{"status":"FAILED"}' through A
    Then it answers a 409 problem "invalid-state"
    When token "h" sends "POST /api/v1/run-external-dependencies/ci-build/complete" with '{"status":"DONE"}' through B
    Then it answers a 400 problem "invalid-request"

  @op:runExternalDependencyMarkAsCompleted @case:success
  Scenario: An ID no run carries is marked and keeps its mark
    When token "h" sends "POST /api/v1/run-external-dependencies/release-gate/complete" with '{"status":"PENDING"}' through A
    Then it answers 200
    And the answer's phantom is 'true'
    And the answer's status is '"PENDING"'
    When token "h" sends "POST /api/v1/run-external-dependencies/release-gate/complete" with '{"status":"FINISHED"}' through B
    Then it answers 200
    And the answer's phantom is 'true'
    When token "h" sends "POST /api/v1/run-external-dependencies/release-gate/complete" with '{"status":"FINISHED"}' through A
    Then it answers a 409 problem "invalid-state"
    And the accountAdmin account's audit trail holds by the accountAdmin key:
      | action                           | of               | times |
      | run.complete_external_dependency | RUN release-gate | 2     |

  @op:runExternalDependencyMarkAsCompleted @case:denial
  Scenario: A caller without write access to a carrying run's space is refused and nothing changes
    Given the noRole key is exchanged through A for token "m"
    And the noRole key is space-writer on the space "legacy"
    When token "m" sends "POST /api/v1/run-external-dependencies/ci-build/complete" with '{"status":"FINISHED"}' through B
    Then it answers a 403 problem "forbidden"
    When token "h" sends "GET /api/v1/runs/{run}" through A
    Then the answer's state is '"QUEUED"'
    And the answer's external dependencies are "ci-build:PENDING,ci-tests:PENDING"
    When token "h" sends "POST /api/v1/run-external-dependencies/ci-build/complete" with '{"status":"FINISHED"}' through B
    Then it answers 200
