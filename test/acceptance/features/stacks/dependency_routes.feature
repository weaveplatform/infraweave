@postgres
Feature: Stack dependencies
  A stack depends on other stacks, and each dependency maps outputs of
  the stack it depends on to inputs of the dependant through references.
  The dependencies of an account form an acyclic graph: a dependency that
  would close a cycle is refused naming the cycle, and a batch holding one
  stores nothing. A stack that other stacks depend on is not deleted; a
  stack deleted takes its dependencies with it. Creating, changing or
  deleting a dependency needs SPACE_ADMIN or STACK_DEPENDENCIES_MANAGE on
  the dependant's space, changing its references SPACE_ADMIN or
  STACK_DEPENDENCIES_REFERENCES_MANAGE there, and both a readable stack it
  depends on, so a space writer
  of the dependant changes none, and an admin of the upstream's space
  alone makes no stack it only reads depend on its own; a stack the caller
  cannot read answers as one that does not exist. The accountAdmin key is
  space-admin on the account's top space; the noRole key holds only the
  bindings a scenario gives it.
  ref: decision 0007

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"App","repository":"app","branch":"main","space":"legacy"},"manageState":false}' through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Net","repository":"net","branch":"main","space":"legacy"},"manageState":false}' through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Base","repository":"base","branch":"main","space":"legacy"},"manageState":false}' through A

  @op:stackDependencyCreate @op:stackDependenciesCreateInBatch @op:stackDependency @op:stackDependencyUpdate @op:stackDependencyPatch @op:stackDependencyDelete @case:success
  Scenario: A chain of dependencies is created, read, changed and deleted
    When token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"app","dependsOnStackId":"net"}' through A
    Then it answers 201
    And the answer's id names "appnet"
    And the answer's triggerAlways is 'false'
    And the answer's references is '[]'
    When token "h" sends "POST /api/v1/stack-dependencies/batch" with '{"dependencies":[{"stackId":"net","dependsOnStackId":"base","triggerAlways":true}]}' through B
    Then it answers 201
    When token "h" sends "GET /api/v1/stacks/app/dependency?dependsOnStackId=net" through B
    Then it answers 200
    And the answer's id is '"{appnet}"'
    When token "h" sends "GET /api/v1/stacks/net/dependency?id={appnet}" through A
    Then it answers 200
    And the answer's referenceCount is '0'
    When token "h" sends "PUT /api/v1/stack-dependencies/{appnet}" with '{"triggerAlways":true}' through B
    Then it answers 200
    And the answer's triggerAlways is 'true'
    And the answer's ETag is kept as "first"
    When token "h" sends "PATCH /api/v1/stack-dependencies/{appnet}" with '{"triggerAlways":false}' if matching the ETag "first" through B
    Then it answers 200
    And the answer's triggerAlways is 'false'
    When token "h" sends "DELETE /api/v1/stack-dependencies/{appnet}" through B
    Then it answers 200
    And the accountAdmin account's audit trail holds "stack_dependency.delete"
    When token "h" sends "GET /api/v1/stacks/app/dependency?dependsOnStackId=net" through A
    Then it answers a 404 problem "not-found"

  @op:stackDependencyCreate @op:stackDependenciesCreateInBatch @op:stackDelete @case:failure
  Scenario: A dependency that closes a cycle is refused, and a depended-on stack is not deleted
    Given token "h" sends "POST /api/v1/stack-dependencies/batch" with '{"dependencies":[{"stackId":"app","dependsOnStackId":"net"},{"stackId":"net","dependsOnStackId":"base"}]}' through A
    When token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"base","dependsOnStackId":"app"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/dependsOnStackId"
    And the problem's detail names "base → app → net → base"
    When token "h" sends "POST /api/v1/stack-dependencies/batch" with '{"dependencies":[{"stackId":"base","dependsOnStackId":"other"}]}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Edge","repository":"edge","branch":"main","space":"legacy"},"manageState":false}' through A
    And token "h" sends "POST /api/v1/stack-dependencies/batch" with '{"dependencies":[{"stackId":"edge","dependsOnStackId":"app"},{"stackId":"base","dependsOnStackId":"edge"}]}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/dependencies/1/dependsOnStackId"
    When token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"edge","dependsOnStackId":"app"}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"app","dependsOnStackId":"net"}' through B
    Then it answers a 409 problem "already-exists"
    When token "h" sends "DELETE /api/v1/stacks/net" through A
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names "app"
    When token "h" sends "DELETE /api/v1/stacks/edge" through B
    Then it answers 200
    When token "h" sends "DELETE /api/v1/stacks/app" through A
    Then it answers 200
    When token "h" sends "DELETE /api/v1/stacks/net" through B
    Then it answers 200

  @op:stackDependency @op:stackDependencyUpdate @op:stackDependencyPatch @op:stackDependencyDelete @case:failure
  Scenario: A missing or stale dependency is refused
    Given token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"app","dependsOnStackId":"net"}' through A
    And the answer's id names "appnet"
    And token "h" sends "PUT /api/v1/stack-dependencies/{appnet}" with '{"triggerAlways":false}' through A
    And the answer's ETag is kept as "first"
    When token "h" sends "GET /api/v1/stacks/app/dependency" through B
    Then it answers a 422 problem "validation-failed"
    When token "h" sends "GET /api/v1/stacks/app/dependency?dependsOnStackId=base" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "PUT /api/v1/stack-dependencies/01M8SHENKJMW5KGWWN4KT7CJTH" with '{"triggerAlways":true}' through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "PATCH /api/v1/stack-dependencies/{appnet}" with '{"triggerAlways":"yes"}' through A
    Then it answers a 400 problem "invalid-request"
    When token "h" sends "PATCH /api/v1/stack-dependencies/{appnet}" with '{"triggerAlways":true}' through B
    Then it answers 200
    When token "h" sends "DELETE /api/v1/stack-dependencies/{appnet}" if matching the ETag "first" through A
    Then it answers a 412 problem "precondition-failed"

  @op:stackDependencyCreate @op:stackDependenciesCreateInBatch @op:stackDependency @op:stackDependencyUpdate @op:stackDependencyPatch @op:stackDependencyDelete @case:denial
  Scenario: A space reader reads dependencies of its spaces and changes none
    Given token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"app","dependsOnStackId":"net"}' through A
    And the answer's id names "appnet"
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "GET /api/v1/stacks/app/dependency?id={appnet}" through B
    Then it answers 200
    When token "m" sends "POST /api/v1/stack-dependencies" with '{"stackId":"net","dependsOnStackId":"base"}' through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "POST /api/v1/stack-dependencies/batch" with '{"dependencies":[{"stackId":"net","dependsOnStackId":"base"}]}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "PUT /api/v1/stack-dependencies/{appnet}" with '{"triggerAlways":true}' through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "PATCH /api/v1/stack-dependencies/{appnet}" with '{"triggerAlways":true}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "DELETE /api/v1/stack-dependencies/{appnet}" through A
    Then it answers a 403 problem "forbidden"

  @op:stackDependencyCreate @op:stackDependenciesCreateInBatch @op:stackDependencyUpdate @op:stackDependencyPatch @op:stackDependencyDelete @op:stackDependenciesAddReference @op:stackDependenciesAddReferences @op:stackDependenciesUpdateReference @op:stackDependenciesUpdateReferences @op:stackDependenciesDeleteReference @op:stackDependenciesDeleteReferences @case:denial
  Scenario: A space writer of the dependant changes no dependency and no reference
    Given token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"app","dependsOnStackId":"net"}' through A
    And the answer's id names "appnet"
    And token "h" sends "POST /api/v1/stack-dependencies/{appnet}/references" with '{"outputName":"vpc_id","inputName":"VPC"}' through B
    And the answer's id names "vpc"
    And the noRole key is space-writer on the space "legacy"
    When token "m" sends "POST /api/v1/stack-dependencies" with '{"stackId":"net","dependsOnStackId":"base"}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"SPACE_ADMIN"'
    When token "m" sends "POST /api/v1/stack-dependencies/batch" with '{"dependencies":[{"stackId":"net","dependsOnStackId":"base"}]}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "PUT /api/v1/stack-dependencies/{appnet}" with '{"triggerAlways":true}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"SPACE_ADMIN"'
    When token "m" sends "PATCH /api/v1/stack-dependencies/{appnet}" with '{"triggerAlways":true}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "DELETE /api/v1/stack-dependencies/{appnet}" through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "POST /api/v1/stack-dependencies/{appnet}/references" with '{"outputName":"x","inputName":"X"}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "POST /api/v1/stack-dependencies/{appnet}/references/batch" with '{"references":[{"outputName":"x","inputName":"X"}]}' through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "PUT /api/v1/stack-dependency-references/{vpc}" with '{"outputName":"x","inputName":"X"}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "PUT /api/v1/stack-dependency-references" with '{"references":[{"id":"{vpc}","outputName":"x","inputName":"X"}]}' through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "DELETE /api/v1/stack-dependency-references/{vpc}" through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "DELETE /api/v1/stack-dependency-references?ids={vpc}" through A
    Then it answers a 403 problem "forbidden"
    When token "h" sends "GET /api/v1/stacks/app/dependency?id={appnet}" through B
    Then the answer's triggerAlways is 'false'
    And the answer's referenceCount is '1'

  @op:stackDependencyCreate @op:stackDependenciesCreateInBatch @op:stackDependencyUpdate @op:stackDependencyDelete @op:stackDependenciesAddReference @case:denial
  Scenario: An admin of one space makes its stacks depend on stacks it only reads, and no stack it only reads depend on its own
    Given token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":false,"parentSpace":"acme"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Web","repository":"web","branch":"main","space":"{team}"},"manageState":false}' through B
    And the noRole key is space-admin on the space "{team}"
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "POST /api/v1/stack-dependencies" with '{"stackId":"web","dependsOnStackId":"net"}' through A
    Then it answers 201
    And the answer's id names "webnet"
    When token "m" sends "POST /api/v1/stack-dependencies/{webnet}/references" with '{"outputName":"vpc_id","inputName":"VPC"}' through B
    Then it answers 201
    When token "m" sends "PUT /api/v1/stack-dependencies/{webnet}" with '{"triggerAlways":true}' through A
    Then it answers 200
    When token "m" sends "POST /api/v1/stack-dependencies" with '{"stackId":"app","dependsOnStackId":"web"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"SPACE_ADMIN"'
    When token "m" sends "POST /api/v1/stack-dependencies/batch" with '{"dependencies":[{"stackId":"app","dependsOnStackId":"web"}]}' through A
    Then it answers a 403 problem "forbidden"
    Given token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"app","dependsOnStackId":"web"}' through B
    And the answer's id names "appweb"
    When token "m" sends "PUT /api/v1/stack-dependencies/{appweb}" with '{"triggerAlways":true}' through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "POST /api/v1/stack-dependencies/{appweb}/references" with '{"outputName":"x","inputName":"X"}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "DELETE /api/v1/stack-dependencies/{appweb}" through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "DELETE /api/v1/stack-dependencies/{webnet}" through B
    Then it answers 200

  @op:stackDependency @case:denial
  Scenario: A dependency of a stack the caller cannot read answers as missing
    Given token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":false,"parentSpace":"acme"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Secret","repository":"secret","branch":"main","space":"{team}"},"manageState":false}' through A
    And token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"secret","dependsOnStackId":"net"}' through B
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "GET /api/v1/stacks/secret/dependency?dependsOnStackId=net" through A
    Then it answers a 404 problem "not-found"

  @op:stackDependenciesAddReference @op:stackDependenciesAddReferences @op:stackDependenciesUpdateReference @op:stackDependenciesUpdateReferences @op:stackDependenciesDeleteReference @op:stackDependenciesDeleteReferences @case:success
  Scenario: References map outputs to inputs and round-trip their expressions
    Given token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"app","dependsOnStackId":"net"}' through A
    And the answer's id names "appnet"
    When token "h" sends "POST /api/v1/stack-dependencies/{appnet}/references" with '{"outputName":"vpc_id","inputName":"TF_VAR_vpc_id"}' through B
    Then it answers 201
    And the answer's type is '"ENVIRONMENT_VARIABLE"'
    And the answer's id names "vpc"
    When token "h" sends "POST /api/v1/stack-dependencies/{appnet}/references" with '{"outputName":"subnets","inputName":"SUBNETS","type":"FILE_MOUNT","expression":"value.join(\",\")"}' through A
    Then it answers 201
    And the answer's type is '"FILE_MOUNT"'
    And the answer's expression is '"value.join(\",\")"'
    And the answer's id names "subnets"
    When token "h" sends "POST /api/v1/stack-dependencies/{appnet}/references/batch" with '{"references":[{"outputName":"region","inputName":"REGION"}]}' through B
    Then it answers 201
    When token "h" sends "PUT /api/v1/stack-dependency-references/{vpc}" with '{"outputName":"vpc","inputName":"TF_VAR_vpc","triggerAlways":true}' through A
    Then it answers 200
    And the answer's inputName is '"TF_VAR_vpc"'
    When token "h" sends "PUT /api/v1/stack-dependency-references" with '{"references":[{"id":"{subnets}","outputName":"subnets","inputName":"SUBNET_IDS"}]}' through B
    Then it answers 200
    When token "h" sends "GET /api/v1/stacks/app/dependency?id={appnet}" through A
    Then it answers 200
    And the answer's referenceCount is '3'
    And the accountAdmin account's audit trail holds "stack_dependency.create"
    When token "h" sends "DELETE /api/v1/stack-dependency-references/{vpc}" through B
    Then it answers 200
    When token "h" sends "DELETE /api/v1/stack-dependency-references?ids={subnets}" through A
    Then it answers 200

  @op:stackDependenciesAddReference @op:stackDependenciesAddReferences @op:stackDependenciesUpdateReference @op:stackDependenciesUpdateReferences @op:stackDependenciesDeleteReference @op:stackDependenciesDeleteReferences @case:failure
  Scenario: An invalid expression, a taken input name and a missing reference are refused
    Given token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"app","dependsOnStackId":"net"}' through A
    And the answer's id names "appnet"
    And token "h" sends "POST /api/v1/stack-dependencies/{appnet}/references" with '{"outputName":"vpc_id","inputName":"VPC"}' through B
    And the answer's id names "vpc"
    When token "h" sends "POST /api/v1/stack-dependencies/{appnet}/references" with '{"outputName":"x","inputName":"X","expression":"value +"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/expression"
    When token "h" sends "POST /api/v1/stack-dependencies/{appnet}/references/batch" with '{"references":[{"outputName":"x","inputName":"X"},{"outputName":"y","inputName":"VPC"}]}' through B
    Then it answers a 409 problem "already-exists"
    When token "h" sends "PUT /api/v1/stack-dependency-references/{vpc}" with '{"outputName":"x","inputName":"X","expression":"env.X"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/expression"
    When token "h" sends "PUT /api/v1/stack-dependency-references" with '{"references":[{"id":"01M8SHENKJMW5KGWWN4KT7CJTH","outputName":"x","inputName":"X"}]}' through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/stack-dependency-references/01M8SHENKJMW5KGWWN4KT7CJTH" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/stack-dependency-references?ids={vpc}&ids=01M8SHENKJMW5KGWWN4KT7CJTH" through B
    Then it answers a 404 problem "not-found"

  @op:stackDependenciesAddReference @op:stackDependenciesAddReferences @op:stackDependenciesUpdateReference @op:stackDependenciesUpdateReferences @op:stackDependenciesDeleteReference @op:stackDependenciesDeleteReferences @case:denial
  Scenario: A space reader changes no reference
    Given token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"app","dependsOnStackId":"net"}' through A
    And the answer's id names "appnet"
    And token "h" sends "POST /api/v1/stack-dependencies/{appnet}/references" with '{"outputName":"vpc_id","inputName":"VPC"}' through B
    And the answer's id names "vpc"
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "POST /api/v1/stack-dependencies/{appnet}/references" with '{"outputName":"x","inputName":"X"}' through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "POST /api/v1/stack-dependencies/{appnet}/references/batch" with '{"references":[{"outputName":"x","inputName":"X"}]}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "PUT /api/v1/stack-dependency-references/{vpc}" with '{"outputName":"x","inputName":"X"}' through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "PUT /api/v1/stack-dependency-references" with '{"references":[{"id":"{vpc}","outputName":"x","inputName":"X"}]}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "DELETE /api/v1/stack-dependency-references/{vpc}" through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "DELETE /api/v1/stack-dependency-references?ids={vpc}" through B
    Then it answers a 403 problem "forbidden"

  @op:stackDependencyCreate @op:stackDependencyUpdate @op:stackDependencyDelete @op:stackDependenciesAddReference @op:stackDependenciesDeleteReference @case:success @case:denial
  Scenario: A role holding one dependency action manages dependencies or references alone
    Given token "h" sends "POST /api/v1/roles" with '{"name":"Dependencies","actions":["SPACE_READ","STACK_DEPENDENCIES_MANAGE"]}' through A
    And token "h" sends "POST /api/v1/roles" with '{"name":"References","actions":["SPACE_READ","STACK_DEPENDENCIES_REFERENCES_MANAGE"]}' through A
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Wiring","description":"","inheritEntities":false,"parentSpace":"acme"}' through A
    And the answer's id is the space "wiring"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Web","repository":"web","branch":"main","space":"{wiring}"},"manageState":false}' through A
    And token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"web","dependsOnStackId":"net"}' through A
    And the answer's id names "webnet"
    And the noRole key is dependencies on the space "legacy"
    And the noRole key is references on the space "{wiring}"
    When token "m" sends "POST /api/v1/stack-dependencies" with '{"stackId":"app","dependsOnStackId":"net"}' through B
    Then it answers 201
    And the answer's id names "appnet"
    When token "m" sends "PUT /api/v1/stack-dependencies/{appnet}" with '{"triggerAlways":true}' through A
    Then it answers 200
    When token "m" sends "POST /api/v1/stack-dependencies/{appnet}/references" with '{"outputName":"id","inputName":"ID"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"SPACE_ADMIN"'
    When token "m" sends "DELETE /api/v1/stack-dependencies/{appnet}" through A
    Then it answers 200
    When token "m" sends "POST /api/v1/stack-dependencies/{webnet}/references" with '{"outputName":"id","inputName":"ID"}' through B
    Then it answers 201
    And the answer's id names "ref"
    When token "m" sends "PUT /api/v1/stack-dependencies/{webnet}" with '{"triggerAlways":true}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"SPACE_ADMIN"'
    When token "m" sends "DELETE /api/v1/stack-dependencies/{webnet}" through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "DELETE /api/v1/stack-dependency-references/{ref}" through A
    Then it answers 200
