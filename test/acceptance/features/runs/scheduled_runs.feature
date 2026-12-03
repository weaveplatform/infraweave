@postgres @vcs
Feature: Scheduled runs, tasks and deletes fire once per scheduled time
  Every server ticks the scheduler: each tick locks the schedules that are
  due, enqueues one schedules.fire job per schedule and fire time, keyed by
  both, and moves each schedule to its next time, so two servers on one
  database fire each scheduled time once. A scheduled run creates a TRACKED
  run on the stack's tracked commit with its custom runtime configuration,
  a scheduled task a TASK of its command, and a scheduled delete deletes
  the stack, through its destroy run when it destroys resources; each run
  is triggered by schedule/<id>. A fired timestamp fires no more. A stack
  on the public worker pool keeps its schedules, which create nothing
  until it selects a private pool. A scheduled delete of a stack other
  stacks depend on deletes nothing and is postponed 15 minutes at each
  pass, as one on the public pool is, until its dependants are gone. An organization whose tier lacks
  scheduling fires nothing, and after an upgrade fires from the next time
  on, catching nothing up. A schedule "falls due" when its next fire time
  is set to now, so a scenario reaches a cron time without waiting for it.
  The accountAdmin key is space-admin on the account's top space. Stacks infra and
  web run on the private pool "pool", which no launcher serves, so their
  runs wait; stack pub selects the public pool.
  ref: decision 0011
  ref: decision 0021

  Background:
    Given two infraweave servers, A and B, on one database, with an operator key and the settings '{"worker":{"public_pool":{"enabled":true}}}'
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Gitea repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A

  @op:stackScheduledRunCreate @op:stackScheduledTaskCreate @op:stackScheduledRun @case:success
  Scenario: A cron run, a timestamp run and a task each fire once per scheduled time across two servers
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"Nightly","cronSchedule":["0 0 1 1 *"],"runtimeConfig":{"projectRoot":"infra","environment":[{"key":"STAGE","value":"scheduled-secret"}]}}' through A
    Then it answers 201
    And the answer's id names "cron"
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-runs" with '{"name":"Once","timestampSchedule":1000000000}' through B
    Then it answers 201
    And the answer's id names "once"
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-tasks" with '{"command":"terraform output -json","timestampSchedule":1000000000}' through A
    Then it answers 201
    And the answer's id names "task"
    And the schedule "once" eventually fired 1 time
    And the schedule "once" created 1 run
    And the schedule "task" eventually fired 1 time
    And the schedule "task" created 1 run
    When the schedule "cron" falls due
    Then the schedule "cron" eventually fired 1 time
    And the schedule "cron" created 1 run
    When the schedule "cron" falls due
    Then the schedule "cron" eventually fired 2 times
    And the schedule "cron" created 2 runs
    And the schedule "cron"'s latest run names "nightly"
    When token "h" sends "GET /api/v1/runs/{nightly}" through B
    Then it answers 200
    And the answer's type is '"TRACKED"'
    And the answer's triggeredBy is '"schedule/{cron}"'
    And the answer's commits is '["{seed}"]'
    And the answer's custom runtime configuration includes '{"projectRoot":"infra"}'
    And neither the answer nor a server's log names "scheduled-secret"
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-run?id={cron}" through A
    Then it answers 200
    And the answer's nextSchedule is the first time after now of '0 0 1 1 *' in "UTC"
    Given the schedule "once"'s latest run names "oncerun"
    When token "h" sends "GET /api/v1/runs/{oncerun}" through A
    Then the answer's type is '"TRACKED"'
    And the answer's triggeredBy is '"schedule/{once}"'
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-run?id={once}" through B
    Then it answers 200
    And the answer leaves out "nextSchedule"
    Given the schedule "task"'s latest run names "taskrun"
    When token "h" sends "GET /api/v1/runs/{taskrun}" through B
    Then the answer's type is '"TASK"'
    And the answer's command is '"terraform output -json"'
    And the answer's triggeredBy is '"schedule/{task}"'
    And the answer's commits is '["{seed}"]'

  @op:stackScheduledDeleteCreate @op:stack @case:success
  Scenario: A scheduled delete deletes its stack, keeping its resources or destroying them first
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Web","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through A
    And token "h" eventually reads the stack "web" tracking the commit kept as "seed" through B
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-deletes" with '{"timestampSchedule":1000000000,"shouldDeleteResources":false}' through A
    Then it answers 201
    And the answer's id names "keep"
    And the schedule "keep" eventually fired 1 time
    And the schedule "keep" created 0 runs
    When token "h" sends "GET /api/v1/stacks/infra" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/stacks/web/scheduled-deletes" with '{"timestampSchedule":1000000000,"shouldDeleteResources":true}' through B
    Then it answers 201
    And the answer's id names "destroy"
    And the schedule "destroy" eventually fired 1 time
    And the schedule "destroy" created 1 run
    And the schedule "destroy"'s latest run names "destroyrun"
    When token "h" sends "GET /api/v1/runs/{destroyrun}" through A
    Then it answers 200
    And the answer's type is '"DESTROY"'
    And the answer's triggeredBy is '"schedule/{destroy}"'
    When token "h" sends "GET /api/v1/stacks/web" through B
    Then it answers 200
    And the answer's deleting is 'true'
    And the answer's scheduledDeletes is '[{"id":"{destroy}","stack":"web","shouldDeleteResources":true,"timestampSchedule":1000000000}]'

  @op:stackScheduledDeleteCreate @op:stackDependencyDelete @case:failure
  Scenario: A scheduled delete of a stack other stacks depend on deletes nothing and fires again once its dependency is deleted
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Web","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through A
    And token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"web","dependsOnStackId":"infra"}' through B
    And it answers 201
    And the answer's id names "dep"
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-deletes" with '{"timestampSchedule":1000000000,"shouldDeleteResources":true}' through A
    Then it answers 201
    And the answer's id names "del"
    And the schedule "del" eventually fired 1 time
    And the schedule "del" created 0 runs
    And a server logged "Stacks depend on infra: web"
    When token "h" sends "GET /api/v1/stacks/infra" through B
    Then it answers 200
    And the answer's deleting is 'false'
    When token "h" sends "GET /api/v1/stacks/infra/scheduled-delete?id={del}" through A
    Then it answers 200
    And the answer's nextSchedule is postponed 15 minutes
    When token "h" sends "DELETE /api/v1/stack-dependencies/{dep}" through B
    Then it answers 200
    When the schedule "del" falls due
    Then the schedule "del" eventually fired 2 times
    And the schedule "del" created 1 run
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then it answers 200
    And the answer's deleting is 'true'

  @op:stackScheduledTaskCreate @op:stackScheduledDeleteCreate @op:stackUpdate @case:success
  Scenario: A public-pool stack's schedules create nothing until it selects a private pool
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Pub","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy"},"manageState":false}' through A
    And token "h" eventually reads the stack "pub" tracking the commit kept as "seed" through B
    When token "h" sends "POST /api/v1/stacks/pub/scheduled-tasks" with '{"command":"make","cronSchedule":["0 0 1 1 *"]}' through A
    Then it answers 201
    And the answer's id names "yearly"
    When token "h" sends "POST /api/v1/stacks/pub/scheduled-deletes" with '{"timestampSchedule":1000000000,"shouldDeleteResources":false}' through B
    Then it answers 201
    And the answer's id names "del"
    When the schedule "yearly" falls due
    Then the schedule "yearly" eventually fired 1 time
    And the schedule "yearly" created 0 runs
    And the schedule "del" eventually fired 1 time
    And a server logged "scheduled fire created nothing"
    When token "h" sends "GET /api/v1/stacks/pub" through A
    Then it answers 200
    And the answer's deleting is 'false'
    When token "h" sends "GET /api/v1/stacks/pub/scheduled-delete?id={del}" through B
    Then it answers 200
    And the answer's nextSchedule is postponed 15 minutes
    When token "h" sends "GET /api/v1/stacks/pub/scheduled-task?id={yearly}" through A
    Then the answer's nextSchedule is the first time after now of '0 0 1 1 *' in "UTC"
    When token "h" sends "PUT /api/v1/stacks/pub" with '{"name":"Pub","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"}' through B
    Then it answers 200
    When the schedule "yearly" falls due
    Then the schedule "yearly" eventually fired 2 times
    And the schedule "yearly" created 1 run

  @op:stackScheduledTaskCreate @case:success
  Scenario: A downgraded organization's schedules fire nothing, and fire again from the next time after an upgrade
    When token "h" sends "POST /api/v1/stacks/infra/scheduled-tasks" with '{"command":"make","cronSchedule":["0 0 1 1 *"]}' through A
    Then it answers 201
    And the answer's id names "yearly"
    When token "op" gives the accountAdmin organization the tier "Starter" through B
    And token "op" turns billing on through A
    Then "GET /api/v1/stacks/infra/scheduled-task?id=01JBQ6Q4V2ZK5Y3W8N7M6P5R4T" through A with token "h" eventually answers a 403 problem "feature-not-in-tier"
    And "GET /api/v1/stacks/infra/scheduled-task?id=01JBQ6Q4V2ZK5Y3W8N7M6P5R4T" through B with token "h" eventually answers a 403 problem "feature-not-in-tier"
    When the schedule "yearly" falls due
    Then the schedule "yearly" eventually fired 1 time
    And the schedule "yearly" created 0 runs
    And a server logged "job skipped: feature outside the account's entitlement"
    When token "op" gives the accountAdmin organization the tier "Business" through A
    Then "GET /api/v1/stacks/infra/scheduled-task?id=01JBQ6Q4V2ZK5Y3W8N7M6P5R4T" through A with token "h" eventually answers a 404 problem "not-found"
    And "GET /api/v1/stacks/infra/scheduled-task?id=01JBQ6Q4V2ZK5Y3W8N7M6P5R4T" through B with token "h" eventually answers a 404 problem "not-found"
    And the schedule "yearly" created 0 runs
    When the schedule "yearly" falls due
    Then the schedule "yearly" eventually fired 2 times
    And the schedule "yearly" created 1 run
