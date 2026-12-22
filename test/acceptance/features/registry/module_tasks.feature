@postgres @vcs
Feature: A task runs a command in a module's workspace
  A module takes tasks as a stack does: a task on a module's ID is a TASK
  run of one command on the commit the module tracks, the head of its
  branch when its source was last written, and its run answers the module
  as its stack. A space writer creates a module's tasks; a space reader is
  refused TASK_CREATE. A blank command and a module that does not exist
  are refused. The accountAdmin key is space-admin on the account's top
  space; the noRole key holds only the bindings a scenario gives it. The
  module terraform-aws-vpc lives in team and tracks the branch main of
  its raw Git repository.
  ref: decision 0008
  ref: report 15

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "terraform-aws-vpc" is kept as "seed"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{team}" through A

  @op:taskCreate @case:success
  Scenario: A writer runs a task on a module
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/tasks" with '{"command":"echo hi","skipInitialization":true}' through B
    Then it answers 201
    And the answer's type is '"TASK"'
    And the answer's state is '"QUEUED"'
    And the answer's stackId is '"terraform-aws-vpc"'
    And the answer's command is '"echo hi"'
    And the answer's commit hash is "{seed}"
    Given a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "infraseed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}"},"manageState":false}' through A
    And token "h" eventually reads the stack "infra" tracking the commit kept as "infraseed" through B
    When token "h" sends "POST /api/v1/stacks/infra/tasks" with '{"command":"echo hi","skipInitialization":true}' through A
    Then it answers 201
    And the answer's type is '"TASK"'
    And the answer's state is '"QUEUED"'
    And the answer's stackId is '"infra"'
    And the answer's command is '"echo hi"'
    And the answer's commits is '["{infraseed}"]'

  @op:taskCreate @case:denial
  Scenario: A space reader cannot run a task on a module
    Given the noRole key is space-reader on the space "{team}"
    When token "m" sends "POST /api/v1/stacks/terraform-aws-vpc/tasks" with '{"command":"echo hi"}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TASK_CREATE"'
    Given the noRole key is space-writer on the space "{team}"
    When token "m" sends "POST /api/v1/stacks/terraform-aws-vpc/tasks" with '{"command":"echo hi"}' through B
    Then it answers 201
    And the answer's stackId is '"terraform-aws-vpc"'

  @op:taskCreate @case:failure
  Scenario: A task on a module needs a command and a module that exists
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/tasks" with '{"command":"   "}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/command" as "required"
    When token "h" sends "POST /api/v1/stacks/absent/tasks" with '{"command":"echo hi"}' through B
    Then it answers a 404 problem "not-found"
