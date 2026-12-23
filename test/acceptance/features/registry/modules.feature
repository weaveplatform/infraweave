@postgres @vcs @objectstore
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
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/push" with '{"commitMessage":"m","commitSha":"0000000","tarballURL":"https://example.com/m.tgz","version":"1.0.0"}' through A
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
    And the answer's pullRequests is '[]'
    And the answer's repositoryTags is '[]'
    And the answer's ETag is kept as "created"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then it answers 200
    And the answer leaves out "projectRoot"
    And the answer's sharedAccounts is '[]'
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
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","projectRoot":"net","space":"{team}"}}' through A
    And a commit to "release" of "terraform-aws-vpc" writing the files:
      | README.md | Release branch. |
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","branch":"release","description":"Network","labels":["x"],"protectFromDeletion":true,"administrative":true}' through B
    Then it answers 200
    And the answer's space is '"{top}"'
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
    And the problem's detail names "could not delete worker pool: worker pool is still attached to 2 stacks"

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
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/sharedAccounts/0" as "not-found"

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

  @op:versionCreate @case:success
  Scenario: A writer releases a version of the tracked branch's head
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And the head of "main" of "terraform-aws-vpc" is kept as "first"
    And a commit to "main" of "terraform-aws-vpc" writing "variables.tf":
      """
      variable "cidr" {}
      """
    And the head of "main" of "terraform-aws-vpc" is kept as "head"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    Then it answers 201
    And the answer drew on the expensive budget
    And the answer's number is '"0.1.0"'
    And the answer's state is '"PENDING"'
    And the answer's commit.hash is '"{head}"'
    And the answer's triggeredBy is the login of the accountAdmin key
    And the answer's id is kept as the version "released"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.1","commitSha":"{first}"}' through B
    Then it answers 201
    And the answer's number is '"0.1.1"'
    And the answer's commit.hash is '"{first}"'
    And token "h" eventually reads the version "released" of "terraform-aws-vpc" as "ACTIVE" through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions" through A
    Then it answers 200
    And the answer lists the version "0.1.0" as "ACTIVE"

  @op:moduleVersions @case:success
  Scenario: A failed version is listed only when asked for
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","name":"absent","terraformProvider":"aws","updateInput":{"branch":"main","space":"{top}","projectRoot":"absent"}}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/modules/terraform-aws-absent/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "lost"
    And token "h" eventually reads the version "lost" of "terraform-aws-absent" as "FAILED" through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-absent/versions" through B
    Then it answers 200
    And the answer lists the versions ""
    When token "h" sends "GET /api/v1/modules/terraform-aws-absent/versions?includeFailed=true" through A
    Then it answers 200
    And the answer lists the version "0.1.0" as "FAILED"

  @op:versionCreate @case:denial
  Scenario: A reader cannot release a version
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{team}" through A
    And the noRole key is space-reader on the space "{team}"
    When token "m" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    Then it answers a 403 problem "forbidden"

  @op:moduleVersion @op:moduleVersions @case:success
  Scenario: A reader reads a version and pages through a module's versions by number
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And the head of "main" of "terraform-aws-vpc" is kept as "head"
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    And the answer's id is kept as the version "first"
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.1"}' through B
    And the answer's id is kept as the version "second"
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.0.9"}' through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={first}" through B
    Then it answers 200
    And the answer's number is '"0.1.0"'
    And the answer's commit.hash is '"{head}"'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions" through A
    Then it answers 200
    And the answer lists the versions "0.1.1, 0.1.0, 0.0.9"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?limit=1" through B
    Then the answer lists the versions "0.1.1"
    And the versions' next cursor is kept as "next"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?limit=1&cursor={next}" through A
    Then the answer lists the versions "0.1.0"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?before={second}" through B
    Then the answer lists the versions "0.1.0, 0.0.9"

  @op:moduleVersion @op:moduleVersions @case:denial
  Scenario: A caller who cannot read a module reads none of its versions
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    And the answer's id is kept as the version "first"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={first}" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/versions" through A
    Then it answers a 404 problem "not-found"

  @op:moduleVersion @op:moduleVersions @case:failure
  Scenario: A version read needs its ID and a versions page a cursor that is one
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version" through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "#/query/id" as "required"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?cursor=not-a-cursor" through A
    Then it answers a 400 problem "invalid-cursor"

  @op:versionCreate @case:success
  Scenario: A release takes its number from the module's configuration file
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      version: 1
      module_version: 0.1.0
      """
    And the head of "main" of "terraform-aws-vpc" is kept as "earlier"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      version: 1
      module_version: 0.2.0
      """
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"commitSha":"{earlier}"}' through A
    Then it answers 201
    And the answer's number is '"0.1.0"'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{}' through B
    Then it answers 201
    And the answer's number is '"0.2.0"'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.1"}' through A
    Then it answers 201
    And the answer's number is '"0.2.1"'
    Given a Git repository "terraform-aws-net" with the files:
      | .infraweave/config.yml         | module_version: 9.9.0 |
      | network/main.tf                | terraform {}          |
      | network/.infraweave/config.yml | module_version: 1.0.0 |
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-net","repositoryURL":"{terraform-aws-net.url}","updateInput":{"branch":"main","space":"{top}","projectRoot":"network"}}' through B
    When token "h" sends "POST /api/v1/modules/terraform-aws-net/versions" with '{}' through A
    Then it answers 201
    And the answer's number is '"1.0.0"'
    Given a Git repository "terraform-aws-bare" with the files:
      | main.tf | terraform {} |
    And token "h" creates a module from the Git repository "terraform-aws-bare" in the space "{top}" through B
    When token "h" sends "POST /api/v1/modules/terraform-aws-bare/versions" with '{}' through A
    Then it answers 201
    And the answer's number is '"0.1.0"'
    Given a Git repository "terraform-aws-plain" with the files:
      | main.tf                | terraform {} |
      | .infraweave/config.yml | version: 1   |
    And token "h" creates a module from the Git repository "terraform-aws-plain" in the space "{top}" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-plain/versions" with '{}' through B
    Then it answers 201
    And the answer's number is '"0.1.0"'

  @op:versionCreate @case:failure
  Scenario: A release is refused for a configuration file that cannot be read
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      version: 1
        module_version: 0.1.0
       tests: [
      """
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "malformed module configuration yaml: yaml: "
    Given a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      version: 1
      module_version: banana
      """
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "could not parse module version: invalid semantic version"
    Given a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      version: 3
      module_version: 0.1.0
      """
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "'3' is not a valid module config version in terraform-aws-vpc module. Valid versions are 1 or 2."
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through B
    Then the answer lists the versions ""

  @op:versionCreate @case:failure
  Scenario: A release is refused for a held number, a malformed number and an unknown commit
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And the head of "main" of "terraform-aws-vpc" is kept as "c1"
    And the short hash of the commit "c1" is kept as "c1short"
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0"}' through A
    And a commit to "main" of "terraform-aws-vpc" writing "variables.tf":
      """
      variable "cidr" {}
      """
    And the head of "main" of "terraform-aws-vpc" is kept as "c2"
    And the short hash of the commit "c2" is kept as "c2short"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0","commitSha":"{c1}"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/version" as "rule"
    And the problem's detail names 'version "0.2.0" already exists for vpc (commit: {c1short})'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0","commitSha":"{c2}"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names 'version "0.2.0" already exists for vpc (commit: {c2short})'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"banana"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/version" as "format"
    And the problem's detail names "could not parse module version: invalid semantic version"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"1.2.3+build"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/version" as "format"
    And the problem's detail names "infraweave does not support build metadata in module versions"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.1","commitSha":"0000000000000000000000000000000000000000"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/commitSha" as "not-found"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through A
    Then the answer lists the versions "0.2.0"
    Given a Git repository "terraform-aws-bare" with the files:
      | main.tf | terraform {} |
    And token "h" creates a module from the Git repository "terraform-aws-bare" in the space "{top}" through B
    And the head of "main" of "terraform-aws-bare" is kept as "bare"
    And the short hash of the commit "bare" is kept as "bareshort"
    And token "h" sends "POST /api/v1/modules/terraform-aws-bare/versions" with '{}' through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-bare/versions" with '{}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names 'version "0.1.0" already exists for bare (commit: {bareshort})'
    When token "h" sends "GET /api/v1/modules/terraform-aws-bare/versions?includeFailed=true" through A
    Then the answer lists the versions "0.1.0"

  @op:versionCreate @case:success
  Scenario: A release needs no predecessor and no higher number
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And the head of "main" of "terraform-aws-vpc" is kept as "c1"
    And a commit to "feature" of "terraform-aws-vpc" writing "variables.tf":
      """
      variable "cidr" {}
      """
    And the head of "feature" of "terraform-aws-vpc" is kept as "aside"
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0"}' through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.4.0","commitSha":"{c1}"}' through B
    Then it answers 201
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"2.0.0","commitSha":"{c1}"}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.0.9","commitSha":"{c1}"}' through B
    Then it answers 201
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"v0.2.1"}' through A
    Then it answers 201
    And the answer's number is '"0.2.1"'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.5"}' through B
    Then it answers 201
    And the answer's number is '"0.5.0"'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.2-rc1"}' through A
    Then it answers 201
    And the answer's number is '"0.2.2-rc1"'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.6.0","commitSha":"{aside}"}' through B
    Then it answers 201
    And the answer's commit.hash is '"{aside}"'

  @op:moduleVersion @case:success
  Scenario: A version describes the module it releases
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a commit to "main" of "terraform-aws-vpc" writing "main.tf":
      """
      variable "cidr" {}

      output "id" {
        value = var.cidr
      }
      """
    And a commit to "main" of "terraform-aws-vpc" writing "modules/subnet/main.tf":
      """
      variable "cidr" {}
      """
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    And the answer's id is kept as the version "described"
    And token "h" eventually reads the version "described" of "terraform-aws-vpc" as "ACTIVE" through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={described}" through A
    Then it answers 200
    And the answer's metadata.root.inputs lists the name "cidr"
    And the answer's metadata.root.outputs lists the name "id"
    And the answer's metadata.submodules lists the path "modules/subnet"

  @op:moduleVersionFind @op:moduleVersionsCount @case:success
  Scenario: A reader finds a version by its ID or its number and counts versions by state
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the head of "main" of "terraform-aws-vpc" is kept as "bare"
    And a commit to "main" of "terraform-aws-vpc" writing "network/main.tf":
      """
      variable "cidr" {}
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{top}","projectRoot":"network"}}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    And the answer's id is kept as the version "v010"
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0","commitSha":"{bare}"}' through B
    And the answer's id is kept as the version "v020failed"
    And token "h" eventually reads the version "v020failed" of "terraform-aws-vpc" as "FAILED" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0"}' through B
    And the answer's id is kept as the version "v020"
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.3.0","commitSha":"{bare}"}' through A
    And the answer's id is kept as the version "v030first"
    And token "h" eventually reads the version "v030first" of "terraform-aws-vpc" as "FAILED" through B
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.3.0","commitSha":"{bare}"}' through B
    And the answer's id is kept as the version "v030second"
    And token "h" eventually reads the version "v030second" of "terraform-aws-vpc" as "FAILED" through A
    And token "h" eventually reads the version "v010" of "terraform-aws-vpc" as "ACTIVE" through B
    And token "h" eventually reads the version "v020" of "terraform-aws-vpc" as "ACTIVE" through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version-find?term=0.1.0" through A
    Then it answers 200
    And the answer's id is '"{v010}"'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version-find?term={v010}" through B
    Then it answers 200
    And the answer's id is '"{v010}"'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version-find?term=0.2.0" through A
    Then it answers 200
    And the answer's id is '"{v020}"'
    And the answer's state is '"ACTIVE"'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version-find?term=0.3.0" through B
    Then it answers 200
    And the answer's id is '"{v030first}"'
    And the answer's state is '"FAILED"'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions-count" through A
    Then it answers 200
    And the answer is '2'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions-count?state=ACTIVE" through B
    Then it answers 200
    And the answer is '2'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions-count?state=FAILED" through A
    Then it answers 200
    And the answer is '3'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions-count?state=PENDING" through B
    Then it answers 200
    And the answer is '0'

  @op:moduleVersionFind @op:moduleVersionsCount @case:denial
  Scenario: A caller who cannot read a module finds and counts none of its versions
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/version-find?term=0.1.0" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/versions-count" through A
    Then it answers a 404 problem "not-found"

  @op:moduleVersionFind @op:moduleVersionsCount @case:failure
  Scenario: A version find matches the exact number or ID and needs a term, and a count a known state
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version-find?term=9.9.9" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version-find?term=v0.1.0" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version-find" through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "#/query/term" as "required"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions-count?state=RETIRED" through A
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "#/query/state" as "enum"

  @op:moduleSearchModuleVersions @op:moduleSearchModuleVersionsSuggestions @case:success
  Scenario: A search lists versions as the command line does
    Given two infraweave servers, A and B, on one database whose expensive budget is 200 at 100 a second
    And the accountAdmin key is exchanged through A for token "h"
    And the login of the accountAdmin key is kept as "login"
    And the head of "main" of "terraform-aws-vpc" is kept as "bare"
    And a commit to "main" of "terraform-aws-vpc" writing "network/main.tf":
      """
      variable "cidr" {}
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{top}","projectRoot":"network"}}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.10.0"}' through A
    And the answer's id is kept as the version "v0100"
    And token "h" eventually reads the version "v0100" of "terraform-aws-vpc" as "ACTIVE" through B
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.9.0"}' through B
    And the answer's id is kept as the version "v090"
    And token "h" eventually reads the version "v090" of "terraform-aws-vpc" as "ACTIVE" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.5.0","commitSha":"{bare}"}' through A
    And the answer's id is kept as the version "v050"
    And token "h" eventually reads the version "v050" of "terraform-aws-vpc" as "FAILED" through B
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.3.0"}' through B
    And the answer's id is kept as the version "v030"
    And token "h" eventually reads the version "v030" of "terraform-aws-vpc" as "ACTIVE" through A
    When token "h" searches the versions of "terraform-aws-vpc" with '{"first":50,"orderBy":[{"field":"createdAt","direction":"DESC"}],"predicates":[{"field":"state","exclude":true,"constraint":{"enumEquals":["FAILED"]}}]}' through A
    Then it answers 200
    And the answer's edges are the versions "0.3.0, 0.9.0, 0.10.0"
    And token "h" searching the versions of "terraform-aws-vpc" where '[{"field":"state","exclude":true,"constraint":{"enumEquals":["FAILED"]}}]' by createdAt descending through B in pages of 1 finds "0.3.0, 0.9.0, 0.10.0" forwards and back
    And token "h" searching the versions of "terraform-aws-vpc" by number through A in pages of 2 finds "0.3.0, 0.5.0, 0.9.0, 0.10.0" forwards and back
    And token "h" searching the versions of "terraform-aws-vpc" where '[{"field":"createdBy","constraint":{"stringEquals":["{login}"]}}]' by number descending through B in pages of 3 finds "0.10.0, 0.9.0, 0.5.0, 0.3.0" forwards and back
    When token "h" asks which fields search the versions of "terraform-aws-vpc" through A
    Then it answers 200
    And the answer names the search fields "committedAt:orderable, createdAt:orderable, createdBy:STRING:orderable:filterable, number:orderable, state:ENUM:filterable, tests:orderable"
    And the answer suggests the state values "ACTIVE:3, FAILED:1" of 4 versions

  @op:moduleSearchModuleVersions @op:moduleSearchModuleVersionsSuggestions @case:denial
  Scenario: A caller who cannot read a module searches none of its versions
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "m" searches the versions of "terraform-aws-vpc" with '{"first":50}' through B
    Then it answers a 404 problem "not-found"
    When token "m" asks which fields search the versions of "terraform-aws-vpc" through A
    Then it answers a 404 problem "not-found"

  @op:moduleSearchModuleVersions @op:moduleSearchModuleVersionsSuggestions @case:failure
  Scenario: A version search on a field versions lack is refused
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" searches the versions of "terraform-aws-vpc" with '{"first":50,"predicates":[{"field":"colour","constraint":{"stringEquals":["red"]}}]}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/predicates/0/field" as "unknown-field"
    And the answer drew on the expensive budget
    When token "h" asks which fields search the versions of "terraform-aws-vpc" with '{"predicates":[{"field":"colour","constraint":{"stringEquals":["red"]}}]}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/predicates/0/field" as "unknown-field"
    And the answer drew on the expensive budget

  @op:versionAnnotate @case:success
  Scenario: A writer sets and clears a version's notes
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    And the answer's id is kept as the version "annotated"
    And token "h" eventually reads the version "annotated" of "terraform-aws-vpc" as "ACTIVE" through B
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{annotated}/annotate" with '{"notes":"Adds IPv6."}' through A
    Then it answers 200
    And the answer's notes is '"Adds IPv6."'
    And the answer's state is '"ACTIVE"'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={annotated}" through B
    Then the answer's notes is '"Adds IPv6."'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{annotated}/annotate" with '{}' through B
    Then it answers 200
    And the answer's notes is 'null'
    And the answer's state is '"ACTIVE"'

  @op:versionAnnotate @case:denial
  Scenario: A space reader cannot annotate a version
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{team}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    And the answer's id is kept as the version "annotated"
    And the noRole key is space-reader on the space "{team}"
    When token "m" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{annotated}/annotate" with '{"notes":"Adds IPv6."}' through B
    Then it answers a 403 problem "forbidden"

  @op:versionAnnotate @case:failure
  Scenario: A version the module lacks cannot be annotated
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/01ARZ3NDEKTSV4RRFFQ69G5FAV/annotate" with '{"notes":"Adds IPv6."}' through B
    Then it answers a 404 problem "not-found"

  @op:versionYank @case:success
  Scenario: A writer marks a version as bad, for good
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    And the answer's id is kept as the version "bad"
    And token "h" eventually reads the version "bad" of "terraform-aws-vpc" as "ACTIVE" through B
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{bad}/yank" with '{"note":"Leaks a bucket."}' through A
    Then it answers 200
    And the answer's yanked is 'true'
    And the answer's yankedBy is the login of the accountAdmin key
    And the answer's yankNote is '"Leaks a bucket."'
    And the answer's state is '"ACTIVE"'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions" through B
    Then the answer lists the version "0.1.0" as "ACTIVE"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions-count" through A
    Then the answer is '1'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{bad}/yank" with '{"note":"Also leaks a queue."}' through B
    Then it answers 200
    And the answer's yanked is 'true'
    And the answer's yankNote is '"Also leaks a queue."'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{bad}/yank" with '{}' through A
    Then it answers 200
    And the answer's yanked is 'true'
    And the answer's yankNote is 'null'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={bad}" through B
    Then the answer's yanked is 'true'
    And the answer's state is '"ACTIVE"'

  @op:versionYank @case:denial
  Scenario: A space reader cannot mark a version as bad
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{team}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    And the answer's id is kept as the version "bad"
    And the noRole key is space-reader on the space "{team}"
    When token "m" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{bad}/yank" with '{"note":"Leaks a bucket."}' through B
    Then it answers a 403 problem "forbidden"

  @op:versionYank @case:failure
  Scenario: A version the module lacks cannot be marked as bad
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/01ARZ3NDEKTSV4RRFFQ69G5FAV/yank" with '{"note":"Leaks a bucket."}' through B
    Then it answers a 404 problem "not-found"

  @op:versionDelete @case:success
  Scenario: A writer deletes an active version
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    And the answer's id is kept as the version "doomed"
    And token "h" eventually reads the version "doomed" of "terraform-aws-vpc" as "ACTIVE" through B
    When token "h" sends "DELETE /api/v1/modules/terraform-aws-vpc/versions/{doomed}" through A
    Then it answers 200
    And the answer's id is '"{doomed}"'
    And the answer's number is '"0.1.0"'
    And the answer's state is '"ACTIVE"'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={doomed}" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    Then it answers 201

  @op:versionDelete @case:denial
  Scenario: A space reader cannot delete a version
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{team}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    And the answer's id is kept as the version "doomed"
    And the noRole key is space-reader on the space "{team}"
    When token "m" sends "DELETE /api/v1/modules/terraform-aws-vpc/versions/{doomed}" through B
    Then it answers a 403 problem "forbidden"

  @op:versionDelete @case:failure
  Scenario: A deleted version and one the module lacks cannot be deleted
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    And the answer's id is kept as the version "doomed"
    And token "h" eventually reads the version "doomed" of "terraform-aws-vpc" as "ACTIVE" through B
    When token "h" sends "DELETE /api/v1/modules/terraform-aws-vpc/versions/{doomed}" through A
    Then it answers 200
    When token "h" sends "DELETE /api/v1/modules/terraform-aws-vpc/versions/{doomed}" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/modules/terraform-aws-vpc/versions/01ARZ3NDEKTSV4RRFFQ69G5FAV" through A
    Then it answers a 404 problem "not-found"

  @op:moduleDelete @case:success
  Scenario: A module is deleted together with its released versions
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    And the answer's id is kept as the version "first"
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0"}' through B
    And the answer's id is kept as the version "second"
    And token "h" eventually reads the version "first" of "terraform-aws-vpc" as "ACTIVE" through A
    And token "h" eventually reads the version "second" of "terraform-aws-vpc" as "ACTIVE" through B
    When token "h" sends "DELETE /api/v1/modules/terraform-aws-vpc" through A
    Then it answers 200
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions" through B
    Then it answers a 404 problem "not-found"

  @op:module @case:success
  Scenario: A module names its newest and its highest version
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the head of "main" of "terraform-aws-vpc" is kept as "bare"
    And a commit to "main" of "terraform-aws-vpc" writing "network/main.tf":
      """
      variable "cidr" {}
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{top}","projectRoot":"network"}}' through A
    And it answers 201
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then it answers 200
    And the answer's current is 'null'
    And the answer's latest is 'null'
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through A
    And the answer's id is kept as the version "v010"
    And token "h" eventually reads the version "v010" of "terraform-aws-vpc" as "ACTIVE" through B
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"2.0.0"}' through B
    And the answer's id is kept as the version "v200"
    And token "h" eventually reads the version "v200" of "terraform-aws-vpc" as "ACTIVE" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.3.0"}' through A
    And the answer's id is kept as the version "v030"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer's latest.number is '"2.0.0"'
    And the answer's current.number is '"0.3.0"'
    Given token "h" eventually reads the version "v030" of "terraform-aws-vpc" as "ACTIVE" through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer's latest.number is '"2.0.0"'
    And the answer's current.number is '"0.3.0"'
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{v200}/yank" with '{"note":"Leaks a bucket."}' through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer's latest.number is '"2.0.0"'
    And the answer's latest.yanked is 'true'
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.4.0","commitSha":"{bare}"}' through A
    And the answer's id is kept as the version "v040"
    And token "h" eventually reads the version "v040" of "terraform-aws-vpc" as "FAILED" through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the answer's current.number is '"0.4.0"'
    And the answer's current.state is '"FAILED"'
    And the answer's latest.number is '"2.0.0"'
    Given token "h" sends "DELETE /api/v1/modules/terraform-aws-vpc/versions/{v200}" through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the answer's latest.number is '"0.3.0"'

  @op:versionTrigger @case:success
  Scenario: A version whose archive could not be built is tested again from its own commit
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the head of "main" of "terraform-aws-vpc" is kept as "bare"
    And a commit to "main" of "terraform-aws-vpc" writing "network/main.tf":
      """
      variable "cidr" {}
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{top}","projectRoot":"network"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0","commitSha":"{bare}"}' through B
    And the answer's id is kept as the version "failed"
    And token "h" eventually reads the version "failed" of "terraform-aws-vpc" as "FAILED" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{failed}/trigger" through B
    Then it answers 200
    And the answer drew on the expensive budget
    And the answer's id is not the version "failed"
    And the answer's number is '"0.2.0"'
    And the answer's state is '"PENDING"'
    And the answer's commit.hash is '"{bare}"'
    And the answer's triggeredBy is the login of the accountAdmin key
    And the answer's id is kept as the version "again"
    And token "h" eventually reads the version "again" of "terraform-aws-vpc" as "FAILED" through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={failed}" through B
    Then the answer's state is '"FAILED"'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through A
    Then the answer lists the versions "0.2.0,0.2.0"

  @op:versionTrigger @case:denial
  Scenario: A space reader cannot test a failed version again
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","name":"absent","terraformProvider":"aws","updateInput":{"branch":"main","space":"{team}","projectRoot":"absent"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-absent/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "lost"
    And token "h" eventually reads the version "lost" of "terraform-aws-absent" as "FAILED" through A
    And the noRole key is space-reader on the space "{team}"
    When token "m" sends "POST /api/v1/modules/terraform-aws-absent/versions/{lost}/trigger" through B
    Then it answers a 403 problem "forbidden"

  @op:versionTrigger @case:failure
  Scenario: A version is tested again only while it is FAILED and its number is free
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the head of "main" of "terraform-aws-vpc" is kept as "bare"
    And a commit to "main" of "terraform-aws-vpc" writing "network/main.tf":
      """
      variable "cidr" {}
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{top}","projectRoot":"network"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0","commitSha":"{bare}"}' through B
    And the answer's id is kept as the version "failed"
    And token "h" eventually reads the version "failed" of "terraform-aws-vpc" as "FAILED" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0"}' through B
    And the answer's id is kept as the version "held"
    And token "h" eventually reads the version "held" of "terraform-aws-vpc" as "ACTIVE" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{failed}/trigger" through B
    Then it answers a 409 problem "already-exists"
    And the problem's detail names 'version already exists for this stack/module'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{held}/trigger" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/01JBQ6Q4V2ZK5Y3W8N7M6P5R4T/trigger" through B
    Then it answers a 404 problem "not-found"

  @op:versionTrigger @case:failure
  Scenario: A disabled module is not tested
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the head of "main" of "terraform-aws-vpc" is kept as "bare"
    And a commit to "main" of "terraform-aws-vpc" writing "network/main.tf":
      """
      variable "cidr" {}
      """
    And the head of "main" of "terraform-aws-vpc" is kept as "untested"
    And a commit to "main" of "terraform-aws-vpc" writing "network/.infraweave/config.yml":
      """
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{top}","projectRoot":"network"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0","commitSha":"{bare}"}' through B
    And the answer's id is kept as the version "failed"
    And token "h" eventually reads the version "failed" of "terraform-aws-vpc" as "FAILED" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/disable" through B
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0"}' through A
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names 'could not create runs: module is disabled'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.3.0","commitSha":"{untested}"}' through B
    Then it answers 201
    And the answer's versionCount is '0'
    And the answer's id is kept as the version "untested"
    And token "h" eventually reads the version "untested" of "terraform-aws-vpc" as "ACTIVE" through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer's isDisabled is 'true'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{failed}/trigger" through A
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names 'can not trigger version on a disabled module'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through B
    Then the answer lists the versions "0.3.0, 0.1.0"
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/enable" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0"}' through B
    Then it answers 201

  @docker @tofu @op:moduleRun @case:success
  Scenario: A module version is tested by a run that needs no confirmation
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And a commit to "main" of "terraform-aws-vpc" writing "main.tf":
      """
      resource "terraform_data" "this" {}
      """
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      test_defaults:
        terraform_workflow_tool: OPEN_TOFU
      tests:
        - name: plain
      """
    And a commit to "main" of "infra" writing "main.tf":
      """
      output "answer" { value = 42 }
      """
    And a commit to "main" of "infra" writing ".infraweave/config.yml":
      """
      test_defaults:
        terraform_workflow_tool: OPEN_TOFU
      tests:
        - name: outputs
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"outputs","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through B
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    Then it answers 201
    And the answer's state is '"PENDING"'
    And the answer's id is kept as the version "tested"
    And token "h" eventually reads the version "tested" of "terraform-aws-vpc" naming 1 run through A
    And the answer's state is '"PENDING"'
    And the answer's run 1 is kept as "plain"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/run?id={plain}" through A
    Then it answers 200
    And the answer's type is '"TESTING"'
    And the answer's title is '"plain"'
    And the answer's expectFailure is 'false'
    And token "h" eventually reads the run "plain" of the module "terraform-aws-vpc" as "FINISHED" through B
    And the answer's run history is "QUEUED,READY,PREPARING,INITIALIZING,PLANNING,APPLYING,DESTROYING,FINISHED"
    And token "h" eventually reads the version "tested" of "terraform-aws-vpc" as "ACTIVE" through A
    And the outbox holds the version "tested"'s module_version events of the states "ACTIVE"
    When token "h" sends "POST /api/v1/modules/terraform-default-outputs/versions" with '{"version":"0.1.0"}' through A
    Then the answer's id is kept as the version "empty"
    And token "h" eventually reads the version "empty" of "terraform-default-outputs" naming 1 run through B
    And the answer's run 1 is kept as "outputs"
    And token "h" eventually reads the run "outputs" of the module "terraform-default-outputs" as "FINISHED" through B
    And token "h" eventually reads the version "empty" of "terraform-default-outputs" as "ACTIVE" through A

  @docker @tofu @op:policyAttach @case:success
  Scenario: A release starts a run on the stack its trigger policy names
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the head of "main" of "infra" is kept as "seed"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "legacy" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Web","repository":"infra","repositoryURL":"{infra.url}","branch":"main","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And it answers 201
    And token "h" eventually reads the stack "web" tracking the commit kept as "seed" through A
    And token "h" sends "POST /api/v1/policies" with '{"name":"Roll out","type":"TRIGGER","space":"legacy","body":"package infraweave\ntrigger contains \"web\"\n"}' through A
    And it answers 201
    And the answer's id names "policy"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{policy}" through B
    And it answers 200
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    Then it answers 201
    And the answer's id is kept as the version "released"
    And token "h" eventually reads the version "released" of "terraform-aws-vpc" as "ACTIVE" through A
    And token "h" eventually reads the single policy-triggered run of stack "web" from stack "terraform-aws-vpc" run "released" as "child" through A
    And the outbox holds the version "released"'s module_version events of the states "ACTIVE"

  @docker @tofu @op:versionCreate @op:moduleVersion @op:moduleRun @case:success
  Scenario: A module with a runner image is parsed by a run
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And a commit to "main" of "terraform-aws-vpc" writing "main.tf":
      """
      variable "cidr" {}

      output "id" { value = var.cidr }
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}","runnerImage":"{runner.opentofu}"}}' through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    Then it answers 201
    And the answer's state is '"PENDING"'
    And the answer's metadata is 'null'
    And the answer's metadataParsingRun is kept as the run "parse", and its commit's message as "message"
    And the answer's id is kept as the version "parsed"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/run?id={parse}" through A
    Then it answers 200
    And the answer's type is '"PARSE"'
    And the answer's title is '"{message}"'
    And token "h" eventually reads the run "parse" of the module "terraform-aws-vpc" as "FINISHED" through B
    And the answer's run history is "QUEUED,READY,PREPARING,PERFORMING,FINISHED"
    And token "h" eventually reads the version "parsed" of "terraform-aws-vpc" as "ACTIVE" through A
    And the answer's metadataParsingRun.id is '"{parse}"'
    And the answer's metadata.root.inputs lists the name "cidr"
    And the answer's metadata.root.outputs lists the name "id"

  @op:moduleRun @case:denial
  Scenario: A module's run in a space the caller cannot read answers as one that does not exist
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{team}" through A
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/run?id=01JBQ6Q4V2ZK5Y3W8N7M6P5R4T" through B
    Then it answers a 404 problem "not-found"

  @op:moduleRun @case:failure
  Scenario: A stack's run is no run of a module
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the head of "main" of "infra" is kept as "seed"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","repositoryURL":"{infra.url}","branch":"main","space":"legacy"},"manageState":false}' through B
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "stackrun"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/run?id={stackrun}" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/run?id=01JBQ6Q4V2ZK5Y3W8N7M6P5R4T" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/run?id=nope" through B
    Then it answers a 404 problem "not-found"

  @docker @tofu @op:moduleRun @case:success
  Scenario: A negative test case is expected to fail
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And a commit to "main" of "terraform-aws-vpc" writing "main.tf":
      """
      resource "terraform_data" "this" {}
      """
    And a commit to "main" of "terraform-aws-vpc" writing "examples/broken/main.tf":
      """
      resource "terraform_data" "broken" {
        provisioner "local-exec" {
          command = "exit 1"
        }
      }
      """
    And a commit to "main" of "terraform-aws-vpc" writing "examples/unparsable/main.tf":
      """
      resource "terraform_data" {
      """
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      test_defaults:
        terraform_workflow_tool: OPEN_TOFU
      tests:
        - name: broken
          negative: true
          project_root: examples/broken
        - name: unparsable
          negative: true
          project_root: examples/unparsable
      """
    And the head of "main" of "terraform-aws-vpc" is kept as "negatives"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      test_defaults:
        terraform_workflow_tool: OPEN_TOFU
      tests:
        - name: broken
          project_root: examples/broken
      """
    And the head of "main" of "terraform-aws-vpc" is kept as "plain"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      test_defaults:
        terraform_workflow_tool: OPEN_TOFU
      tests:
        - name: clean
          negative: true
      """
    And the head of "main" of "terraform-aws-vpc" is kept as "clean"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0","commitSha":"{negatives}"}' through B
    Then the answer's id is kept as the version "negatives"
    And token "h" eventually reads the version "negatives" of "terraform-aws-vpc" naming 2 runs through A
    And the answer's run 1 is kept as "broken"
    And the answer's run 2 is kept as "unparsable"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/run?id={broken}" through B
    Then the answer's expectFailure is 'true'
    And the answer's title is '"broken"'
    And token "h" eventually reads the run "broken" of the module "terraform-aws-vpc" as "FAILED" through A
    And the answer's run history ends "APPLYING,DESTROYING,FAILED"
    And token "h" eventually reads the run "unparsable" of the module "terraform-aws-vpc" as "FAILED" through B
    And the answer's run history never names "APPLYING"
    And the answer's run history never names "DESTROYING"
    And token "h" eventually reads the version "negatives" of "terraform-aws-vpc" as "ACTIVE" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0","commitSha":"{plain}"}' through A
    Then the answer's id is kept as the version "plain"
    And token "h" eventually reads the version "plain" of "terraform-aws-vpc" as "FAILED" through B
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.3.0","commitSha":"{clean}"}' through B
    Then the answer's id is kept as the version "clean"
    And token "h" eventually reads the version "clean" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "cleanrun"
    And token "h" eventually reads the run "cleanrun" of the module "terraform-aws-vpc" as "FINISHED" through B
    And token "h" eventually reads the version "clean" of "terraform-aws-vpc" as "FAILED" through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions" through B
    Then the answer lists the versions "0.1.0"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through A
    Then the answer lists the version "0.2.0" as "FAILED"
    And the answer lists the version "0.3.0" as "FAILED"

  @docker @tofu @op:versionTrigger @case:success
  Scenario: A failed version is tested again as a new version
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And a commit to "main" of "terraform-aws-vpc" writing "main.tf":
      """
      variable "fail" {}

      resource "terraform_data" "this" {
        provisioner "local-exec" {
          command = var.fail == "true" ? "exit 1" : "true"
        }
      }
      """
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      test_defaults:
        terraform_workflow_tool: OPEN_TOFU
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/configs" with '{"id":"TF_VAR_fail","type":"ENVIRONMENT_VARIABLE","value":"true","writeOnly":false}' through B
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0"}' through A
    And the answer's id is kept as the version "failed"
    And token "h" eventually reads the version "failed" of "terraform-aws-vpc" as "FAILED" through B
    And the answer's runs name 1 run
    And the answer's run 1 is kept as "first"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/configs/TF_VAR_fail" with '{"type":"ENVIRONMENT_VARIABLE","value":"false","writeOnly":false}' through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{failed}/trigger" through B
    Then it answers 200
    And the answer drew on the expensive budget
    And the answer's id is not the version "failed"
    And the answer's number is '"0.2.0"'
    And the answer's state is '"PENDING"'
    And the answer's triggeredBy is the login of the accountAdmin key
    And the answer's id is kept as the version "again"
    And token "h" eventually reads the version "again" of "terraform-aws-vpc" as "ACTIVE" through A
    And the answer's runs name 1 run
    And the answer's id is not the version "failed"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={failed}" through B
    Then the answer's state is '"FAILED"'
    And the answer's runs name 1 run
    And the answer's run 1 is kept as "still"
    And the run "still" is the run "first"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through A
    Then the answer lists the versions "0.2.0,0.2.0"

  @docker @tofu @op:moduleRun @case:success
  Scenario: A module in a subdirectory is tested from its own root
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And a commit to "main" of "terraform-aws-vpc" writing "network/main.tf":
      """
      variable "cidr" { default = "10.0.0.0/16" }
      """
    And a commit to "main" of "terraform-aws-vpc" writing "network/examples/default/main.tf":
      """
      resource "terraform_data" "this" {}
      """
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      module_version: 9.9.0
      """
    And a commit to "main" of "terraform-aws-vpc" writing "network/.infraweave/config.yml":
      """
      module_version: 1.0.0
      test_defaults:
        terraform_workflow_tool: OPEN_TOFU
        before_init:
          - ls ../..
        before_plan:
          - echo before-plan-ran
      tests:
        - name: default
          project_root: examples/default
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}","projectRoot":"network"}}' through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{}' through B
    Then it answers 201
    And the answer's number is '"1.0.0"'
    And the answer's id is kept as the version "rooted"
    And token "h" eventually reads the version "rooted" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "default"
    And token "h" eventually reads the run "default" of the module "terraform-aws-vpc" as "FINISHED" through B
    And token "h" reads the run "default"'s INITIALIZING log through A, which holds "examples\nmain.tf" and not "network"
    And token "h" reads the run "default"'s PLANNING log through B, which holds "before-plan-ran" and not "network"
    And token "h" eventually reads the version "rooted" of "terraform-aws-vpc" as "ACTIVE" through A

  @op:moduleRunsInRange @case:success
  Scenario: A reader lists a module's runs created in a range, newest first
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "first"
    And token "h" eventually reads the version "first" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "older"
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0"}' through A
    And the answer's id is kept as the version "second"
    And token "h" eventually reads the version "second" of "terraform-aws-vpc" naming 1 run through B
    And the answer's run 1 is kept as "newer"
    And 1 hour passes for the run "older"
    And token "h" sends "GET /api/v1/modules/terraform-aws-vpc/run?id={older}" through A
    And the creation second of the run "older" is kept as "t1"
    And token "h" sends "GET /api/v1/modules/terraform-aws-vpc/run?id={newer}" through B
    And the creation second of the run "newer" is kept as "t2"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/runs-in-range?start={t1}&end={t2_after}" through A
    Then it answers 200
    And the answer lists the runs "newer,older"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/runs-in-range?start={t1}&end={t2}" through B
    Then it answers 200
    And the answer lists the runs "older"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/runs-in-range?start={t1}&end={t2_after}&limit=1" through A
    Then it answers 200
    And the answer lists the runs "newer"

  @op:moduleRunsInRange @case:denial
  Scenario: The runs of a module the caller cannot read answer as a module that does not exist
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{team}" through A
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/runs-in-range?start=1700000000&end=1700000001" through B
    Then it answers a 404 problem "not-found"

  @op:moduleRunsInRange @case:failure
  Scenario: A range of a module's runs holds only when it ends after it starts, at most eight days later
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/runs-in-range?start=1700000000&end=1700691200" through B
    Then it answers 200
    And the answer's items is '[]'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/runs-in-range?start=1700000000&end=1700691201" through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "#/query/end" as "rule"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/runs-in-range?start=1700000001&end=1700000000" through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "#/query/end" as "rule"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/runs-in-range?start=yesterday&end=1700000000" through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "#/query/start" as "format"

  @op:moduleSearchModuleVersionsSuggestions @op:moduleSearchModuleVersions @case:success
  Scenario: A version's test cases order the version search
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the head of "main" of "terraform-aws-vpc" is kept as "untested"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: first
        - name: second
      """
    And the head of "main" of "terraform-aws-vpc" is kept as "tested"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.2.0","commitSha":"{tested}"}' through B
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0","commitSha":"{untested}"}' through A
    When token "h" asks which fields search the versions of "terraform-aws-vpc" through B
    Then it answers 200
    And the answer names the search fields "committedAt:orderable, createdAt:orderable, createdBy:STRING:orderable:filterable, number:orderable, state:ENUM:filterable, tests:orderable"
    When token "h" searches the versions of "terraform-aws-vpc" with '{"first":50,"orderBy":[{"field":"tests","direction":"ASC"}]}' through A
    Then it answers 200
    And the answer's edges are the versions "0.1.0, 0.2.0"
    When token "h" searches the versions of "terraform-aws-vpc" with '{"first":50,"orderBy":[{"field":"tests","direction":"DESC"}]}' through B
    Then it answers 200
    And the answer's edges are the versions "0.2.0, 0.1.0"
    And token "h" searching the versions of "terraform-aws-vpc" by tests through A in pages of 1 finds "0.1.0, 0.2.0" forwards and back

  @op:moduleVersion @case:success
  Scenario: A version waits for a worker and fails when none comes
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "waiting"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" naming 1 run through A
    And the answer's state is '"PENDING"'
    And the answer's run 1 is kept as "unpicked"
    When 1 day passes for the run "unpicked"
    And the "run.timers" periodic task falls due
    Then token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={waiting}" through B
    And the answer's state is '"PENDING"'
    When 2 days pass for the run "unpicked"
    And the "run.timers" periodic task falls due
    Then token "h" eventually reads the run "unpicked" of the module "terraform-aws-vpc" as "CANCELED" through A
    And the answer's last state transition's note is "not picked up within 2 days"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" as "FAILED" through B

  @terraform @op:registryModuleVersions @op:registryModuleDownload @case:success
  Scenario: terraform init installs a module version with an API key token, and cannot resolve it once it is yanked
    Given two infraweave servers, A and B, on one database, behind the registry's HTTPS front
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And the head of "main" of "terraform-aws-vpc" is kept as "head"
    And token "h" releases the versions "0.5.0, 1.0.0" of "terraform-aws-vpc" through A
    When terraform init of "acme/vpc/aws" version "1.0.0" with the API key token of the accountAdmin key, in the workspace "first", exits 0
    Then the workspace "first" installed "acme/vpc/aws" version "1.0.0" as the module "m", holding the files of "terraform-aws-vpc" at "head"
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{v1.0.0}/yank" with '{"note":"Leaks a bucket."}' through B
    And it answers 200
    When terraform init of "acme/vpc/aws" version "1.0.0" with the API key token of the accountAdmin key, in the workspace "second", exits 1
    Then the output of the workspace "second" holds "Unresolvable module version constraint"
    And the output of the workspace "second" holds "The newest available version is 0.5.0"

  @tofu @op:registryModuleVersions @op:registryModuleDownload @case:success
  Scenario: tofu init installs a module version with an API key token, and cannot resolve it once it is yanked
    Given two infraweave servers, A and B, on one database, behind the registry's HTTPS front
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And the head of "main" of "terraform-aws-vpc" is kept as "head"
    And token "h" releases the versions "0.5.0, 1.0.0" of "terraform-aws-vpc" through A
    When tofu init of "acme/vpc/aws" version "1.0.0" with the API key token of the accountAdmin key, in the workspace "first", exits 0
    Then the workspace "first" installed "acme/vpc/aws" version "1.0.0" as the module "m", holding the files of "terraform-aws-vpc" at "head"
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{v1.0.0}/yank" with '{"note":"Leaks a bucket."}' through B
    And it answers 200
    When tofu init of "acme/vpc/aws" version "1.0.0" with the API key token of the accountAdmin key, in the workspace "second", exits 1
    Then the output of the workspace "second" holds "Unresolvable module version constraint"
    And the output of the workspace "second" holds "The newest available version is 0.5.0"

  # terraform login and tofu login store their token in
  # ~/.terraform.d/credentials.tfrc.json, which init reads for the
  # registry host; the token is the login protocol's, from a member's
  # browser session.
  # ref: report 15 § 9.5
  @oidc @terraform @tofu @op:terraformLoginToken @op:registryModuleVersions @op:registryModuleDownload @case:success
  Scenario Outline: A stored login installs a module
    Given two infraweave servers, A and B, on one database, behind the registry's HTTPS front
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And the head of "main" of "terraform-aws-vpc" is kept as "head"
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the browser opens the CLI's Terraform login through A
    And the browser is sent to the CLI's listener with the state "s1" and a code
    And the CLI redeems the code through B as token "cli"
    When <tool> init of "acme/vpc/aws" version "1.0.0" with the stored login of token "cli", in the workspace "first", exits 0
    Then the workspace "first" installed "acme/vpc/aws" version "1.0.0" as the module "m", holding the files of "terraform-aws-vpc" at "head"

    Examples:
      | tool      |
      | terraform |
      | tofu      |

  @terraform @op:registryModuleDownload @op:registryFileDownload @case:success
  Scenario: terraform init installs a module version through the server in proxy mode
    Given two infraweave servers, A and B, on one database, behind the registry's HTTPS front, with the settings '{"registry":{"download":{"mode":"proxy"}}}'
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And the head of "main" of "terraform-aws-vpc" is kept as "head"
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    When terraform init of "acme/vpc/aws" version "1.0.0" with the API key token of the accountAdmin key, in the workspace "first", exits 0
    Then the workspace "first" installed "acme/vpc/aws" version "1.0.0" as the module "m", holding the files of "terraform-aws-vpc" at "head"

  @tofu @op:registryModuleDownload @op:registryFileDownload @case:success
  Scenario: tofu init installs a module version through the server in proxy mode
    Given two infraweave servers, A and B, on one database, behind the registry's HTTPS front, with the settings '{"registry":{"download":{"mode":"proxy"}}}'
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And the head of "main" of "terraform-aws-vpc" is kept as "head"
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    When tofu init of "acme/vpc/aws" version "1.0.0" with the API key token of the accountAdmin key, in the workspace "first", exits 0
    Then the workspace "first" installed "acme/vpc/aws" version "1.0.0" as the module "m", holding the files of "terraform-aws-vpc" at "head"

  # Sharing. moduleShare replaces a module's whole set of shares: spaces
  # of its account, and accounts of its organization. Replacement, the
  # refused delete of a space a module is shared to and the refusals'
  # messages are drafted: they wait on the captures C364 and C365.
  # ref: decision 0014 § "Sharing"

  @op:moduleShare @case:success
  Scenario: A module's admin shares it with other spaces of its account, each share replacing the whole set
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Source","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "s"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Target","description":"","inheritEntities":false,"parentSpace":"{top}"}' through B
    And the answer's id is the space "t"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Other","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "u"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{s}" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["{t}"],"accounts":[]}' through B
    Then it answers 200
    And the answer lists the module shares "terraform-aws-vpc acme/{s} > acme/{t}"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the answer lists the module shares "terraform-aws-vpc acme/{s} > acme/{t}"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["{u}"],"accounts":[]}' through A
    Then it answers 200
    And the answer lists the module shares "terraform-aws-vpc acme/{s} > acme/{u}"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer lists the module shares "terraform-aws-vpc acme/{s} > acme/{u}"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":[]}' through B
    Then it answers 200
    And the answer lists the module shares ""
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the answer lists the module shares ""

  @op:moduleShare @case:denial
  Scenario: Sharing a module needs admin on its space and Write or SPACE_SHARE_MODULE on each target
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Source","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "s"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Written","description":"","inheritEntities":false,"parentSpace":"{top}"}' through B
    And the answer's id is the space "w"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Hidden","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "x"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Target","description":"","inheritEntities":false,"parentSpace":"{top}"}' through B
    And the answer's id is the space "t"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Administered","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "u"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Granted","description":"","inheritEntities":false,"parentSpace":"{top}"}' through B
    And the answer's id is the space "g"
    And token "h" sends "POST /api/v1/roles" with '{"name":"Module sharers","actions":["SPACE_READ","SPACE_SHARE_MODULE"]}' through A
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{s}" through A
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"net","updateInput":{"branch":"main","space":"{w}"}}' through B
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"edge","updateInput":{"branch":"main","space":"{x}"}}' through A
    And the noRole key is space-admin on the space "{s}"
    And the noRole key is space-reader on the space "{t}"
    And the noRole key is space-writer on the space "{w}"
    And the noRole key is space-admin on the space "{u}"
    And the noRole key is module-sharers on the space "{g}"
    When token "m" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["{t}"],"accounts":[]}' through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "POST /api/v1/modules/terraform-default-net/share" with '{"spaces":["{u}"],"accounts":[]}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "POST /api/v1/modules/terraform-default-edge/share" with '{"spaces":["{u}"],"accounts":[]}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer lists the module shares ""
    When token "m" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["{g}","{u}"],"accounts":[]}' through B
    Then it answers 200
    And the answer lists the module shares "terraform-aws-vpc acme/{s} > acme/{g}, terraform-aws-vpc acme/{s} > acme/{u}"

  @op:moduleShare @case:failure
  Scenario: A share names spaces of the module's account and a module that exists
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Target","description":"","inheritEntities":false,"parentSpace":"{top}"}' through B
    And the answer's id is the space "t"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["{t}"],"accounts":[]}' through B
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["nowhere"],"accounts":[]}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/spaces/0" as "not-found"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer lists the module shares "terraform-aws-vpc acme/{top} > acme/{t}"
    When token "h" sends "POST /api/v1/modules/absent/share" with '{"spaces":["{t}"],"accounts":[]}' through A
    Then it answers a 404 problem "not-found"

  @op:moduleShare @case:failure
  Scenario: With module-sharing switched off a module is not shared
    Given the installation switches off the features "module-sharing"
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["{top}"],"accounts":[]}' through B
    Then it answers a 403 problem "feature-disabled"

  @op:moduleShare @op:sharedModulesV2 @case:failure
  Scenario: An organization on the Free tier with billing on shares no module and lists none shared
    Given two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through B for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "op" gives the accountAdmin organization the tier "Free" through A
    And token "op" turns billing on through A
    And the tier read through A with token "h" is the tier "Free" as token "op" reads it through A
    And the tier read through B with token "h" is the tier "Free" as token "op" reads it through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["{top}"],"accounts":[]}' through B
    Then it answers a 403 problem "feature-not-in-tier"
    When token "h" sends "GET /api/v1/shared-modules-v2" through A
    Then it answers a 403 problem "feature-not-in-tier"

  # Drafted: waits on the capture C364.
  @op:spaceDelete @case:failure
  Scenario: A space a module is shared to is not deleted until the share is removed
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Other","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "u"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["{u}"],"accounts":[]}' through B
    When token "h" sends "DELETE /api/v1/spaces/{u}" through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "still holds entities"
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":[]}' through B
    When token "h" sends "DELETE /api/v1/spaces/{u}" through A
    Then it answers 200

  # A consumer reads only the share's members and resolves the module
  # through the registry protocol; the members it reads wait on the
  # capture C366.
  # ref: decision 0014 § "Sharing"
  @op:sharedModulesV2 @case:success
  Scenario: A reader of a space a module is shared to lists the share and reads nothing else of the module
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Source","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "s"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Target","description":"","inheritEntities":false,"parentSpace":"{top}"}' through B
    And the answer's id is the space "t"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{s}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["{t}"],"accounts":[]}' through B
    And the noRole key is space-reader on the space "{t}"
    When token "m" sends "GET /api/v1/shared-modules-v2" through B
    Then it answers 200
    And the answer lists the module shares "terraform-aws-vpc acme/{s} > acme/{t}"
    And the answer's module shares hold only the members a consumer reads
    And the answer's module share 0's from.space is '{"id":"{s}","name":"Source","parentSpace":"{top}"}'
    And the answer's module share 0's from.account is '{"subdomain":"acme"}'
    And the answer's module share 0's to.account is '{"subdomain":"acme"}'
    And the answer's module share 0's module.id is '"terraform-aws-vpc"'
    And the answer's module share 0's module.name is '"vpc"'
    And the answer's module share 0's module.labels is '[]'
    And the answer's module share 0's module.latest.number is '"1.0.0"'
    And the answer's module share 0's module.current.number is '"1.0.0"'
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/versions" through B
    Then it answers a 404 problem "not-found"
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":[]}' through A
    When token "m" sends "GET /api/v1/shared-modules-v2" through A
    Then it answers 200
    And the answer lists the module shares ""

  @op:sharedModulesV2 @case:denial
  Scenario: A caller with no credential lists no shared module
    Given two infraweave servers, A and B, on one database
    Then "GET /api/v1/shared-modules-v2" with no credential through A answers a 401 problem "unauthenticated"

  @op:sharedModulesV2 @case:failure
  Scenario: The shared modules list answers 503 while PostgreSQL is down
    Given a running infraweave server on a PostgreSQL of its own
    When the accountAdmin key is exchanged through A for token "seen"
    And its PostgreSQL stops
    Then "GET /api/v1/shared-modules-v2" through A with token "seen" answers a 503 problem "service-unavailable"

  # A share to another account of the organization admits every principal
  # of that account, which waits on the capture C366; an account outside
  # the organization is refused as an unknown one is.
  # ref: decision 0014 § "Sharing"; decision 0007 § "Tenancy"
  @op:moduleShare @op:sharedModulesV2 @case:success
  Scenario: A module is shared with another account of its organization, which lists it and reads nothing else of the source account
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the otherAccount key is exchanged through B for token "b"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Source","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "s"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{s}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{s}"},"manageState":false}' through A
    And it answers 201
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":["acme-dev"]}' through B
    Then it answers 200
    And the answer lists the module shares "terraform-aws-vpc acme/{s} > acme-dev"
    When token "b" sends "GET /api/v1/shared-modules-v2" through A
    Then it answers 200
    And the answer lists the module shares "terraform-aws-vpc acme/{s} > acme-dev"
    And the answer's module shares hold only the members a consumer reads
    And the answer's module share 0's from.account is '{"subdomain":"acme"}'
    And the answer's module share 0's to.account is '{"subdomain":"acme-dev"}'
    And the answer's module share 0's module.latest.number is '"1.0.0"'
    When token "b" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then it answers a 404 problem "not-found"
    When token "b" sends "GET /api/v1/modules/terraform-aws-vpc/versions" through A
    Then it answers a 404 problem "not-found"
    When token "b" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={v1.0.0}" through B
    Then it answers a 404 problem "not-found"
    When token "b" sends "GET /api/v1/modules/terraform-aws-vpc/run?id={v1.0.0}" through A
    Then it answers a 404 problem "not-found"
    When token "b" sends "GET /api/v1/stacks/infra" through B
    Then it answers a 404 problem "not-found"

  @op:moduleShare @case:failure
  Scenario: A module is shared with no account outside its organization, which is refused as an unknown account is
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And the otherOrg key is exchanged through A for token "g"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":["globex"]}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/accounts/0" as "not-found"
    And the problem is kept as "another organization's"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":["no-such-account"]}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem is the one kept as "another organization's" with "no-such-account" in place of "globex"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer lists the module shares ""

  @terraform @tofu @op:registryModuleVersions @op:registryModuleDownload @case:success
  Scenario Outline: <tool> init in an account a module is shared with installs it, and cannot once the share is removed
    Given two infraweave servers, A and B, on one database, behind the registry's HTTPS front
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And the head of "main" of "terraform-aws-vpc" is kept as "head"
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And the otherAccount key is exchanged through B for token "b"
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":["acme-dev"]}' through B
    And it answers 200
    When <tool> init of "acme/vpc/aws" version "1.0.0" with the API key token of the otherAccount key, in the workspace "first", exits 0
    Then the workspace "first" installed "acme/vpc/aws" version "1.0.0" as the module "m", holding the files of "terraform-aws-vpc" at "head"
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":[]}' through A
    When <tool> init of "acme/vpc/aws" version "1.0.0" with the API key token of the otherAccount key, in the workspace "second", exits 1

    Examples:
      | tool      |
      | terraform |
      | tofu      |

  # Publication cannot be undone; the second modulePublish waits on the
  # capture C368.
  # ref: decision 0014 § "Sharing"
  @op:modulePublish @op:module @case:success
  Scenario: A module's admin publishes it, and publishing it again answers it again
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/publish" through B
    Then it answers 200
    And the answer's public is 'true'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/publish" through A
    Then it answers 200
    And the answer's public is 'true'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer's public is 'true'

  @op:modulePublish @case:denial
  Scenario: A writer of a module's space does not publish it
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{team}" through A
    And the noRole key is exchanged through A for token "m"
    And the noRole key is space-writer on the space "{team}"
    When token "m" sends "POST /api/v1/modules/terraform-aws-vpc/publish" through B
    Then it answers a 403 problem "forbidden"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the answer's public is 'false'

  @op:modulePublish @case:failure
  Scenario: Publishing a module that does not exist answers not found
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/publish" through A
    Then it answers a 404 problem "not-found"

  @terraform @tofu @op:registryModuleVersions @op:registryModuleDownload @case:success
  Scenario Outline: <tool> init with no credential installs a published module's version
    Given two infraweave servers, A and B, on one database, behind the registry's HTTPS front
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And the head of "main" of "terraform-aws-vpc" is kept as "head"
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/publish" through B
    And it answers 200
    When <tool> init of "acme/vpc/aws" version "1.0.0" with no credential, in the workspace "first", exits 0
    Then the workspace "first" installed "acme/vpc/aws" version "1.0.0" as the module "m", holding the files of "terraform-aws-vpc" at "head"

    Examples:
      | tool      |
      | terraform |
      | tofu      |

  # Spacelift's schema says public modules cannot be deleted and gives no
  # message; the answer waits on the capture C368.
  # ref: decision 0014 § "Sharing"
  @op:moduleDelete @op:modulePublish @case:failure
  Scenario: A public module is not deleted, and stays installable with no credential
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/publish" through B
    And it answers 200
    When token "h" sends "DELETE /api/v1/modules/terraform-aws-vpc" through B
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names "A public module cannot be deleted."
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with no credential through A
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"

  @op:moduleDelete @case:success
  Scenario: An unpublished module with an active version is deleted
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    When token "h" sends "DELETE /api/v1/modules/terraform-aws-vpc" through B
    Then it answers 200
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then it answers a 404 problem "not-found"

  # sharedAccounts writes the account side of a module's shares and leaves
  # its spaces alone. A PUT without the member removes the account shares
  # and a PATCH without it keeps them, which waits on the capture C367.
  # ref: decision 0014 § "Sharing"; decision 0022 § "Updates"
  @op:moduleUpdateV2 @op:sharedModulesV2 @op:registryModuleVersions @case:success
  Scenario: A PUT's sharedAccounts shares a module with other accounts of its organization, and leaves its spaces alone
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the otherAccount key is exchanged through B for token "b"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Target","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "t"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["{t}"],"accounts":[]}' through B
    And it answers 200
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","sharedAccounts":["acme-dev"]}' through A
    Then it answers 200
    And the answer's sharedAccounts is '["acme-dev"]'
    And the answer lists the module shares "terraform-aws-vpc acme/{top} > acme/{t}, terraform-aws-vpc acme/{top} > acme-dev"
    When token "b" sends "GET /api/v1/shared-modules-v2" through B
    Then the answer lists the module shares "terraform-aws-vpc acme/{top} > acme-dev"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the otherAccount key through A
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","sharedAccounts":[]}' through B
    Then the answer's sharedAccounts is '[]'
    And the answer lists the module shares "terraform-aws-vpc acme/{top} > acme/{t}"
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","sharedAccounts":["acme-dev"]}' through A
    And token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main"}' through B
    Then it answers 200
    And the answer's sharedAccounts is '[]'
    When token "b" sends "GET /api/v1/shared-modules-v2" through A
    Then the answer lists the module shares ""

  @op:modulePatch @op:sharedModulesV2 @op:moduleShare @case:success
  Scenario: A PATCH's sharedAccounts shares a module, and a PATCH without it keeps the shares
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the otherAccount key is exchanged through B for token "b"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "PATCH /api/v1/modules/terraform-aws-vpc" with '{"sharedAccounts":["acme-dev"]}' through A
    Then it answers 200
    And the answer's sharedAccounts is '["acme-dev"]'
    When token "b" sends "GET /api/v1/shared-modules-v2" through B
    Then the answer lists the module shares "terraform-aws-vpc acme/{top} > acme-dev"
    When token "h" sends "PATCH /api/v1/modules/terraform-aws-vpc" with '{"description":"Network"}' through B
    Then it answers 200
    And the answer's sharedAccounts is '["acme-dev"]'
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":[]}' through A
    And it answers 200
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":["acme-dev"]}' through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer's sharedAccounts is '["acme-dev"]'

  @op:modulePatch @case:failure
  Scenario: sharedAccounts names no account outside the module's organization, which is refused as an unknown one is
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the otherOrg key is exchanged through B for token "g"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "PATCH /api/v1/modules/terraform-aws-vpc" with '{"sharedAccounts":["globex"]}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/sharedAccounts/0" as "not-found"
    And the problem is kept as "another organization's"
    When token "h" sends "PATCH /api/v1/modules/terraform-aws-vpc" with '{"sharedAccounts":["no-such-account"]}' through B
    Then the problem is the one kept as "another organization's" with "no-such-account" in place of "globex"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the answer's sharedAccounts is '[]'

  @op:moduleCreate @op:sharedModulesV2 @case:success
  Scenario: A create whose updateInput names sharedAccounts answers a module shared with them
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the otherAccount key is exchanged through B for token "b"
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{top}","sharedAccounts":["acme-dev"]}}' through A
    Then it answers 201
    And the answer's sharedAccounts is '["acme-dev"]'
    When token "b" sends "GET /api/v1/shared-modules-v2" through B
    Then the answer lists the module shares "terraform-aws-vpc acme/{top} > acme-dev"

  @op:moduleUpdateV2 @op:moduleCreate @case:failure
  Scenario: With module-sharing switched off a module names no shared account, and an empty or absent sharedAccounts is accepted
    Given the installation switches off the features "module-sharing"
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the otherAccount key is exchanged through B for token "b"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","sharedAccounts":["acme-dev"]}' through A
    Then it answers a 403 problem "feature-disabled"
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","sharedAccounts":[]}' through B
    Then it answers 200
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main"}' through A
    Then it answers 200

  # A search with returnModuleSharing lists the modules shared to the
  # caller after its own, each as a consumer reads it; only the name, label
  # and moduleProvider predicates and the full text reach a shared module,
  # whose every other member is empty. What a consumer reads waits on the
  # capture C366.
  # ref: decision 0014 § "Sharing"
  @op:searchModules @op:searchModulesSuggestions @op:moduleShare @case:success
  Scenario: A module search with returnModuleSharing lists the modules shared to the caller after its own, as a consumer reads them
    Given a Git repository "terraform-aws-dns" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through B for token "m"
    And the otherAccount key is exchanged through B for token "b"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Source","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "s"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Target","description":"","inheritEntities":false,"parentSpace":"{top}"}' through B
    And the answer's id is the space "t"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{s}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And token "h" creates a module from the Git repository "terraform-aws-dns" in the space "{t}" through B
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["{t}"],"accounts":["acme-dev"]}' through A
    And it answers 200
    And the noRole key is space-reader on the space "{t}"
    When token "m" sends "POST /api/v1/modules/search" with '{"input":{},"returnModuleSharing":true}' through A
    Then it answers 200
    And the answer lists the modules "terraform-aws-dns, terraform-aws-vpc"
    And the answer's edge 1's node is a consumer's view of a shared module
    And the answer's edge 1's node's ownerSubdomain is '"acme"'
    And the answer's edge 1's node's name is '"vpc"'
    And the answer's edge 1's node's terraformProvider is '"aws"'
    And the answer's edge 1's node's space is '"{s}"'
    And the answer's edge 1's node's latest.number is '"1.0.0"'
    And the answer's edge 0's node's branch is '"main"'
    When token "m" sends "POST /api/v1/modules/search" with '{"input":{}}' through B
    Then the answer lists the modules "terraform-aws-dns"
    When token "m" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"name","constraint":{"stringMatches":["vp*"]}}]},"returnModuleSharing":true}' through A
    Then the answer lists the modules "terraform-aws-vpc"
    When token "m" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"branch","constraint":{"stringEquals":["main"]}}]},"returnModuleSharing":true}' through B
    Then the answer lists the modules "terraform-aws-dns"
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{},"returnModuleSharing":true}' through A
    Then the answer lists the modules "terraform-aws-dns, terraform-aws-vpc"
    And the answer's edge 1's node's branch is '"main"'
    When token "b" sends "POST /api/v1/modules/search" with '{"input":{},"returnModuleSharing":true}' through B
    Then it answers 200
    And the answer lists the modules "terraform-aws-vpc"
    And the answer's edge 0's node is a consumer's view of a shared module
    And the answer's edge 0's node's ownerSubdomain is '"acme"'
    When token "m" sends "POST /api/v1/modules/search/suggestions" with '{"input":{},"returnModuleSharing":true}' through A
    Then it answers 200
    And the answer's filteredCount is '2'
    When token "m" sends "POST /api/v1/modules/search/suggestions" with '{"input":{}}' through B
    Then the answer's filteredCount is '1'
    When token "b" sends "POST /api/v1/modules/search/suggestions" with '{"input":{},"returnModuleSharing":true}' through A
    Then the answer's filteredCount is '1'
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":[]}' through B
    And it answers 200
    When token "m" sends "POST /api/v1/modules/search" with '{"input":{},"returnModuleSharing":true}' through A
    Then the answer lists the modules "terraform-aws-dns"
    When token "b" sends "POST /api/v1/modules/search" with '{"input":{},"returnModuleSharing":true}' through B
    Then the answer lists the modules ""
    When token "b" sends "POST /api/v1/modules/search/suggestions" with '{"input":{},"returnModuleSharing":true}' through A
    Then the answer's filteredCount is '0'

  @gitlab
  Scenario: A push that names a free version number releases it
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a GitLab user "dev" with a token kept as "tok"
    And a GitLab project "acme/platform/terraform-aws-vpc" that "dev" maintains, its head of "main" kept as "initial"
    And the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "seed":
      | main.tf                | terraform {}          |
      | .infraweave/config.yml | module_version: 0.1.0 |
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Modules","spaceID":"{top}","isDefault":true}}' through A
    And it answers 201
    And the answer's id names "integration"
    And the GitLab webhook secret is kept privately
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","updateInput":{"branch":"main","space":"{top}"}}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{}' through B
    And it answers 201
    And the answer's id is kept as the version "first"
    And token "h" eventually reads the version "first" of "terraform-aws-vpc" as "ACTIVE" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","namespace":"acme/platform","repository":"terraform-aws-vpc","branch":"main","provider":"GITLAB","space":"{top}","vendorConfig":{"terraform":{}}},"manageState":true}' through B
    And it answers 201
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "bump":
      | .infraweave/config.yml | module_version: 0.2.0 |
    And GitLab pushes "bumpPush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "seed" to "bump" on "main" through A
    Then it answers 202
    And token "h" eventually lists the version "0.2.0" of "terraform-aws-vpc" at the commit "bump" with no triggeredBy, kept as the version "bumped", through B
    And token "h" eventually reads the version "bumped" of "terraform-aws-vpc" as "ACTIVE" through A
    And GitLab push "bumpPush" for integration "integration" settles with 1 runs and 2 stack jobs
    And stack "infra" has exactly 1 event runs for commit "bump"
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "readme":
      | README.md | A VPC. |
    And GitLab pushes "readmePush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "bump" to "readme" on "main" through B
    Then it answers 202
    And GitLab push "readmePush" for integration "integration" settles with 1 runs and 2 stack jobs
    And stack "infra" has exactly 1 event runs for commit "readme"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through A
    Then it answers 200
    And the answer lists the versions "0.2.0, 0.1.0"
    When the GitLab project "acme/platform/terraform-aws-vpc" branches "feature" from "readme"
    And the GitLab project "acme/platform/terraform-aws-vpc" commits files on "feature" as "featureBump":
      | .infraweave/config.yml | module_version: 0.3.0 |
    And GitLab pushes "featurePush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "readme" to "featureBump" on "feature" through A
    Then it answers 202
    And GitLab push "featurePush" for integration "integration" settles with 1 runs and 2 stack jobs
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through B
    Then it answers 200
    And the answer lists the versions "0.2.0, 0.1.0"

  @gitlab
  Scenario: A module in a subdirectory is released only by a push that touches it
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a GitLab user "dev" with a token kept as "tok"
    And a GitLab project "acme/platform/terraform-aws-vpc" that "dev" maintains, its head of "main" kept as "initial"
    And the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "seed":
      | .infraweave/config.yml         | module_version: 9.9.0 |
      | network/main.tf                | terraform {}          |
      | network/.infraweave/config.yml | module_version: 0.3.0 |
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Modules","spaceID":"{top}","isDefault":true}}' through A
    And it answers 201
    And the answer's id names "integration"
    And the GitLab webhook secret is kept privately
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","updateInput":{"branch":"main","space":"{top}","projectRoot":"network"}}' through A
    And it answers 201
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "readme":
      | README.md | A VPC. |
    And GitLab pushes "readmePush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "seed" to "readme" on "main" through A
    Then it answers 202
    And GitLab push "readmePush" for integration "integration" settles with 0 runs and 1 stack jobs
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through B
    Then it answers 200
    And the answer lists the versions ""
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "network":
      | network/main.tf | terraform { required_version = ">= 1.5" } |
    And GitLab pushes "networkPush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "readme" to "network" on "main" through B
    Then it answers 202
    And token "h" eventually lists the version "0.3.0" of "terraform-aws-vpc" at the commit "network" with no triggeredBy, kept as the version "network", through A
    And GitLab push "networkPush" for integration "integration" settles with 0 runs and 1 stack jobs
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through B
    Then it answers 200
    And the answer lists the versions "0.3.0"

  @gitlab
  Scenario: A module's push policy holds a release back and names its number
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"{top}","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a GitLab user "dev" with a token kept as "tok"
    And a GitLab project "acme/platform/terraform-aws-vpc" that "dev" maintains, its head of "main" kept as "initial"
    And the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "seed":
      | main.tf                | terraform {}                                      |
      | .infraweave/config.yml | module_version: 0.2.0\ntests:\n  - name: plain\n |
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Modules","spaceID":"{top}","isDefault":true}}' through A
    And it answers 201
    And the answer's id names "integration"
    And the GitLab webhook secret is kept privately
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","updateInput":{"branch":"main","space":"{top}","workerPool":"{pool}"}}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/policies" with '{"name":"Hold","type":"GIT_PUSH","space":"{top}","body":"package infraweave\nignore := true\nsample := true\n"}' through B
    And it answers 201
    And the answer's id names "hold"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{hold}" through A
    And it answers 200
    And the answer's id names "holding"
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "bump":
      | .infraweave/config.yml | module_version: 0.3.0\ntests:\n  - name: plain\n |
    And GitLab pushes "bumpPush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "seed" to "bump" on "main" through A
    Then it answers 202
    And token "h" eventually reads a GIT_PUSH sample of policy "hold" whose input's module id is "terraform-aws-vpc" through B
    And GitLab push "bumpPush" for integration "integration" settles with 0 runs and 1 stack jobs
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through A
    Then it answers 200
    And the answer lists the versions ""
    When token "h" sends "DELETE /api/v1/policy-attachments/{holding}" through B
    And it answers 200
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{}' through A
    Then it answers 201
    And the answer's number is '"0.3.0"'
    And the answer's id is kept as the version "released"
    And token "h" eventually reads the version "released" of "terraform-aws-vpc" naming 1 run through B
    And the answer's run 1 is kept as "test"
    And token "h" eventually reads the run "test" of the module "terraform-aws-vpc" as "READY" through A
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Seven","type":"GIT_PUSH","space":"{top}","body":"package infraweave\ntrack := true\nmodule_version := \"7.0.0\"\n"}' through B
    And it answers 201
    And the answer's id names "seven"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{seven}" through A
    And it answers 200
    And the answer's id names "naming"
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "four":
      | .infraweave/config.yml | module_version: 0.4.0\ntests:\n  - name: plain\n |
    And GitLab pushes "fourPush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "bump" to "four" on "main" through B
    Then it answers 202
    And token "h" eventually lists the version "7.0.0" of "terraform-aws-vpc" at the commit "four" with no triggeredBy, kept as the version "seventh", through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through B
    Then it answers 200
    And the answer lists the versions "7.0.0, 0.3.0"
    Given token "h" sends "DELETE /api/v1/policy-attachments/{naming}" through A
    And it answers 200
    And token "h" sends "POST /api/v1/policies" with '{"name":"Cancel","type":"GIT_PUSH","space":"{top}","body":"package infraweave\ncancel contains \"{test}\"\n"}' through B
    And it answers 201
    And the answer's id names "canceling"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{canceling}" through A
    And it answers 200
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "readme":
      | README.md | A VPC. |
    And GitLab pushes "readmePush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "four" to "readme" on "main" through A
    Then it answers 202
    And GitLab push "readmePush" for integration "integration" settles with 0 runs and 1 stack jobs
    And token "h" eventually reads the run "test" of the module "terraform-aws-vpc" as "READY" through B

  @gitlab
  Scenario: A push whose number is no version fails the module's commit status and releases nothing
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a GitLab user "dev" with a token kept as "tok"
    And a GitLab project "acme/platform/terraform-aws-vpc" that "dev" maintains, its head of "main" kept as "initial"
    And the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "seed":
      | main.tf | terraform {} |
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Modules","spaceID":"{top}","isDefault":true}}' through A
    And it answers 201
    And the answer's id names "integration"
    And the GitLab webhook secret is kept privately
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","updateInput":{"branch":"main","space":"{top}"}}' through A
    And it answers 201
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "banana":
      | .infraweave/config.yml | module_version: banana |
    And GitLab pushes "bananaPush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "seed" to "banana" on "main" through B
    Then it answers 202
    And the GitLab project "acme/platform/terraform-aws-vpc" eventually has the commit status "infraweave/terraform-aws-vpc" on "banana" in the state "failed" described "could not parse module version: invalid semantic version"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through A
    Then it answers 200
    And the answer lists the versions ""

  @gitlab
  Scenario: A tag releases a version only through a push policy
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a GitLab user "dev" with a token kept as "tok"
    And a GitLab project "acme/platform/terraform-aws-vpc" that "dev" maintains, its head of "main" kept as "initial"
    And the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "seed":
      | main.tf                        | terraform {}          |
      | network/main.tf                | terraform {}          |
      | network/.infraweave/config.yml | module_version: 0.1.0 |
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Modules","spaceID":"{top}","isDefault":true}}' through A
    And it answers 201
    And the answer's id names "integration"
    And the GitLab webhook secret is kept privately
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","updateInput":{"branch":"main","space":"{top}"}}' through A
    And it answers 201
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "six":
      | README.md | A VPC. |
    And GitLab tags commit "six" of the project "acme/platform/terraform-aws-vpc" as "v0.6.0" in delivery "sixTag" for integration "integration" through A
    Then it answers 202
    And GitLab delivery "sixTag" for integration "integration" settles
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "seven":
      | .infraweave/config.yml | module_version: 0.7.0 |
    And GitLab tags commit "seven" of the project "acme/platform/terraform-aws-vpc" as "v0.7.0" in delivery "sevenTag" for integration "integration" through B
    Then it answers 202
    And GitLab delivery "sevenTag" for integration "integration" settles
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through A
    Then it answers 200
    And the answer lists the versions ""
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Tag release","type":"GIT_PUSH","space":"{top}","body":"package infraweave\nmodule_version := trim_prefix(input.push.tag, \"v\")\ntrack if {\n  input.push.tag != \"\"\n}\npropose := true\nsample := true\n"}' through B
    And it answers 201
    And the answer's id names "tags"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{tags}" through A
    And it answers 200
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "nine":
      | .infraweave/config.yml | module_version: 0.9.0 |
    And GitLab tags commit "nine" of the project "acme/platform/terraform-aws-vpc" as "v1.4.0" in delivery "releaseTag" for integration "integration" through A
    Then it answers 202
    And token "h" eventually lists the version "1.4.0" of "terraform-aws-vpc" at the commit "nine" with no triggeredBy, kept as the version "tagged", through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through A
    Then it answers 200
    And the answer lists the versions "1.4.0"
    Given token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","name":"network","terraformProvider":"aws","updateInput":{"branch":"main","space":"{top}","projectRoot":"network"}}' through B
    And it answers 201
    And token "h" sends "POST /api/v1/policies" with '{"name":"Network tag release","type":"GIT_PUSH","space":"{top}","body":"package infraweave\nmodule_version := trim_prefix(input.push.tag, \"v\")\ntrack if {\n  input.push.tag != \"\"\n}\nsample := true\n"}' through A
    And it answers 201
    And the answer's id names "networkTags"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-network/policies/{networkTags}" through B
    And it answers 200
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "readme":
      | README.md | A VPC and its network. |
    And GitLab tags commit "readme" of the project "acme/platform/terraform-aws-vpc" as "v2.0.0" in delivery "rootTag" for integration "integration" through B
    Then it answers 202
    And token "h" eventually lists the version "2.0.0" of "terraform-aws-vpc" at the commit "readme" with no triggeredBy, kept as the version "rooted", through A
    And GitLab delivery "rootTag" for integration "integration" settles
    And token "h" reads no evaluation record of policy "networkTags" through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-network/versions?includeFailed=true" through A
    Then it answers 200
    And the answer lists the versions ""

  @op:uploadLocalWorkspace @case:success
  Scenario: A writer declares a module's local workspace
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And a local workspace "ws" holding the files:
      | main.tf | terraform {} |
    And a local workspace "other" holding the files:
      | main.tf      | terraform {}       |
      | variables.tf | variable "name" {} |
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/local-workspace-uploads" with '{"size":{ws.size},"sha256":"{ws.sha256}"}' through B
    Then it answers 201
    And the answer's id names "upload"
    And the local workspace "other" is refused at the answer's uploadUrl
    And the local workspace "ws" is put at the answer's uploadUrl

  @op:uploadLocalWorkspace @case:denial
  Scenario: A stack's upload action does not upload for a module
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{team}" through A
    And a local workspace "ws" holding the files:
      | main.tf | terraform {} |
    When token "m" sends "POST /api/v1/stacks/terraform-aws-vpc/local-workspace-uploads" with '{"size":{ws.size},"sha256":"{ws.sha256}"}' through B
    Then it answers a 404 problem "not-found"
    Given the noRole key is space-reader on the space "{team}"
    When token "m" sends "POST /api/v1/stacks/terraform-aws-vpc/local-workspace-uploads" with '{"size":{ws.size},"sha256":"{ws.sha256}"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"MODULE_UPLOAD_LOCAL_WORKSPACE"'
    Given token "h" sends "POST /api/v1/roles" with '{"name":"Stack Uploaders","actions":["SPACE_READ","STACK_UPLOAD_LOCAL_WORKSPACE"]}' through A
    And the noRole key is stack-uploaders on the space "{team}"
    When token "m" sends "POST /api/v1/stacks/terraform-aws-vpc/local-workspace-uploads" with '{"size":{ws.size},"sha256":"{ws.sha256}"}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"MODULE_UPLOAD_LOCAL_WORKSPACE"'

  @op:uploadLocalWorkspace @case:failure
  Scenario: An upload names a stack or a module
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "POST /api/v1/stacks/terraform-aws-nothing/local-workspace-uploads" with '{"size":1,"sha256":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}' through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/local-workspace-uploads" with '{"size":2147483649,"sha256":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}' through B
    Then it answers a 400 problem "invalid-request"
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/local-workspace-uploads" with '{"size":1,"sha256":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a0"}' through A
    Then it answers a 400 problem "invalid-request"

  @docker @tofu @op:versionProposeLocalWorkspace @case:success
  Scenario: A module's uncommitted change is tested
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And a commit to "main" of "terraform-aws-vpc" writing "main.tf":
      """
      resource "terraform_data" "this" {
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}","localPreviewEnabled":true}}' through A
    And a local workspace "ws" holding the files:
      | main.tf                | resource "terraform_data" "this" {}                                              |
      | .infraweave/config.yml | {"test_defaults":{"terraform_workflow_tool":"OPEN_TOFU"},"tests":[{"name":"local"}]} |
    And token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/local-workspace-uploads" with '{"size":{ws.size},"sha256":"{ws.sha256}"}' through B
    And the answer's id names "upload"
    And the local workspace "ws" is put at the answer's uploadUrl
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/propose-local-workspace" with '{"workspace":"{upload}"}' through A
    Then it answers 200
    And the answer drew on the expensive budget
    And the answer is the TESTING runs titled "local", the first kept as "local"
    And token "h" eventually reads the run "local" of the module "terraform-aws-vpc" as "FINISHED" through B
    And the answer's run history is "QUEUED,READY,PREPARING,INITIALIZING,PLANNING,APPLYING,DESTROYING,FINISHED"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through A
    Then it answers 200
    And the answer lists the versions ""

  @op:versionProposeLocalWorkspace @case:denial
  Scenario: A reader cannot propose a module's local workspace
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{team}" through A
    And the noRole key is space-reader on the space "{team}"
    When token "m" sends "POST /api/v1/modules/terraform-aws-vpc/versions/propose-local-workspace" with '{"workspace":"01JBQ6Q4V2ZK5Y3W8N7M6P5R4T"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"MODULE_PROPOSE_LOCAL_WORKSPACE"'

  @op:uploadLocalWorkspace @op:versionProposeLocalWorkspace @op:runProposeLocalWorkspace @case:denial
  Scenario: A run's token previews no local workspace, for a module or a stack, whatever its stack's role
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","localPreviewEnabled":true}}' through A
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "cert"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","localPreviewEnabled":true},"manageState":false}' through B
    And token "h" sends "POST /api/v1/stack-role-bindings" with '{"stackID":"infra","roleID":"space-admin","spaceID":"legacy"}' through B
    And it answers 201
    And the launcher "l" registers with the key of "csr" and the certificate "cert" through A
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "READY" through A
    And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
    And the answer assigns the run "run", its run token kept as "rt"
    And token "rt" sends "GET /worker/v1/runs/{run}/spec" through A
    And the specification's sealed part opens with the key of "csr" to an in-run API token, kept as "it"
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"started","state":"INITIALIZING","stateVersion":3}' through B
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"INITIALIZING","stateVersion":4}' through B
    And the answer's state is '"PLANNING"'
    And a local workspace "ws" holding the files:
      | main.tf | terraform {} |
    When token "it" sends "POST /api/v1/modules/terraform-aws-vpc/versions/propose-local-workspace" with '{"workspace":"01JBQ6Q4V2ZK5Y3W8N7M6P5R4T"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"MODULE_PROPOSE_LOCAL_WORKSPACE"'
    When token "it" sends "POST /api/v1/stacks/terraform-aws-vpc/local-workspace-uploads" with '{"size":{ws.size},"sha256":"{ws.sha256}"}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"MODULE_UPLOAD_LOCAL_WORKSPACE"'
    When token "it" sends "POST /api/v1/stacks/infra/local-workspace-uploads" with '{"size":{ws.size},"sha256":"{ws.sha256}"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_UPLOAD_LOCAL_WORKSPACE"'
    When token "it" sends "POST /api/v1/stacks/infra/runs/propose-local-workspace" with '{"workspace":"01JBQ6Q4V2ZK5Y3W8N7M6P5R4T"}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"RUN_PROPOSE_LOCAL_WORKSPACE"'

  @op:versionProposeLocalWorkspace @case:failure
  Scenario: A proposal names an upload of a module whose local preview is on
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","localPreviewEnabled":true}}' through A
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"infra","repositoryURL":"{infra.url}","name":"plain","updateInput":{"branch":"main","space":"legacy"}}' through B
    And a local workspace "ws" holding the files:
      | main.tf | terraform {} |
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/propose-local-workspace" with '{"workspace":"01JBQ6Q4V2ZK5Y3W8N7M6P5R4T"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/workspace" as "not-found"
    Given token "h" sends "POST /api/v1/stacks/terraform-default-plain/local-workspace-uploads" with '{"size":{ws.size},"sha256":"{ws.sha256}"}' through A
    And the answer's id names "plainUpload"
    And the local workspace "ws" is put at the answer's uploadUrl
    When token "h" sends "POST /api/v1/modules/terraform-default-plain/versions/propose-local-workspace" with '{"workspace":"{plainUpload}"}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's detail is '"you have to enable local preview on this Module before you can trigger local workspace based Runs"'

  @op:versionPush @case:success
  Scenario: A version is released from a tarball URL
    Given a tarball "vpc" is served over TLS with the files:
      | main.tf                | variable "cidr" {}           |
      | README.md              | # VPC                        |
      | .infraweave/config.yml | {"tests":[{"name":"plain"}]} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/push" with '{"version":"0.5.0","commitSha":"4f1c2d3e5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d","commitMessage":"Packaged by CI","tarballURL":"{vpc.url}"}' through B
    Then it answers 200
    And the answer's state is '"ACTIVE"'
    And the answer's number is '"0.5.0"'
    And the answer's commit.hash is '"4f1c2d3e5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d"'
    And the answer's commit.url is '"{vpc.url}"'
    And the answer's runs is '[]'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions" through A
    Then the answer lists the version "0.5.0" as "ACTIVE"

  @op:versionPush @case:denial
  Scenario: Pushing a version takes the module's trigger version action
    Given a tarball "vpc" is served over TLS with the files:
      | main.tf | variable "cidr" {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{team}" through A
    And the noRole key is space-reader on the space "{team}"
    When token "m" sends "POST /api/v1/modules/terraform-aws-vpc/versions/push" with '{"version":"0.5.0","commitSha":"4f1c2d3e5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d","commitMessage":"Packaged by CI","tarballURL":"{vpc.url}"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's detail is '"unauthorized: you need \u0027Module trigger version\u0027 permission or Space admin role to trigger version for this module"'
    Given token "h" sends "POST /api/v1/roles" with '{"name":"Version Triggers","actions":["SPACE_READ","MODULE_TRIGGER_VERSION"]}' through A
    And the noRole key is version-triggers on the space "{team}"
    When token "m" sends "POST /api/v1/modules/terraform-aws-vpc/versions/push" with '{"version":"0.5.0","commitSha":"4f1c2d3e5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d","commitMessage":"Packaged by CI","tarballURL":"{vpc.url}"}' through A
    Then it answers 200
    And the answer's state is '"ACTIVE"'

  @op:versionPush @case:failure
  Scenario: A pushed version names a full commit SHA and an https tarball
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/push" with '{"version":"0.5.0","commitSha":"4f1c2d3e5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d","commitMessage":"Packaged by CI","tarballURL":"http://example.com/vpc.tar.gz"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/tarballURL" as "format"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/push" with '{"version":"0.5.0","commitSha":"abc1234","commitMessage":"Packaged by CI","tarballURL":"https://example.com/vpc.tar.gz"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/commitSha" as "format"
    And the answer's detail is '"Commit SHA must be a valid 40 character commit SHA (abc1234)"'
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/push" with '{"commitSha":"4f1c2d3e5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d","commitMessage":"Packaged by CI","tarballURL":"https://example.com/vpc.tar.gz"}' through B
    Then it answers a 400 problem "invalid-request"

  @vcs @docker @op:registryModuleVersions @op:registryModuleDownload @case:success
  Scenario Outline: A stack's run installs a registry module with the run's own credential
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database, behind the registry's HTTPS front that runs reach
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the <versions> versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "legacy" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And a commit to "main" of "infra" writing "main.tf":
      """
      module "m" {
        source  = "{registry.host}/acme/vpc/aws"
        version = "1.0.0"
      }
      """
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"<vendor>":{}},"beforeInit":["echo \"credentials: $(grep -c ^credentials ~/.terraformrc)\"","echo \"tool variables: $(env | grep -c -e ^TF_TOKEN_ -e ^TF_CLI_CONFIG_FILE= || true)\""],"afterInit":["cat ~/.terraformrc"]},"manageState":false}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "Downloading {registry.host}/acme/vpc/aws 1.0.0 for m..." and not "Error"
    And token "h" reads the run "run"'s INITIALIZING log through B, which holds "credentials: 1\ntool variables: 0" and not "Error"
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "credentials \"{registry.host}\" {\n  token = \"*****\"\n}" and not "Error"

    @tofu
    Examples: OpenTofu
      | versions | vendor   |
      | OpenTofu | opentofu |

    @terraform
    Examples: Terraform
      | versions  | vendor    |
      | Terraform | terraform |

  @vcs @docker @tofu @op:registryModuleVersions @case:denial
  Scenario: A stack reads no module its space cannot read
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database, behind the registry's HTTPS front that runs reach
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"{top}","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "legacy" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And a commit to "main" of "infra" writing "main.tf":
      """
      module "m" {
        source  = "{registry.host}/acme/vpc/aws"
        version = "1.0.0"
      }
      """
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["echo \"credentials: $(grep -c ^credentials ~/.terraformrc)\""]},"manageState":false}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, INITIALIZING, FAILED"
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "credentials: 1" and not "Downloading"
    And token "h" reads the run "run"'s INITIALIZING log through B, which holds "Module has no versions" and not "for m..."

  @vcs @docker @tofu @op:registryModuleVersions @case:success
  Scenario: A run's registry token is its API token, unless the stack sets its own
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["test -n \"$TG_TF_REGISTRY_TOKEN\"","echo \"registry token is the API token: $(test \"$TG_TF_REGISTRY_TOKEN\" = \"$INFRAWEAVE_API_TOKEN\" && echo yes || echo no)\"","echo \"registry token: $TG_TF_REGISTRY_TOKEN\""]},"manageState":false}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "own"
    Then token "h" eventually reads the run "own" in the state "FINISHED" through B
    And token "h" reads the run "own"'s INITIALIZING log through A, which holds "registry token is the API token: yes\nregistry token: *****" and not "Error"
    Given token "h" sends "POST /api/v1/stacks/infra/configs" with '{"id":"TG_TF_REGISTRY_TOKEN","type":"ENVIRONMENT_VARIABLE","value":"mine","writeOnly":false}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "stacks"
    Then token "h" eventually reads the run "stacks" in the state "FINISHED" through B
    And token "h" reads the run "stacks"'s INITIALIZING log through B, which holds "registry token is the API token: no\nregistry token: mine" and not "Error"

  @vcs @docker @tofu @terragrunt @op:registryModuleVersions @op:registryModuleDownload @case:success
  Scenario: A Terragrunt stack's run installs a registry module through tfr
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database, behind the registry's HTTPS front that runs reach
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "legacy" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And a commit to "main" of "infra" writing "terragrunt.hcl":
      """
      terraform {
        source = "tfr://{registry.host}/acme/vpc/aws?version=1.0.0"
      }
      """
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"terragrunt":{"tool":"OPEN_TOFU","useRunAll":false,"useSmartSanitization":false,"useStateManagement":false}},"beforeInit":["test -n \"$TG_TF_REGISTRY_TOKEN\"","test \"$TG_TF_REGISTRY_TOKEN\" = \"$INFRAWEAVE_API_TOKEN\""]},"manageState":false}' through B
    And it answers 201
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "infraweave: working on commit" and not "Error"

  @vcs @docker @tofu @op:registryModuleVersions @op:registryModuleDownload @case:success
  Scenario: A mounted CLI configuration is appended to the run's own
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database, behind the registry's HTTPS front that runs reach
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "legacy" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And a commit to "main" of "infra" writing "main.tf":
      """
      module "m" {
        source  = "{registry.host}/acme/vpc/aws"
        version = "1.0.0"
      }
      """
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["echo \"credentials: $(grep -c ^credentials ~/.terraformrc)\"","echo \"last: $(tail -n 1 ~/.terraformrc)\""]},"manageState":false}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/configs/mirror.terraformrc" with '{"type":"FILE_MOUNT","value":"Y3JlZGVudGlhbHMgInJlZ2lzdHJ5LmV4YW1wbGUudGVzdCIgeyB0b2tlbiA9ICJwbGFjZWhvbGRlciIgfQ==","writeOnly":false}' through A
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "credentials: 2\nlast: credentials \"registry.example.test\" { token = \"placeholder\" }" and not "Error"
    And token "h" reads the run "run"'s INITIALIZING log through B, which holds "Downloading {registry.host}/acme/vpc/aws 1.0.0 for m..." and not "Error"

  @op:searchRuns @case:success
  Scenario: A module's test run is listed among the account's runs
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And the head of "main" of "infra" is kept as "infraHead"
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{infraHead}"}' through A
    And the answer's id names "tracked"
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "waiting"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "test"
    When token "h" sends "POST /api/v1/runs/search" with '{"input":{}}' through B
    Then it answers 200
    And the answer's edges are the runs "test, tracked"
    And the answer's edge of the run "test" is '{"isModule":true,"run":{"id":"{test}"},"stack":{"id":"terraform-aws-vpc"}}'
    And the answer's edge of the run "tracked" is '{"isModule":false,"run":{"id":"{tracked}"},"stack":{"id":"infra"}}'
    And the answer's total is '2'
    When token "h" sends "GET /api/v1/stacks/terraform-aws-vpc" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/stacks" through B
    Then the answer lists the stacks "infra"

  @op:searchRuns @case:denial
  Scenario: A caller who reads the stack's space alone finds the stack's run alone
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"{top}","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a certificate signing request for a P-256 key is kept as "modules"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Module builders","space":"legacy","certificateSigningRequest":"{modules}"}' through A
    And the answer's id names "modulePool"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{modulePool}"}}' through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}","workerPool":"{pool}"},"manageState":false}' through B
    And the head of "main" of "infra" is kept as "infraHead"
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{infraHead}"}' through A
    And the answer's id names "tracked"
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "waiting"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "test"
    And the noRole key is space-reader on the space "{team}"
    When token "m" sends "POST /api/v1/runs/search" with '{"input":{}}' through B
    Then it answers 200
    And the answer's edges are the runs "tracked"
    And the answer's total is '1'

  @op:searchRuns @case:failure
  Scenario: A run search on a field it does not have is refused
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "waiting"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "test"
    When token "h" sends "POST /api/v1/runs/search" with '{"input":{"predicates":[{"field":"version","constraint":{"stringMatches":["0.1.0"]}}]}}' through B
    Then it answers a 422 problem "validation-failed"
    When token "h" sends "POST /api/v1/runs/search" with '{"input":{"predicates":[{"field":"type","constraint":{"enumEquals":["TESTING"]}}]}}' through A
    Then it answers 200
    And the answer's edges are the runs "test"

  @op:workerPoolSearchSchedulableRuns @case:success
  Scenario: A test run waits in its pool's queue
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "waiting"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "test"
    And token "h" eventually reads the run "test" of the module "terraform-aws-vpc" as "READY" through B
    When token "h" sends "GET /api/v1/worker-pools/{pool}/search-schedulable-runs?input=%7B%7D" through A
    Then it answers 200
    And the answer's edges are the runs "test"
    And the answer's edge of the run "test" is '{"isModule":true,"position":1,"provider":"GIT","run":{"id":"{test}"},"space":{"id":"legacy"},"stackId":"terraform-aws-vpc","stackName":"vpc","version":"{waiting}"}'
    When token "h" sends "GET /api/v1/worker-pools/{pool}" through B
    Then it answers 200
    And the answer's pendingRuns is '1'

  @op:workerPoolSearchSchedulableRuns @case:denial
  Scenario: A caller who reads the pool and not the module's space finds no test run in its queue
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Modules","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "modules"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"{top}","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{modules}","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "waiting"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "test"
    And token "h" eventually reads the run "test" of the module "terraform-aws-vpc" as "READY" through B
    When token "m" sends "GET /api/v1/worker-pools/{pool}/search-schedulable-runs?input=%7B%7D" through A
    Then it answers a 404 problem "not-found"
    Given the noRole key is space-reader on the space "{team}"
    When token "m" sends "GET /api/v1/worker-pools/{pool}/search-schedulable-runs?input=%7B%7D" through B
    Then it answers 200
    And the answer's edges are the runs ""

  @op:workerPoolSearchSchedulableRuns @case:failure
  Scenario: A pool's queue searched on a field it does not have is refused
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    When token "h" sends "GET /api/v1/worker-pools/{pool}/search-schedulable-runs?input=%7B%22predicates%22%3A%5B%7B%22field%22%3A%22version%22%2C%22constraint%22%3A%7B%22stringMatches%22%3A%5B%220.1.0%22%5D%7D%7D%5D%7D" through A
    Then it answers a 422 problem "validation-failed"

  @docker @tofu @op:run @op:runLogs @case:success
  Scenario: A test run is read through its module, and its logs through the run's
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And a commit to "main" of "terraform-aws-vpc" writing "main.tf":
      """
      resource "terraform_data" "this" {}
      """
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      test_defaults:
        terraform_workflow_tool: OPEN_TOFU
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "tested"
    And token "h" eventually reads the version "tested" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "test"
    And token "h" eventually reads the run "test" of the module "terraform-aws-vpc" as "FINISHED" through B
    And the answer's type is '"TESTING"'
    When token "h" sends "GET /api/v1/runs/{test}" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/runs/{test}/stack" through B
    Then it answers a 404 problem "not-found"
    And token "h" reads the run "test"'s PLANNING log through A, which holds "terraform_data.this will be created" and not "Error"

  @op:run @op:runLogs @case:denial
  Scenario: A caller who cannot read the module's space reads neither its test run nor the run's logs
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "waiting"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "test"
    When token "m" sends "GET /api/v1/runs/{test}/logs?state=QUEUED" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/run?id={test}" through A
    Then it answers a 404 problem "not-found"

  @op:run @op:runLogs @case:failure
  Scenario: A test run's logs refuse another run's token, and an unknown run does not exist
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: plain
        - name: other
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "waiting"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" naming 2 runs through A
    And the answer's run 1 is kept as "plain"
    And the answer's run 2 is kept as "other"
    And token "h" sends "GET /api/v1/runs/{other}/logs?state=QUEUED" through A
    And it answers 200
    When token "h" sends "GET /api/v1/runs/{plain}/logs?state=QUEUED&token=bm9wZQ" through B
    Then it answers a 400 problem "invalid-cursor"
    When token "h" sends "GET /api/v1/runs/01JBQ6Q4V2ZK5Y3W8N7M6P5R4T" through A
    Then it answers a 404 problem "not-found"

  @op:runCancel @case:success
  Scenario: A waiting test run is canceled
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "waiting"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "test"
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/{test}/cancel" with '{"note":"Not now"}' through B
    Then it answers 200
    And the answer's state is '"CANCELED"'
    And token "h" eventually reads the run "test" of the module "terraform-aws-vpc" as "CANCELED" through A
    And the answer's last state transition's note is "Not now"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" as "FAILED" through B

  @op:runCancel @op:runStop @case:denial
  Scenario: A caller who cannot read the module's space neither cancels nor stops its test run
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "waiting"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "test"
    When token "m" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/{test}/cancel" with '{}' through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/{test}/stop" with '{}' through A
    Then it answers a 404 problem "not-found"

  @op:runCancel @op:runStop @case:failure
  Scenario: Another module's run is not this module's, and a queued test run cannot be stopped
    Given a Git repository "terraform-aws-subnet" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-subnet","repositoryURL":"{terraform-aws-subnet.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through B
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "waiting"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "test"
    And token "h" eventually reads the run "test" of the module "terraform-aws-vpc" as "READY" through B
    When token "h" sends "POST /api/v1/stacks/terraform-aws-subnet/runs/{test}/cancel" with '{}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/{test}/stop" with '{}' through B
    Then it answers a 409 problem "invalid-state"
    And the answer's detail is '"The run is READY; a stop needs a run that initializes, or a proposed or tracked run that plans."'

  @docker @tofu @op:runStop @case:success
  Scenario: A running test run is stopped
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And a commit to "main" of "terraform-aws-vpc" writing "main.tf":
      """
      resource "terraform_data" "this" {}
      """
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      test_defaults:
        terraform_workflow_tool: OPEN_TOFU
        before_init:
          - sleep 300
      tests:
        - name: slow
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "slow"
    And token "h" eventually reads the version "slow" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "test"
    And token "h" eventually reads the run "test" of the module "terraform-aws-vpc" as "INITIALIZING" through B
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/{test}/stop" with '{"note":"Enough"}' through A
    Then it answers 200
    And token "h" eventually reads the run "test" of the module "terraform-aws-vpc" as "STOPPED" through B
    And the answer's run history is "QUEUED,READY,PREPARING,INITIALIZING,STOPPED"
    And token "h" eventually reads the version "slow" of "terraform-aws-vpc" as "FAILED" through A

  @op:runRetry @case:failure
  Scenario: A version's test run cannot be retried
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And a commit to "main" of "terraform-aws-vpc" writing ".infraweave/config.yml":
      """
      tests:
        - name: plain
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And the answer's id is kept as the version "waiting"
    And token "h" eventually reads the version "waiting" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "test"
    And token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/{test}/cancel" with '{}' through B
    And it answers 200
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/{test}/retry" through A
    Then it answers a 409 problem "invalid-state"
    And the answer's detail is '"The run is CANCELED; cannot retry a module testing run that belongs to a version."'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/run?id={test}" through B
    Then it answers 200
    And the answer's canRetry is 'false'
    And the answer's retryBlocker is '"Cannot retry a module testing run that belongs to a version."'

  @op:workerPoolSearchUsers @case:success
  Scenario: A pool lists the modules that use it
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    When token "h" sends "GET /api/v1/worker-pools/{pool}/search-users?input=%7B%7D" through A
    Then it answers 200
    And the answer's edge nodes are '[{"isModule":false,"spaceDetails":{"id":"legacy"},"stackId":"infra","stackName":"Infra"},{"isModule":true,"spaceDetails":{"id":"legacy"},"stackId":"terraform-aws-vpc","stackName":"vpc"}]'
    When token "h" sends "GET /api/v1/worker-pools/{pool}/search-users?input=%7B%22predicates%22%3A%5B%7B%22field%22%3A%22isModule%22%2C%22constraint%22%3A%7B%22booleanEquals%22%3A%5Btrue%5D%7D%7D%5D%7D" through B
    Then it answers 200
    And the answer's edge nodes are '[{"isModule":true,"spaceDetails":{"id":"legacy"},"stackId":"terraform-aws-vpc","stackName":"vpc"}]'
    When token "h" sends "GET /api/v1/worker-pools/{pool}" through A
    Then it answers 200
    And the answer's usersCount is '2'
    And the answer's users is '[{"isModule":false,"spaceDetails":{"id":"legacy"},"stackId":"infra","stackName":"Infra"},{"isModule":true,"spaceDetails":{"id":"legacy"},"stackId":"terraform-aws-vpc","stackName":"vpc"}]'

  @op:workerPoolSearchUsers @case:denial
  Scenario: A caller who reads the pool and not the module's space finds the stack alone among its users
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Modules","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "modules"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"{top}","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{modules}","workerPool":"{pool}"}}' through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}","workerPool":"{pool}"},"manageState":false}' through B
    And the noRole key is space-reader on the space "{team}"
    When token "m" sends "GET /api/v1/worker-pools/{pool}/search-users?input=%7B%7D" through A
    Then it answers 200
    And the answer's edge nodes are '[{"isModule":false,"spaceDetails":{"id":"{team}"},"stackId":"infra","stackName":"Infra"}]'

  @op:workerPoolSearchUsers @case:failure
  Scenario: A pool's users searched on a field they do not have are refused
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    When token "h" sends "GET /api/v1/worker-pools/{pool}/search-users?input=%7B%22predicates%22%3A%5B%7B%22field%22%3A%22version%22%2C%22constraint%22%3A%7B%22stringMatches%22%3A%5B%220.1.0%22%5D%7D%7D%5D%7D" through B
    Then it answers a 422 problem "validation-failed"

  @op:starSet @case:success
  Scenario: A module is starred by one caller
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And the noRole key is space-reader on the space "legacy"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy"}}' through A
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/star" with '{"star":true}' through B
    Then it answers 200
    And the answer's id is '"terraform-aws-vpc"'
    And the answer's name is '"vpc"'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the answer's starred is 'true'
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer's starred is 'false'
    When token "h" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"starred","constraint":{"booleanEquals":[true]}}]}}' through A
    Then the answer lists the modules "terraform-aws-vpc"
    When token "m" sends "POST /api/v1/modules/search" with '{"input":{"predicates":[{"field":"starred","constraint":{"booleanEquals":[true]}}]}}' through B
    Then the answer lists the modules ""
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/star" with '{"star":false}' through A
    Then it answers 200
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer's starred is 'false'

  @op:starSet @case:denial
  Scenario: A caller with no role on a module's space cannot star it
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"legacy"}}' through A
    When token "m" sends "PUT /api/v1/stacks/terraform-aws-vpc/star" with '{"star":true}' through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the answer's starred is 'false'

  @op:starSet @case:failure
  Scenario: A star on an ID that names neither a stack nor a module is refused
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-gone/star" with '{"star":true}' through B
    Then it answers a 404 problem "not-found"
