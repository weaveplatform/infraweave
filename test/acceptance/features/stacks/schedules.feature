@postgres
Feature: Scheduled runs, tasks and deletes of a stack
  A stack holds scheduled runs, tasks and deletes. A run or a task fires
  on one or more five-field cron expressions in an IANA timezone, UTC when
  none is given, or once at a timestamp; a delete fires once at a
  timestamp. Each answers the next time it fires, and the stack's view
  lists them. A PUT replaces a schedule and a PATCH merges into it, each
  answering its ETag, and an If-Match of a version since changed answers
  412. A scheduled run with a custom runtime configuration needs
  RUN_TRIGGER_WITH_CUSTOM_RUNTIME_CONFIG as well. A schedule of a stack
  the caller cannot read answers as one that does not exist, and a stack's
  delete takes its schedules with it. The accountAdmin key is space-admin on the
  account's top space; the noRole key holds only the bindings a scenario
  gives it. Stack infra lives in legacy.

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A

  @op:stackScheduledRunCreate @op:stackScheduledRun @op:stackScheduledRunUpdate @op:stackScheduledRunPatch @op:stackScheduledRunDelete @op:stack @case:success
  Scenario: An admin creates, reads, replaces, patches and deletes a scheduled run
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"Nightly","cronSchedule":["0 2 * * *"]}' through A
    Then it answers 201
    And the answer's id names "run"
    And the answer's name is '"Nightly"'
    And the answer's cronSchedule is '["0 2 * * *"]'
    And the answer's timezone is '"UTC"'
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-run?id={run}" through B
    Then it answers 200
    And the answer's name is '"Nightly"'
    When token "h" sends "PUT /api/v1/stacks/infra/scheduled-runs/{run}" with '{"name":"Weekly","timestampSchedule":2000000000,"runtimeConfig":{"projectRoot":"infra"}}' through B
    Then it answers 200
    And the answer's ETag is kept as "second"
    And the answer's name is '"Weekly"'
    And the answer's nextSchedule is '2000000000'
    And the answer leaves out "cronSchedule"
    And the answer leaves out "timezone"
    When token "h" sends "PATCH /api/v1/stacks/infra/scheduled-runs/{run}" with '{"timestampSchedule":null,"cronSchedule":["30 4 * * 1"],"timezone":"Europe/London"}' if matching the ETag "second" through A
    Then it answers 200
    And the answer's name is '"Weekly"'
    And the answer's cronSchedule is '["30 4 * * 1"]'
    And the answer's timezone is '"Europe/London"'
    And the answer leaves out "timestampSchedule"
    When token "h" sends "GET /api/v1/stacks/infra" through B
    Then it answers 200
    And the answer's scheduledTasks is '[]'
    And the answer's scheduledDeletes is '[]'
    When token "h" sends "DELETE /api/v1/stacks/infra/scheduled-runs/{run}" through B
    Then it answers 200
    And the answer's name is '"Weekly"'
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-run?id={run}" through A
    Then it answers a 404 problem "not-found"

  @op:stackScheduledTaskCreate @op:stackScheduledTask @op:stackScheduledTaskUpdate @op:stackScheduledTaskPatch @op:stackScheduledTaskDelete @case:success
  Scenario: An admin creates, reads, replaces, patches and deletes a scheduled task
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-tasks" with '{"command":"terraform output","timestampSchedule":2000000000}' through B
    Then it answers 201
    And the answer's id names "task"
    And the answer's stack is '"infra"'
    And the answer's command is '"terraform output"'
    And the answer's nextSchedule is '2000000000'
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-task?id={task}" through A
    Then it answers 200
    And the answer's command is '"terraform output"'
    When token "h" sends "PUT /api/v1/stacks/infra/scheduled-tasks/{task}" with '{"command":"make","cronSchedule":["*/15 * * * *"],"timezone":"America/New_York"}' through A
    Then it answers 200
    And the answer's command is '"make"'
    And the answer's timezone is '"America/New_York"'
    When token "h" sends "PATCH /api/v1/stacks/infra/scheduled-tasks/{task}" with '{"command":"make plan"}' through B
    Then it answers 200
    And the answer's command is '"make plan"'
    And the answer's cronSchedule is '["*/15 * * * *"]'
    When token "h" sends "DELETE /api/v1/stacks/infra/scheduled-tasks/{task}" through A
    Then it answers 200
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-task?id={task}" through B
    Then it answers a 404 problem "not-found"

  @op:stackScheduledDeleteCreate @op:stackScheduledDelete @op:stackScheduledDeleteUpdate @op:stackScheduledDeletePatch @op:stackScheduledDeleteDelete @op:stackDelete @case:success
  Scenario: An admin creates, reads, replaces, patches and deletes a scheduled delete, and a stack's delete takes its schedules
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-deletes" with '{"timestampSchedule":2000000000,"shouldDeleteResources":true}' through A
    Then it answers 201
    And the answer's id names "del"
    And the answer's stack is '"infra"'
    And the answer's shouldDeleteResources is 'true'
    And the answer's nextSchedule is '2000000000'
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-delete?id={del}" through B
    Then it answers 200
    And the answer's shouldDeleteResources is 'true'
    When token "h" sends "PUT /api/v1/stacks/infra/scheduled-deletes/{del}" with '{"timestampSchedule":2000000100,"shouldDeleteResources":true}' through B
    Then it answers 200
    And the answer's nextSchedule is '2000000100'
    When token "h" sends "PATCH /api/v1/stacks/infra/scheduled-deletes/{del}" with '{"shouldDeleteResources":null}' through A
    Then it answers 200
    And the answer's shouldDeleteResources is 'false'
    And the answer's nextSchedule is '2000000100'
    When token "h" sends "DELETE /api/v1/stacks/infra/scheduled-deletes/{del}" through B
    Then it answers 200
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-deletes" with '{"timestampSchedule":2000000000,"shouldDeleteResources":false}' through A
    And the answer's id names "kept"
    And token "h" sends "POST /api/v1/stacks/infra/scheduled-tasks" with '{"command":"make","cronSchedule":["0 0 * * *"]}' through B
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then the answer's scheduledDeletes is '[{"id":"{kept}","stack":"infra","shouldDeleteResources":false,"timestampSchedule":2000000000,"nextSchedule":2000000000}]'
    When token "h" sends "DELETE /api/v1/stacks/infra" through B
    Then it answers 200
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-delete?id={kept}" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then the answer's scheduledDeletes is '[]'
    And the answer's scheduledTasks is '[]'

  @op:stackScheduledRunCreate @op:stackScheduledRun @op:stackScheduledRunUpdate @op:stackScheduledRunPatch @op:stackScheduledRunDelete @op:stackScheduledTaskCreate @op:stackScheduledTask @op:stackScheduledTaskUpdate @op:stackScheduledTaskPatch @op:stackScheduledTaskDelete @op:stackScheduledDeleteCreate @op:stackScheduledDelete @op:stackScheduledDeleteUpdate @op:stackScheduledDeletePatch @op:stackScheduledDeleteDelete @case:denial
  Scenario: A space reader reads a stack's schedules and changes none, and a caller who cannot read the stack finds none
    Given token "h" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"Nightly","cronSchedule":["0 2 * * *"]}' through A
    And the answer's id names "run"
    And token "h" sends "POST /api/v1/stacks/infra/scheduled-tasks" with '{"command":"make","cronSchedule":["0 2 * * *"]}' through A
    And the answer's id names "task"
    And token "h" sends "POST /api/v1/stacks/infra/scheduled-deletes" with '{"timestampSchedule":2000000000,"shouldDeleteResources":false}' through A
    And the answer's id names "del"
    When token "m" sends "GET /api/v1/stacks/infra/scheduled-run?id={run}" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/stacks/infra/scheduled-task?id={task}" through A
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/stacks/infra/scheduled-delete?id={del}" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "DELETE /api/v1/stacks/infra/scheduled-runs/{run}" through A
    Then it answers a 404 problem "not-found"
    Given the noRole key is space-reader on the space "legacy"
    When token "m" sends "GET /api/v1/stacks/infra/scheduled-run?id={run}" through B
    Then it answers 200
    When token "m" sends "GET /api/v1/stacks/infra/scheduled-task?id={task}" through A
    Then it answers 200
    When token "m" sends "GET /api/v1/stacks/infra/scheduled-delete?id={del}" through B
    Then it answers 200
    When token "m" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"Mine","cronSchedule":["0 2 * * *"]}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SCHEDULED_RUN_CREATE"'
    When token "m" sends "PUT /api/v1/stacks/infra/scheduled-runs/{run}" with '{"name":"Mine","cronSchedule":["0 2 * * *"]}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SCHEDULED_RUN_UPDATE"'
    When token "m" sends "PATCH /api/v1/stacks/infra/scheduled-runs/{run}" with '{"name":"Mine"}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SCHEDULED_RUN_UPDATE"'
    When token "m" sends "DELETE /api/v1/stacks/infra/scheduled-runs/{run}" through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SCHEDULED_RUN_DELETE"'
    When token "m" sends "POST /api/v1/stacks/infra/scheduled-tasks" with '{"command":"make","cronSchedule":["0 2 * * *"]}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SCHEDULED_TASK_CREATE"'
    When token "m" sends "PUT /api/v1/stacks/infra/scheduled-tasks/{task}" with '{"command":"make","cronSchedule":["0 2 * * *"]}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SCHEDULED_TASK_UPDATE"'
    When token "m" sends "PATCH /api/v1/stacks/infra/scheduled-tasks/{task}" with '{"command":"ls"}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SCHEDULED_TASK_UPDATE"'
    When token "m" sends "DELETE /api/v1/stacks/infra/scheduled-tasks/{task}" through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SCHEDULED_TASK_DELETE"'
    When token "m" sends "POST /api/v1/stacks/infra/scheduled-deletes" with '{"timestampSchedule":2000000000,"shouldDeleteResources":false}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SCHEDULED_DELETE_CREATE"'
    When token "m" sends "PUT /api/v1/stacks/infra/scheduled-deletes/{del}" with '{"timestampSchedule":2000000000,"shouldDeleteResources":true}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SCHEDULED_DELETE_UPDATE"'
    When token "m" sends "PATCH /api/v1/stacks/infra/scheduled-deletes/{del}" with '{"shouldDeleteResources":true}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SCHEDULED_DELETE_UPDATE"'
    When token "m" sends "DELETE /api/v1/stacks/infra/scheduled-deletes/{del}" through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SCHEDULED_DELETE_DELETE"'

  @op:stackScheduledRunCreate @op:stackScheduledRunUpdate @op:stackScheduledRunPatch @case:denial
  Scenario: A scheduled run with a custom runtime configuration needs RUN_TRIGGER_WITH_CUSTOM_RUNTIME_CONFIG
    Given token "h" sends "POST /api/v1/roles" with '{"name":"Schedulers","actions":["SPACE_READ","STACK_SCHEDULED_RUN_CREATE","STACK_SCHEDULED_RUN_UPDATE"]}' through B
    And the noRole key is schedulers on the space "legacy"
    When token "m" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"Mine","cronSchedule":["0 2 * * *"],"runtimeConfig":{"projectRoot":"infra"}}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"RUN_TRIGGER_WITH_CUSTOM_RUNTIME_CONFIG"'
    When token "m" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"Mine","cronSchedule":["0 2 * * *"]}' through B
    Then it answers 201
    And the answer's id names "run"
    When token "m" sends "PUT /api/v1/stacks/infra/scheduled-runs/{run}" with '{"name":"Mine","cronSchedule":["0 2 * * *"],"runtimeConfig":{"projectRoot":"infra"}}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"RUN_TRIGGER_WITH_CUSTOM_RUNTIME_CONFIG"'
    When token "m" sends "PATCH /api/v1/stacks/infra/scheduled-runs/{run}" with '{"runtimeConfig":{"projectRoot":"infra"}}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"RUN_TRIGGER_WITH_CUSTOM_RUNTIME_CONFIG"'
    When token "m" sends "PATCH /api/v1/stacks/infra/scheduled-runs/{run}" with '{"name":"Renamed"}' through A
    Then it answers 200
    When token "h" sends "PATCH /api/v1/stacks/infra/scheduled-runs/{run}" with '{"runtimeConfig":{"projectRoot":"infra","environment":[{"key":"TOKEN","value":"never-echo"}]}}' through B
    Then it answers 200
    And the answer leaves out "never-echo"
    When token "m" sends "PATCH /api/v1/stacks/infra/scheduled-runs/{run}" with '{"name":"Kept"}' through A
    Then it answers 200
    And the answer's name is '"Kept"'
    And the answer leaves out "never-echo"

  @op:stackScheduledRunCreate @op:stackScheduledTaskCreate @op:stackScheduledDeleteCreate @op:stackScheduledRunUpdate @op:stackScheduledTaskUpdate @op:stackScheduledDeleteUpdate @case:failure
  Scenario: A cron expression or a timezone that does not parse, or a schedule that is both or neither, is refused at its field
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"x","cronSchedule":["0 0 * * *","@daily"]}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/cronSchedule/1" as "format"
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"x","cronSchedule":["0 0 * * MON"]}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/cronSchedule/0" as "format"
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-tasks" with '{"command":"make","cronSchedule":["0 0 30 2 *"]}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/cronSchedule/0" as "format"
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-tasks" with '{"command":"make","cronSchedule":["0 0 * * *"],"timezone":"PST"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/timezone" as "format"
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"x","cronSchedule":["0 0 * * *"],"timestampSchedule":2000000000}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/timestampSchedule" as "rule"
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-tasks" with '{"command":"make"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/cronSchedule" as "required"
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-tasks" with '{"command":"make","timestampSchedule":2000000000,"timezone":"UTC"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/timezone" as "rule"
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-deletes" with '{"timestampSchedule":2000000000,"shouldDeleteResources":false,"timezone":"UTC"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/timezone" as "rule"
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"x","cronSchedule":["0 0 * * *"],"timezone":"CET"}' through A
    Then it answers 201
    And the answer's id names "run"
    When token "h" sends "PUT /api/v1/stacks/infra/scheduled-runs/{run}" with '{"name":"x","cronSchedule":["0 0 * * *"],"timezone":"Local"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/timezone" as "format"
    When token "h" sends "PUT /api/v1/stacks/infra/scheduled-tasks/{run}" with '{"command":"make","cronSchedule":["0 0 * * *"]}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "PUT /api/v1/stacks/infra/scheduled-deletes/01JBQ6Q4V2ZK5Y3W8N7M6P5R4T" with '{"timestampSchedule":2000000000,"shouldDeleteResources":false}' through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/stacks/missing/scheduled-deletes" with '{"timestampSchedule":2000000000,"shouldDeleteResources":false}' through A
    Then it answers a 404 problem "not-found"

  @op:stackScheduledRun @op:stackScheduledRunPatch @op:stackScheduledRunDelete @op:stackScheduledTask @op:stackScheduledTaskPatch @op:stackScheduledTaskDelete @op:stackScheduledDelete @op:stackScheduledDeletePatch @op:stackScheduledDeleteDelete @case:failure
  Scenario: An If-Match of a version since changed answers 412, and a schedule of another kind or stack is not found
    Given token "h" sends "POST /api/v1/stacks/infra/scheduled-tasks" with '{"command":"make","timestampSchedule":2000000000}' through A
    And the answer's id names "task"
    And token "h" sends "POST /api/v1/stacks/infra/scheduled-deletes" with '{"timestampSchedule":2000000000,"shouldDeleteResources":false}' through A
    And the answer's id names "del"
    And token "h" sends "PATCH /api/v1/stacks/infra/scheduled-tasks/{task}" with '{"command":"make plan"}' through B
    And the answer's ETag is kept as "first"
    When token "h" sends "PATCH /api/v1/stacks/infra/scheduled-tasks/{task}" with '{"command":"make apply"}' if matching the ETag "first" through A
    Then it answers 200
    When token "h" sends "PATCH /api/v1/stacks/infra/scheduled-tasks/{task}" with '{"command":"ls"}' if matching the ETag "first" through B
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "DELETE /api/v1/stacks/infra/scheduled-tasks/{task}" if matching the ETag "first" through A
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "PATCH /api/v1/stacks/infra/scheduled-deletes/{del}" with '{"timestampSchedule":"soon"}' through B
    Then it answers a 400 problem "invalid-request"
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-run?id={task}" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "PATCH /api/v1/stacks/infra/scheduled-runs/{del}" with '{"name":"x"}' through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/stacks/infra/scheduled-runs/{task}" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-task?id={del}" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-delete?id=nope" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/stacks/infra/scheduled-deletes/{task}" through B
    Then it answers a 404 problem "not-found"
