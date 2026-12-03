@postgres
Feature: Schedules of a stack on the public worker pool
  A stack that names no worker pool, on an installation whose public pool
  is enabled, runs on the public pool. Its schedules are accepted and
  stored like any other stack's; timed firings run on private pools alone,
  so they wait for the stack to select one.

  Background:
    Given two infraweave servers, A and B, on one database, with an operator key and the settings '{"worker":{"public_pool":{"enabled":true}}}'
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A

  @op:stackScheduledRunCreate @op:stackScheduledTaskCreate @op:stackScheduledDeleteCreate @op:stack @case:success
  Scenario: A schedule on a public-pool stack is accepted
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"Nightly","cronSchedule":["0 2 * * *"],"timezone":"Europe/London"}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-tasks" with '{"command":"make","timestampSchedule":2000000000}' through B
    Then it answers 201
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-deletes" with '{"timestampSchedule":2000000000,"shouldDeleteResources":false}' through A
    Then it answers 201
    And the answer's id names "del"
    When token "h" sends "GET /api/v1/stacks/infra" through B
    Then it answers 200
    And the answer's scheduledDeletes is '[{"id":"{del}","stack":"infra","shouldDeleteResources":false,"timestampSchedule":2000000000,"nextSchedule":2000000000}]'
