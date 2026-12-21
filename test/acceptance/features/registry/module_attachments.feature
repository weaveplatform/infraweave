@postgres @vcs
Feature: Module attachments
  Contexts, policies, environment variables and mounted files attach to a
  module through the operations that attach them to a stack, with the
  module's ID in the stack's place, and every attachment view answers
  isModule true for a module's row. A module attaches the contexts and
  policies of its own space and of the spaces it reaches while each
  inherits. Account admins, space-admin on the top space, attach and
  detach them; a space reader reads them. The accountAdmin key is
  space-admin on the account's top space; the noRole key holds only the
  bindings a scenario gives it. Team inherits from the top space, and the
  module terraform-aws-vpc and the context shared live in team.

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{team}" through A
    And token "h" sends "POST /api/v1/contexts" with '{"name":"Shared","space":"{team}","configAttachments":[{"id":"REGION","type":"ENVIRONMENT_VARIABLE","value":"eu-west-1","writeOnly":false},{"id":"TOKEN","type":"ENVIRONMENT_VARIABLE","value":"from-context","writeOnly":false}]}' through B
    And it answers 201

  @op:contextAttach @op:contextDetach @op:contextAttachedStack @case:success
  Scenario: An account admin attaches a context to a module and detaches it
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/contexts/shared" with '{"priority":0}' through A
    Then it answers 200
    And the answer's isModule is 'true'
    And the answer's stackId is '"terraform-aws-vpc"'
    And the answer's priority is '0'
    And the answer's id names "att"
    When token "h" sends "GET /api/v1/contexts/shared/attached-stack?id={att}" through B
    Then it answers 200
    And the answer's isModule is 'true'
    And the answer's stackId is '"terraform-aws-vpc"'
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/contexts/shared" with '{"priority":1}' through A
    Then it answers 200
    And the answer's id is '"{att}"'
    And the answer's priority is '1'
    And the answer's isModule is 'true'
    When token "h" sends "POST /api/v1/contexts" with '{"name":"Far","space":"legacy"}' through B
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/contexts/far" with '{"priority":0}' through A
    Then it answers a 422 problem "validation-failed"
    When token "h" sends "DELETE /api/v1/context-attachments/{att}" through B
    Then it answers 200
    And the answer's isModule is 'true'
    When token "h" sends "GET /api/v1/contexts/shared/attached-stack?id={att}" through A
    Then it answers a 404 problem "not-found"

  @op:contextAttach @case:denial
  Scenario: A space reader cannot attach a context to a module
    Given the noRole key is space-reader on the space "{team}"
    When token "m" sends "PUT /api/v1/stacks/terraform-aws-vpc/contexts/shared" with '{"priority":0}' through A
    Then it answers a 403 problem "forbidden"
    Given the noRole key is space-writer on the space "{team}"
    When token "m" sends "PUT /api/v1/stacks/terraform-aws-vpc/contexts/shared" with '{"priority":0}' through B
    Then it answers a 403 problem "forbidden"
    And the problem's detail names "unauthorized: you need 'Stack context attach' or 'Stack manage' permission or Space admin role to attach contexts to this stack"

  @op:moduleAttachableContexts @case:success
  Scenario: A reader lists the contexts a module may attach
    Given token "h" sends "POST /api/v1/contexts" with '{"name":"Top","space":"{top}"}' through A
    And token "h" sends "POST /api/v1/contexts" with '{"name":"Far","space":"legacy"}' through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-contexts" through A
    Then it answers 200
    And the answer lists the contexts "shared, top"
    When token "h" sends "GET /api/v1/attachable-contexts-in-space?id={team}" through B
    Then it answers 200
    And the answer lists the contexts "shared, top"
    Given the noRole key is space-reader on the space "{team}"
    When token "m" sends "GET /api/v1/attachable-contexts-in-space?id={team}" through A
    Then the answer lists the contexts "shared, top"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-contexts" through B
    Then it answers 200
    And the answer lists the contexts "shared, top"

  @op:moduleAttachableContexts @case:denial
  Scenario: A reader outside a module's space cannot list its contexts
    Given the noRole key is space-reader on the space "legacy"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-contexts" through A
    Then it answers a 404 problem "not-found"

  @op:moduleAttachableContexts @case:failure
  Scenario: Listing attachable contexts needs a module
    When token "h" sends "GET /api/v1/modules/absent/attachable-contexts" through B
    Then it answers a 404 problem "not-found"
