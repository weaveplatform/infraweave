@postgres @vcs
Feature: Modules
  A module lives in a space and is created from a repository. Its ID is
  terraform-<provider>-<name>: with neither name nor provider both come
  from a repository named terraform-<provider>-<name>, and a name alone
  takes the provider default. The ID is immutable and shared with the
  stacks: a module never takes a stack's ID, nor a stack a module's. A
  create names its space in updateInput.space, else in the top-level
  space, else lands in the account's top space. PUT replaces a module's
  settings, and one that names no space puts the module in the top
  space; PATCH merges them; a protected module is deleted only once
  its protection is off. Account admins, space-admin on the top space,
  create, change and delete modules; a space reader reads them. A module
  in a space the caller cannot read answers as one that does not exist.
  The accountAdmin key is space-admin on the account's top space; the
  noRole key holds only the bindings a scenario gives it.

  Background:
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |

  @op:modules @case:denial
  Scenario: Switching off modules refuses the Modules operations
    Given the installation switches off the features "module-sharing,modules"
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    When token "h" sends "GET /api/v1/modules" through A
    Then it answers a 403 problem "feature-disabled"

  Scenario: A Modules operation no handler serves yet answers not-implemented
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    When token "h" sends "GET /api/v1/shared-modules-v2" through A
    Then it answers a 501 problem "not-implemented"

  @op:moduleCreate @op:module @case:success
  Scenario: An account admin creates a module from a repository and reads it
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{team}","labels":["b","a"]}}' through A
    Then it answers 201
    And the answer's id is '"terraform-aws-vpc"'
    And the answer's name is '"vpc"'
    And the answer's terraformProvider is '"aws"'
    And the answer's ulid is a ULID other than its id, kept as "vpc"
    And the answer's moduleSource is the registry address of the module "vpc" for the provider "aws"
    And the answer's ownerSubdomain is the account's slug
    And the answer's space is '"{team}"'
    And the answer's spaceDetails is '{"id":"{team}"}'
    And the answer's branch is '"main"'
    And the answer's repository is '"terraform-aws-vpc"'
    And the answer's repositoryURL is '"{terraform-aws-vpc.url}"'
    And the answer's labels is '["a","b"]'
    And the answer's workflowTool is '"TERRAFORM_FOSS"'
    And the answer's protectFromDeletion is 'false'
    And the answer's administrative is 'false'
    And the answer's localPreviewEnabled is 'false'
    And the answer's githubActionDeploy is 'true'
    And the answer's isDisabled is 'false'
    And the answer's skipVendorBinaryDownload is 'false'
    And the answer's public is 'false'
    And the answer's canRead is 'true'
    And the answer's canWrite is 'true'
    And the answer's starred is 'false'
    And the answer's attachedContexts is '[]'
    And the answer's attachedPolicies is '[]'
    And the answer's config is '[]'
    And the answer's runtimeConfig is '[]'
    And the answer's attachedAzureIntegrations is '[]'
    And the answer's moduleShares is '[]'
    And the answer's sharedAccounts is '[]'
    And the answer's pullRequests is '[]'
    And the answer's repositoryTags is '[]'
    And the answer's ETag is kept as "created"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then it answers 200
    And the answer leaves out "projectRoot"
    And the answer leaves out "description"
    And the answer leaves out "runnerImage"
    And the answer leaves out "workerPool"
    And the answer leaves out "current"
    And the answer leaves out "latest"
    And the answer's id is '"terraform-aws-vpc"'
    And the answer's ulid is '"{vpc}"'
    And the answer's name is '"vpc"'
    And the answer's terraformProvider is '"aws"'
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"net","space":"{team}","updateInput":{"branch":"main"}}' through B
    Then it answers 201
    And the answer's id is '"terraform-default-net"'
    And the answer's terraformProvider is '"default"'
    And the answer's space is '"{team}"'
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"both","space":"{top}","updateInput":{"branch":"main","space":"{team}"}}' through A
    Then it answers 201
    And the answer's space is '"{team}"'
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"top","updateInput":{"branch":"main"}}' through B
    Then it answers 201
    And the answer's space is '"{top}"'
    And a Git repository "terraform-google-net" with the files:
      | main.tf | terraform {} |
    When token "h" creates a module from the Git repository "terraform-google-net" in the space "{team}" through A
    And token "h" sends "GET /api/v1/modules/terraform-google-net" through B
    Then it answers 200

  @op:moduleCreate @case:denial
  Scenario: A space admin creates modules in its own space alone
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And the noRole key is space-admin on the space "{team}"
    When token "m" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","space":"{team}","updateInput":{"branch":"main"}}' through A
    Then it answers 201
    And the answer's space is '"{team}"'
    When token "m" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"net","updateInput":{"branch":"main"}}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"net","space":"{team}","updateInput":{"branch":"main","space":"{top}"}}' through A
    Then it answers a 403 problem "forbidden"

  @op:modules @op:searchModules @op:searchModulesSuggestions @case:success
  Scenario: An account admin lists and searches modules
    Given two infraweave servers, A and B, on one database whose expensive budget is 30 at 1 a second
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And a Git repository "terraform-google-net" with the files:
      | main.tf | terraform {} |
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{team}","labels":["a","b","folder:network/core"]}}' through A
    And token "h" creates a module from the Git repository "terraform-google-net" in the space "{team}" through B
    When token "h" sends "GET /api/v1/modules" through A
    Then it answers 200
    And the answer lists the modules "terraform-aws-vpc, terraform-google-net"
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"name","constraint":{"stringMatches":["vpc"]}}]}}' through B
    Then the answer lists the modules "terraform-aws-vpc"
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"label","constraint":{"stringEquals":["a"]}}]}}' through A
    Then the answer lists the modules "terraform-aws-vpc"
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"moduleProvider","constraint":{"stringEquals":["aws"]}}]}}' through B
    Then the answer lists the modules "terraform-aws-vpc"
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"folder","constraint":{"hierarchyNodeValueEquals":["network"]}}]}}' through A
    Then the answer lists the modules "terraform-aws-vpc"
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"enabled","constraint":{"booleanEquals":[false]}}]}}' through B
    Then the answer lists the modules ""
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"starred","constraint":{"booleanEquals":[true]}}]}}' through A
    Then the answer lists the modules ""
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"commit","constraint":{"stringEquals":["0000000"]}}]}}' through B
    Then the answer lists the modules ""
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"synced","constraint":{"booleanEquals":[true]}}]}}' through A
    Then the answer lists the modules "terraform-aws-vpc, terraform-google-net"
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"tag","constraint":{"stringEquals":[""]}}]}}' through B
    Then the answer lists the modules "terraform-aws-vpc, terraform-google-net"
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"orderBy":[{"field":"slug","direction":"DESC"}]}}' through A
    Then the answer lists the modules "terraform-google-net, terraform-aws-vpc"
    When token "h" sends "POST /api/v1/modules/search/suggestions" with '{"input":{"fields":["folder"]}}' through B
    Then the answer suggests the folder values "network:1, network/core:1" of 2 modules
    And the answer's folder suggestion "network/core" sits under "network"
    When token "h" sends "POST /api/v1/modules/search/suggestions" with '{"input":{}}' through A
    Then the answer suggests exactly the fields:
      | name           | type      | orderable | filterable |
      | administrative | BOOLEAN   | true      | true       |
      | branch         | STRING    | true      | true       |
      | commit         | STRING    | false     | true       |
      | createdAt      |           | true      | false      |
      | enabled        | BOOLEAN   | true      | true       |
      | folder         | HIERARCHY | false     | true       |
      | integration    | STRING    | false     | true       |
      | label          | STRING    | false     | true       |
      | moduleProvider | STRING    | true      | true       |
      | name           | STRING    | true      | true       |
      | projectRoot    | STRING    | true      | true       |
      | provider       | ENUM      | false     | true       |
      | repository     | STRING    | true      | true       |
      | role           | STRING    | false     | true       |
      | slug           | STRING    | true      | true       |
      | space          | HIERARCHY | true      | true       |
      | starred        | BOOLEAN   | true      | true       |
      | synced         | BOOLEAN   | false     | true       |
      | tag            | STRING    | true      | true       |
      | workerPool     | STRING    | true      | true       |

  @op:moduleUpdateV2 @op:modulePatch @case:success
  Scenario: An account admin changes a module's settings
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","projectRoot":"net"}}' through A
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"release","description":"Network","labels":["x"],"protectFromDeletion":true,"administrative":true}' through B
    Then it answers 200
    And the answer's branch is '"release"'
    And the answer's description is '"Network"'
    And the answer's labels is '["x"]'
    And the answer's protectFromDeletion is 'true'
    And the answer's administrative is 'true'
    And the answer leaves out "projectRoot"
    When token "h" sends "PATCH /api/v1/modules/terraform-aws-vpc" with '{"description":"VPC"}' through A
    Then it answers 200
    And the answer's description is '"VPC"'
    And the answer's branch is '"release"'
    And the answer's labels is '["x"]'
    And the answer's protectFromDeletion is 'true'
    And the answer's id is '"terraform-aws-vpc"'
    And the answer's name is '"vpc"'
    And the answer's terraformProvider is '"aws"'

  @op:moduleUpdateV2 @case:success
  Scenario: A module's update that names no space puts it in the top space
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{team}"}}' through A
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main"}' through B
    Then it answers 200
    And the answer's space is '"{top}"'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then it answers 200
    And the answer's space is '"{top}"'

  @op:moduleDisable @op:moduleEnable @case:success
  Scenario: An account admin disables a module and enables it again
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main"}}' through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/disable" through B
    Then it answers 200
    And the answer's isDisabled is 'true'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the answer's isDisabled is 'true'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/enable" through A
    Then it answers 200
    And the answer's isDisabled is 'false'

  @op:moduleDelete @case:success
  Scenario: An account admin deletes a module, and a protected one once its protection is off
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"net","updateInput":{"branch":"main"}}' through A
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","protectFromDeletion":true}}' through A
    When token "h" sends "DELETE /api/v1/modules/terraform-default-net" through B
    Then it answers 200
    When token "h" sends "GET /api/v1/modules/terraform-default-net" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/modules/terraform-aws-vpc" through B
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "The module is protected from deletion; turn protectFromDeletion off first."
    When token "h" sends "PATCH /api/v1/modules/terraform-aws-vpc" with '{"protectFromDeletion":false}' through A
    Then it answers 200
    When token "h" sends "DELETE /api/v1/modules/terraform-aws-vpc" through B
    Then it answers 200
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then it answers a 404 problem "not-found"

  @op:moduleUpdateV2 @op:modulePatch @op:moduleDelete @case:failure
  Scenario: On a module, an If-Match of a version since changed answers 412
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main"}}' through A
    And token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    And the answer's ETag is kept as "first"
    When token "h" sends "PATCH /api/v1/modules/terraform-aws-vpc" with '{"description":"ours"}' if matching the ETag "first" through A
    Then it answers 200
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main"}' if matching the ETag "first" through B
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "PATCH /api/v1/modules/terraform-aws-vpc" with '{"description":""}' if matching the ETag "first" through A
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "DELETE /api/v1/modules/terraform-aws-vpc" if matching the ETag "first" through B
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the answer's description is '"ours"'

  @op:moduleAttachableWorkerPools @case:success
  Scenario: An account admin gives a module a worker pool it can reach
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Solo","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "solo"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"B Team","space":"{team}","certificateSigningRequest":"{csr}"}' through B
    And the answer's id names "teampool"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"C Solo","space":"{solo}","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "solopool"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{team}"}}' through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-worker-pools" through B
    Then it answers 200
    And the answer lists the worker pools "{teampool}"
    When token "h" sends "PATCH /api/v1/modules/terraform-aws-vpc" with '{"workerPool":"{teampool}"}' through A
    Then it answers 200
    And the answer's workerPool is '{"id":"{teampool}"}'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer's workerPool is '{"id":"{teampool}"}'
    Given token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"edge","updateInput":{"branch":"main","space":"{team}"}}' through B
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"workerPool","constraint":{"stringMatches":["B Team"]}}]}}' through A
    Then the answer lists the modules "terraform-aws-vpc"
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"workerPool","constraint":{"stringMatches":["{teampool}"]}}]}}' through B
    Then the answer lists the modules ""
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"workerPool","constraint":{"stringEquals":["Public Worker Pool"]}}]}}' through A
    Then the answer lists the modules "terraform-default-edge"
    When token "h" sends "POST /api/v1/modules/search/suggestions" with '{"input":{"fields":["workerPool"]}}' through B
    Then the answer suggests the workerPool values "B Team:1, Public Worker Pool:1" of 2 modules
    When token "h" sends "DELETE /api/v1/worker-pools/{teampool}" through A
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names "could not delete worker pool: worker pool is still attached to 1 stack"
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"{team}","workerPool":"{teampool}"},"manageState":false}' through B
    When token "h" sends "DELETE /api/v1/worker-pools/{teampool}" through A
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names "could not delete worker pool: worker pool is still attached to 2 stack"

  @op:modules @op:module @op:moduleCreate @op:moduleUpdateV2 @op:modulePatch @op:moduleDelete @op:moduleDisable @op:moduleEnable @op:searchModules @op:searchModulesSuggestions @op:moduleAttachableWorkerPools @case:denial
  Scenario: A space reader reads the modules of its spaces and changes none
    Given two infraweave servers, A and B, on one database whose expensive budget is 30 at 1 a second
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Solo","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "solo"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{team}"}}' through A
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"net","updateInput":{"branch":"main","space":"{solo}"}}' through B
    And the noRole key is space-reader on the space "{team}"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then it answers 200
    And the answer's canRead is 'true'
    And the answer's canWrite is 'false'
    When token "m" sends "GET /api/v1/modules" through A
    Then it answers 200
    And the answer lists the modules "terraform-aws-vpc"
    When token "m" sends "POST /api/v1/modules/search" with '{"input":{}}' through B
    Then it answers 200
    And the answer lists the modules "terraform-aws-vpc"
    When token "m" sends "POST /api/v1/modules/search/suggestions" with '{"input":{"fields":["name"]}}' through A
    Then it answers 200
    And the answer suggests the name values "vpc:1" of 1 module
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-worker-pools" through B
    Then it answers 200
    When token "m" sends "GET /api/v1/modules/terraform-default-net" through A
    Then it answers a 404 problem "not-found"
    When token "m" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"edge","updateInput":{"branch":"main","space":"{team}"}}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main"}' through A
    Then it answers a 403 problem "forbidden"
    And the problem's detail names "unauthorized: you need 'Stack update' or 'Stack manage' permission or Space admin role to update this stack"
    When token "m" sends "PATCH /api/v1/modules/terraform-aws-vpc" with '{"description":"x"}' through B
    Then it answers a 403 problem "forbidden"
    And the problem's detail names "unauthorized: you need 'Stack update' or 'Stack manage' permission or Space admin role to update this stack"
    When token "m" sends "DELETE /api/v1/modules/terraform-aws-vpc" through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "POST /api/v1/modules/terraform-aws-vpc/disable" through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "POST /api/v1/modules/terraform-aws-vpc/enable" through A
    Then it answers a 403 problem "forbidden"

  @op:modules @op:module @op:moduleCreate @op:moduleUpdateV2 @op:modulePatch @op:moduleDelete @op:moduleDisable @op:moduleEnable @op:searchModules @op:searchModulesSuggestions @op:moduleAttachableWorkerPools @case:failure
  Scenario: A module needs a name and provider, a free ID and a reachable space
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Solo","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "solo"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"C Solo","space":"{solo}","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "solopool"
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","updateInput":{"branch":"main"}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "naming scheme, or specify the name and provider directly"
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"Net","updateInput":{"branch":"main"}}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "invalid name format: must start and end with lowercase letter"
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"net","space":"nowhere","updateInput":{"branch":"main"}}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main"}}' through B
    Then it answers 201
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main"}}' through A
    Then it answers a 409 problem "already-exists"
    When token "h" sends "GET /api/v1/modules/absent" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "PUT /api/v1/modules/absent" with '{"repository":"absent","branch":"main"}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "PATCH /api/v1/modules/absent" with '{"description":"x"}' through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/modules/absent" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/modules/absent/disable" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/modules/absent/enable" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/modules/absent/attachable-worker-pools" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/modules?cursor=x" through A
    Then it answers a 400 problem "invalid-cursor"
    When token "h" sends "POST /api/v1/modules/search" with '[]' through B
    Then it answers a 400 problem "invalid-request"
    When token "h" sends "POST /api/v1/modules/search/suggestions" with '[]' through A
    Then it answers a 400 problem "invalid-request"
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","workerPool":"{solopool}"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "stack/module space has no access to the space that the worker pool belongs to"
    And the problem refuses the field "/workerPool" as "rule"
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","workerPool":"01J00000000000000000000000"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/workerPool" as "not-found"
    Given token "h" sends "POST /api/v1/worker-pools" with '{"name":"A Top","space":"{top}","certificateSigningRequest":"{csr}"}' through B
    And the answer's id names "toppool"
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"solo","updateInput":{"branch":"main","space":"{solo}","workerPool":"{toppool}"}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "stack/module space has no access to the space that the worker pool belongs to"
    And the problem refuses the field "/updateInput/workerPool" as "rule"
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"net","sharedAccounts":["other"],"updateInput":{"branch":"main"}}' through A
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/sharedAccounts" as "unknown-field"
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","sharedAccounts":["other"]}' through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/sharedAccounts" as "unknown-field"

  @op:moduleCreate @case:failure
  Scenario: A space that holds a module cannot be deleted
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{team}"}}' through B
    When token "h" sends "DELETE /api/v1/spaces/{team}" through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "still holds entities"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then it answers 200

  @op:moduleCreate @case:failure
  Scenario: A module cannot take a stack's ID
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"terraform-default-edge","repository":"infra","branch":"main","space":"{team}"},"manageState":false}' through B
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"edge","updateInput":{"branch":"main","space":"{team}"}}' through A
    Then it answers a 409 problem "already-exists"
    And the problem's detail names "stack/module with this slug already exists for this account"
    When token "h" sends "GET /api/v1/stacks/terraform-default-edge" through B
    Then it answers 200

  @op:stackCreate @case:failure
  Scenario: A stack cannot take a module's ID
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main"}}' through A
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"terraform-aws-vpc","repository":"infra","branch":"main"},"manageState":false}' through B
    Then it answers a 409 problem "already-exists"
    And the problem's detail names "stack/module with this slug already exists for this account"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then it answers 200
