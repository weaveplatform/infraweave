@postgres @gitlab
Feature: Module sources
  A module is bound to its repository as a stack is: a write may name only
  a VCS integration of the module's provider in the module's space or one
  it inherits from, and a module that names none uses its provider's
  default whenever its source is read. A reader of the module's space
  lists the integrations the module could bind. The accountAdmin key is
  space-admin on the account's top space; the noRole key holds only the
  bindings a scenario gives it. Space team inherits from the top space
  and space secret does not. The GitLab integrations reach a GitLab host
  that serves the project acme/platform/terraform-aws-vpc; the
  Bitbucket Cloud integration is written as the vcs domain stores it.
  ref: decision 0012
  ref: decision 0014

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Secret","description":"","inheritEntities":false,"parentSpace":"acme"}' through B
    And the answer's id is the space "secret"
    And a GitLab user "dev" with a token kept as "tok"
    And a GitLab project "acme/platform/terraform-aws-vpc" that "dev" maintains, its head of "main" kept as "initial"
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Team","spaceID":"{team}"}}' through A
    And it answers 201
    And the answer's id names "tgl"
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Secret","spaceID":"{secret}"}}' through B
    And it answers 201
    And the answer's id names "sgl"
    And a BITBUCKET_CLOUD integration "Cloud" in the space "acme" is kept as "cloud"

  @op:moduleCreate @op:moduleUpdateV2 @case:success
  Scenario: A module binds an integration of its provider that its space reaches, and no other
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","vcsIntegrationId":"{tgl}","updateInput":{"branch":"main","space":"{team}"}}' through A
    Then it answers 201
    And the answer's vcsIntegration is '{"id":"{tgl}"}'
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","name":"far","vcsIntegrationId":"{tgl}","updateInput":{"branch":"main","space":"{secret}"}}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/vcsIntegrationId"
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","vcsIntegrationId":"{cloud}","branch":"main","space":"{team}"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/vcsIntegrationId"

  @op:moduleCreate @op:moduleUpdateV2 @case:failure
  Scenario: A module needs a branch its repository holds
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","vcsIntegrationId":"{tgl}","updateInput":{"branch":"no-such-branch","space":"{team}"}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/updateInput/branch"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","vcsIntegrationId":"{tgl}","updateInput":{"branch":"main","space":"{team}"}}' through A
    Then it answers 201
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","vcsIntegrationId":"{tgl}","branch":"no-such-branch","space":"{team}"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/branch"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then it answers 200
    And the answer's branch is '"main"'
    Given the short hash of the commit "initial" is kept as "short"
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"commit","constraint":{"stringEquals":["{short}"]}}]}}' through B
    Then the answer lists the modules "terraform-aws-vpc"

  @op:moduleAttachableVcsIntegrations @case:success
  Scenario: A reader lists the integrations a module may bind
    Given token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","vcsIntegrationId":"{tgl}","updateInput":{"branch":"main","space":"{team}"}}' through A
    And it answers 201
    When token "h" sends "GET /api/v1/attachable-vcs-integrations-for-provider-in-space?id={team}&provider=GITLAB" through B
    Then it answers 200
    And the answer lists the integrations "{tgl}"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-vcs-integrations" through A
    Then it answers 200
    And the answer lists the integrations "{tgl}"

  @op:moduleAttachableVcsIntegrations @case:denial
  Scenario: A caller with no role on a module's space cannot list its integrations
    Given token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","vcsIntegrationId":"{tgl}","updateInput":{"branch":"main","space":"{team}"}}' through A
    And it answers 201
    And the noRole key is space-reader on the space "{secret}"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-vcs-integrations" through B
    Then it answers a 404 problem "not-found"
    Given the noRole key is space-reader on the space "{team}"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-vcs-integrations" through A
    Then it answers 200
    And the answer lists the integrations "{tgl}"

  @op:moduleAttachableVcsIntegrations @case:failure
  Scenario: Listing integrations needs a module
    When token "h" sends "GET /api/v1/modules/absent/attachable-vcs-integrations" through A
    Then it answers a 404 problem "not-found"

  @op:module @case:success
  Scenario: Deleting an integration detaches its modules
    Given token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","vcsIntegrationId":"{tgl}","updateInput":{"branch":"main","space":"{team}"}}' through A
    And it answers 201
    When token "h" sends "DELETE /api/v1/gitlab-integrations/{tgl}" through B
    Then it answers 200
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then it answers 200
    And the answer leaves out "vcsIntegration"
    And the answer leaves out "apiHost"

  @op:vcsIntegrationSearchUsers @case:success
  Scenario: An integration lists the modules and stacks that use it
    Given token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","vcsIntegrationId":"{tgl}","updateInput":{"branch":"main","space":"{team}"}}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","namespace":"acme/platform","repository":"terraform-aws-vpc","branch":"main","provider":"GITLAB","vcsIntegrationId":"{tgl}","space":"{team}"},"manageState":false}' through B
    And it answers 201
    When token "h" sends "GET /api/v1/vcs-integrations/{tgl}/search-users?input=%7B%7D" through A
    Then it answers 200
    And the answer's integration users are '[{"stackId":"infra","stackName":"Infra","isModule":false,"spaceDetails":{"id":"{team}"}},{"stackId":"terraform-aws-vpc","stackName":"vpc","isModule":true,"spaceDetails":{"id":"{team}"}}]'
    When token "h" sends "GET /api/v1/vcs-integrations/{tgl}/search-users?input=%7B%22predicates%22%3A%5B%7B%22field%22%3A%22repository%22%2C%22constraint%22%3A%7B%22stringEquals%22%3A%5B%22terraform-aws-vpc%22%5D%7D%7D%5D%7D" through B
    Then it answers 200
    And the answer finds the stacks "infra, terraform-aws-vpc" using it
    When token "h" sends "GET /api/v1/vcs-integrations/{tgl}/search-users?input=%7B%22predicates%22%3A%5B%7B%22field%22%3A%22state%22%2C%22constraint%22%3A%7B%22enumEquals%22%3A%5B%22NONE%22%5D%7D%7D%5D%7D" through A
    Then it answers 200
    And the answer finds the stacks "infra" using it
    Given the noRole key is space-reader on the space "{secret}"
    When token "m" sends "GET /api/v1/vcs-integrations/{tgl}/search-users?input=%7B%7D" through B
    Then it answers a 404 problem "not-found"
