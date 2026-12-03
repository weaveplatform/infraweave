@postgres @vcs
Feature: A schedule missed while no scheduler ran fires once
  A schedule whose due times pass while every server is stopped is still
  due when a server starts: its next fire time is the earliest it missed.
  The first tick fires it once, at that time, and moves it to its first
  time after now, so the times it missed are coalesced into one run and
  none is caught up. The scenario stops both servers, sets each
  schedule's next fire time to 1 January 2024, so the yearly times of
  2024, 2025 and 2026 pass unfired, and starts them again. The accountAdmin key is
  space-admin on the account's top space; stack infra runs on the private
  pool "pool", which no launcher serves, so its runs wait.
  ref: decision 0011

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Gitea repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A

  @op:stackScheduledRunCreate @op:stackScheduledTaskCreate @op:stackScheduledRun @op:stackScheduledTask @case:success
  Scenario: Schedules missed across three yearly times fire once after a restart and move to the next year
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"Yearly","cronSchedule":["0 0 1 1 *"]}' through A
    Then it answers 201
    And the answer's id names "run"
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-tasks" with '{"command":"make","cronSchedule":["0 0 1 1 *"],"timezone":"Europe/London"}' through B
    Then it answers 201
    And the answer's id names "task"
    When servers A and B stop
    And the schedule "run" was due at "2024-01-01T00:00:00Z" while no server ran
    And the schedule "task" was due at "2024-01-01T00:00:00Z" while no server ran
    And servers A and B start again
    Then the schedule "run" eventually fired 1 time
    And the schedule "run" created 1 run
    And the schedule "task" eventually fired 1 time
    And the schedule "task" created 1 run
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-run?id={run}" through A
    Then it answers 200
    And the answer's nextSchedule is the first time after now of '0 0 1 1 *' in "UTC"
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-task?id={task}" through B
    Then it answers 200
    And the answer's nextSchedule is the first time after now of '0 0 1 1 *' in "Europe/London"
