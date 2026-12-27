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
    And token "h" sends "POST /api/v1/policies" with '{"name":"Plan guard","type":"PLAN","space":"{team}","body":"package infraweave\n"}' through A
    And it answers 201
    And the answer's id names "plan"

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
    When token "h" sends "GET /api/v1/contexts/shared" through A
    Then it answers 200
    And the answer's hasAttachedStacks is 'true'
    And the answer's attached stacks are "terraform-aws-vpc:"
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

  @op:stackConfigAdd @op:stackConfigSet @op:stackConfigDelete @op:moduleConfigElement @case:success
  Scenario: An account admin sets, reads and deletes a module's configuration elements
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/configs" with '{"id":"TOKEN","type":"ENVIRONMENT_VARIABLE","value":"s3cret","writeOnly":true}' through A
    Then it answers 201
    And the answer's checksum is '"1ec1c26b50d5d3c58d9583181af8076655fe00756bf7285940ba3670f99fcba0"'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/config-element?id=TOKEN" through B
    Then it answers 200
    And the answer's checksum is '"1ec1c26b50d5d3c58d9583181af8076655fe00756bf7285940ba3670f99fcba0"'
    And the answer leaves out "value"
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/configs/TOKEN" with '{"type":"ENVIRONMENT_VARIABLE","value":"rotated","writeOnly":true}' through A
    Then it answers 200
    And the answer's checksum is '"f42546d5ecdd452509808b2d6d0413b5a738c70a793b99ccf8ed6f423aac83d3"'
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/configs/app.toml" with '{"type":"FILE_MOUNT","value":"a2V5ID0gMQo=","writeOnly":false,"fileMode":"600"}' through B
    Then it answers 201
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/config-element?id=app.toml" through A
    Then it answers 200
    And the answer's value is '"a2V5ID0gMQo="'
    And the answer's fileMode is '"600"'
    When token "h" sends "DELETE /api/v1/stacks/terraform-aws-vpc/configs/TOKEN" through B
    Then it answers 200
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/config-element?id=TOKEN" through A
    Then it answers a 404 problem "not-found"

  @op:moduleConfigElement @op:stackConfigAdd @case:denial
  Scenario: A reader outside a module's space cannot read its configuration
    Given token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/configs" with '{"id":"REGION","type":"ENVIRONMENT_VARIABLE","value":"eu","writeOnly":false}' through A
    And it answers 201
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/config-element?id=REGION" through B
    Then it answers a 404 problem "not-found"
    Given the noRole key is space-reader on the space "{team}"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/config-element?id=REGION" through A
    Then it answers 200
    And the answer's value is '"eu"'
    When token "m" sends "POST /api/v1/stacks/terraform-aws-vpc/configs" with '{"id":"ZONE","type":"ENVIRONMENT_VARIABLE","value":"a","writeOnly":false}' through B
    Then it answers a 403 problem "forbidden"
    Given the noRole key is space-writer on the space "{team}"
    When token "m" sends "POST /api/v1/stacks/terraform-aws-vpc/configs" with '{"id":"ZONE","type":"ENVIRONMENT_VARIABLE","value":"a","writeOnly":false}' through A
    Then it answers 201

  @op:moduleConfigElement @op:stackConfigAdd @case:failure
  Scenario: A module's configuration element needs a sound name
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/configs" with '{"id":"/etc/hosts","type":"FILE_MOUNT","value":"MTI3LjAuMC4xIGxvY2FsaG9zdAo=","writeOnly":false}' through A
    Then it answers a 422 problem "validation-failed"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/config-element?id=ABSENT" through B
    Then it answers a 404 problem "not-found"

  @op:module @case:success
  Scenario: A module's view shows what is attached to it
    Given token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/configs" with '{"id":"TOKEN","type":"ENVIRONMENT_VARIABLE","value":"s3cret","writeOnly":true}' through A
    And it answers 201
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/contexts/shared" with '{"priority":0}' through B
    And it answers 200
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then it answers 200
    And the answer's attached context "shared" has the priority 0
    And the answer's config lists the elements "TOKEN"
    And the stack "terraform-aws-vpc" in the answer has runtime sources:
      | REGION | {"value":"eu-west-1","writeOnly":false} | shared |
      | TOKEN | {"value":null,"writeOnly":true,"checksum":"1ec1c26b50d5d3c58d9583181af8076655fe00756bf7285940ba3670f99fcba0"} | stack |
    And the module "terraform-aws-vpc" read through B with token "h" eventually attaches the contexts "shared"

  @op:contextCreateV2 @op:moduleUpdateV2 @case:success
  Scenario: A context attaches itself to the modules that carry the label it names
    Given a Git repository "terraform-aws-edge" with the files:
      | main.tf | terraform {} |
    And token "h" creates a module from the Git repository "terraform-aws-edge" in the space "legacy" through A
    And token "h" sends "PUT /api/v1/modules/terraform-aws-edge" with '{"repository":"terraform-aws-edge","branch":"main","space":"legacy","labels":["net"]}' through B
    And it answers 200
    And token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"{team}","labels":["net"]}' through A
    And it answers 200
    When token "h" sends "POST /api/v1/contexts" with '{"name":"Net","space":"{team}","labels":["autoattach:net"]}' through B
    Then it answers 201
    And the module "terraform-aws-vpc" read through A with token "h" eventually attaches the contexts "auto:net"
    And the module "terraform-aws-edge" read through B with token "h" eventually attaches the contexts ""
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"{team}"}' through B
    Then it answers 200
    And the module "terraform-aws-vpc" read through A with token "h" eventually attaches the contexts ""
    When token "h" sends "POST /api/v1/contexts" with '{"name":"Everything","space":"{top}","labels":["autoattach:*"]}' through A
    Then it answers 201
    And the module "terraform-aws-vpc" read through B with token "h" eventually attaches the contexts "auto:everything"
    And the module "terraform-aws-edge" read through A with token "h" eventually attaches the contexts ""
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"{team}","labels":["net"]}' through A
    Then it answers 200
    And the module "terraform-aws-vpc" read through B with token "h" eventually attaches the contexts "auto:everything, auto:net"

  @op:contextDelete @case:success
  Scenario: A context attached to a module by hand is deleted only when forced
    Given token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/contexts/shared" with '{"priority":0}' through A
    And it answers 200
    When token "h" sends "DELETE /api/v1/contexts/shared" through B
    Then it answers a 422 problem "validation-failed"
    And the answer's detail is '"context still has attachments"'
    And the module "terraform-aws-vpc" read through A with token "h" eventually attaches the contexts "shared"
    When token "h" sends "DELETE /api/v1/contexts/shared?force=true" through A
    Then it answers 200
    And the module "terraform-aws-vpc" read through B with token "h" eventually attaches the contexts ""

  @op:contextCreateV2 @op:contextDelete @op:moduleUpdateV2 @case:success
  Scenario: A context attached to a module only by its label is deleted without force and leaves no attachment
    Given token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"{team}","labels":["iwc"]}' through A
    And it answers 200
    And token "h" sends "POST /api/v1/contexts" with '{"name":"Labelled","space":"{team}","labels":["autoattach:iwc"]}' through B
    And it answers 201
    And the module "terraform-aws-vpc" read through A with token "h" eventually attaches the contexts "auto:labelled"
    When token "h" sends "DELETE /api/v1/contexts/labelled" through B
    Then it answers 200
    And the module "terraform-aws-vpc" read through A with token "h" eventually attaches the contexts ""
    When token "h" sends "GET /api/v1/contexts/labelled" through A
    Then it answers a 404 problem "not-found"

  @op:policyAttach @op:policyDetach @op:modulePolicyAttachment @op:policyAttachedStack @case:success
  Scenario: An account admin attaches a policy to a module and detaches it
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{plan}" through A
    Then it answers 200
    And the answer's isModule is 'true'
    And the answer's stackId is '"terraform-aws-vpc"'
    And the answer's isAutoattached is 'false'
    And the answer's id names "att"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/policy-attachment?id={att}" through B
    Then it answers 200
    And the answer's id is '"{att}"'
    And the answer's policyId is '"{plan}"'
    And the answer's policyName is '"Plan guard"'
    And the answer's policyType is '"PLAN"'
    When token "h" sends "GET /api/v1/policies/{plan}/attached-stack?id={att}" through A
    Then it answers 200
    And the answer's isModule is 'true'
    And the answer's stackId is '"terraform-aws-vpc"'
    When token "h" sends "GET /api/v1/policies/{plan}" through B
    Then it answers 200
    And the answer's hasAttachedStacks is 'true'
    When token "h" sends "DELETE /api/v1/policy-attachments/{att}" through B
    Then it answers 200
    And the answer's isModule is 'true'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/policy-attachment?id={att}" through A
    Then it answers a 404 problem "not-found"

  @op:policyAttach @op:modulePolicyAttachment @case:denial
  Scenario: A space reader cannot attach a policy to a module
    Given token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{plan}" through A
    And it answers 200
    And the answer's id names "att"
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/policy-attachment?id={att}" through B
    Then it answers a 404 problem "not-found"
    Given the noRole key is space-reader on the space "{team}"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/policy-attachment?id={att}" through A
    Then it answers 200
    When token "m" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{plan}" through B
    Then it answers a 403 problem "forbidden"

  @op:policyAttach @op:modulePolicyAttachment @op:policyDelete @case:failure
  Scenario: A module takes only the policy types that apply to it
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Approval","type":"APPROVAL","space":"{team}","body":"package infraweave\n"}' through A
    And the answer's id names "approval"
    And token "h" sends "POST /api/v1/policies" with '{"name":"Initialization","type":"INITIALIZATION","space":"{team}","body":"package infraweave\n"}' through B
    And the answer's id names "initialization"
    And token "h" sends "POST /api/v1/policies" with '{"name":"Trigger","type":"TRIGGER","space":"{team}","body":"package infraweave\n"}' through A
    And the answer's id names "trigger"
    And token "h" sends "POST /api/v1/policies" with '{"name":"Push","type":"GIT_PUSH","space":"{team}","body":"package infraweave\n"}' through B
    And the answer's id names "push"
    And token "h" sends "POST /api/v1/policies" with '{"name":"Task","type":"TASK","space":"{team}","body":"package infraweave\n"}' through A
    And the answer's id names "task"
    And token "h" sends "POST /api/v1/policies" with '{"name":"Notification","type":"NOTIFICATION","space":"{team}","body":"package infraweave\n"}' through B
    And the answer's id names "notification"
    And token "h" sends "POST /api/v1/policies" with '{"name":"Far plan","type":"PLAN","space":"legacy","body":"package infraweave\n"}' through A
    And the answer's id names "far"
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{approval}" through A
    Then it answers 200
    And the answer's isModule is 'true'
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{initialization}" through B
    Then it answers 200
    And the answer's isModule is 'true'
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{trigger}" through A
    Then it answers 200
    And the answer's isModule is 'true'
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{push}" through B
    Then it answers 200
    And the answer's isModule is 'true'
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{task}" through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "task run policies cannot be attached to a module"
    And the problem refuses the field "/policyId" as "rule"
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{notification}" through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/policyId" as "rule"
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{far}" through A
    Then it answers a 422 problem "validation-failed"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/policy-attachment?id=absent" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/policies/{push}" through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "attachments"
    When token "h" sends "DELETE /api/v1/policies/{push}?force=true" through B
    Then it answers 200

  @op:moduleAttachablePolicies @case:success
  Scenario: A reader lists the policies a module may attach
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Task","type":"TASK","space":"{team}","body":"package infraweave\n"}' through A
    And the answer's id names "task"
    And token "h" sends "POST /api/v1/policies" with '{"name":"Top plan","type":"PLAN","space":"{top}","body":"package infraweave\n"}' through B
    And the answer's id names "top"
    And token "h" sends "POST /api/v1/policies" with '{"name":"Far plan","type":"PLAN","space":"legacy","body":"package infraweave\n"}' through A
    And the noRole key is space-reader on the space "{team}"
    When token "m" sends "GET /api/v1/attachable-policies-in-space?id={team}" through B
    Then the policy page IDs are "{plan}, {task}, {top}"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-policies" through A
    Then the policy page IDs are "{plan}, {top}"

  @op:moduleAttachablePolicies @case:denial
  Scenario: A reader outside a module's space cannot list its policies
    Given the noRole key is space-reader on the space "legacy"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-policies" through B
    Then it answers a 404 problem "not-found"

  @op:moduleAttachablePolicies @case:failure
  Scenario: Listing attachable policies needs a module
    When token "h" sends "GET /api/v1/modules/absent/attachable-policies" through A
    Then it answers a 404 problem "not-found"

  @op:autoattachmentForLabels @op:policyCreatev2 @case:success
  Scenario: A policy attaches itself to the modules that carry its label, and the preview lists them
    Given token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"{team}","labels":["net"]}' through A
    And it answers 200
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Net stack","repository":"infra","branch":"main","space":"{team}","labels":["net"]},"manageState":false}' through B
    And it answers 201
    When token "h" sends "GET /api/v1/autoattachment-for-labels?space={team}&labels=autoattach:net" through A
    Then it answers 200
    And the answer's count is '2'
    And the answer's sample holds "terraform-aws-vpc" with isModule true
    And the answer's sample holds "net-stack" with isModule false
    When token "h" sends "POST /api/v1/policies" with '{"name":"Net plan","type":"PLAN","space":"{team}","labels":["autoattach:net"],"body":"package infraweave\n"}' through B
    Then it answers 201
    And the answer's id names "net"
    And the module "terraform-aws-vpc" read through A with token "h" eventually attaches the policies "auto:{net}"
    When token "h" sends "DELETE /api/v1/policies/{net}?force=true" through B
    Then it answers 200
    And the module "terraform-aws-vpc" read through B with token "h" eventually attaches the policies ""

  @op:moduleUpdateV2 @op:contextUpdateV2 @op:spaceUpdate @op:policyUpdatev2 @case:failure @case:success
  Scenario: A module and its attached context and policy stay in each other's reach
    Given token "h" sends "POST /api/v1/spaces" with '{"name":"Child","description":"","inheritEntities":true,"parentSpace":"{team}"}' through A
    And the answer's id is the space "child"
    And token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"{child}","labels":["net"]}' through B
    And it answers 200
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/contexts/shared" with '{"priority":0}' through A
    And it answers 200
    And the answer's id names "contextatt"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{plan}" through B
    And it answers 200
    And the answer's id names "policyatt"
    And token "h" sends "POST /api/v1/contexts" with '{"name":"Net","space":"{team}","labels":["autoattach:net"]}' through A
    And it answers 201
    And the module "terraform-aws-vpc" read through B with token "h" eventually attaches the contexts "shared, auto:net"
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"legacy","labels":["net"]}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "context shared"
    And the problem's detail names "policy Plan guard"
    And the problem's detail names "module terraform-aws-vpc"
    When token "h" sends "PUT /api/v1/spaces/{child}" with '{"name":"Child","description":"","inheritEntities":true,"parentSpace":"legacy"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "policy Plan guard"
    And the problem's detail names "module terraform-aws-vpc"
    When token "h" sends "PUT /api/v1/contexts/shared" with '{"input":{"name":"Shared","space":"legacy"}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "context shared"
    And the problem's detail names "module terraform-aws-vpc"
    When token "h" sends "PUT /api/v1/policies/{plan}" with '{"name":"Plan guard","body":"package infraweave\n","space":"legacy"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "Plan guard"
    And the problem's detail names "module terraform-aws-vpc"
    When token "h" sends "DELETE /api/v1/policy-attachments/{policyatt}" through B
    Then it answers 200
    When token "h" sends "PUT /api/v1/spaces/{child}" with '{"name":"Child","description":"","inheritEntities":true,"parentSpace":"legacy"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "context shared"
    And the problem's detail names "module terraform-aws-vpc"
    When token "h" sends "DELETE /api/v1/context-attachments/{contextatt}" through A
    Then it answers 200
    When token "h" sends "PUT /api/v1/contexts/shared" with '{"input":{"name":"Shared","space":"legacy"}}' through A
    Then it answers 200
    When token "h" sends "PUT /api/v1/policies/{plan}" with '{"name":"Plan guard","body":"package infraweave\n","space":"legacy"}' through B
    Then it answers 200
    When token "h" sends "PUT /api/v1/spaces/{child}" with '{"name":"Child","description":"","inheritEntities":true,"parentSpace":"legacy"}' through A
    Then it answers 200
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"legacy","labels":["net"]}' through B
    Then it answers 200
