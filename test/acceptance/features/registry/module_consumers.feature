@postgres @vcs @objectstore @docker @tofu
Feature: The stacks that use and consume a module version
  A run's worker reports the registry modules its initialization resolved,
  read from the manifest the tool wrote. A stack shows the versions its
  latest initialized tracked run resolved in moduleVersionsUsed, however
  that run ends. A version lists in consumers, and counts in consumerCount,
  the stacks whose latest initialized tracked run resolved it, unless that
  run was discarded or failed, which returns the stack to the versions of
  its last finished run. A proposed run changes neither. The module lives in
  legacy; the stack infra lives in the space team, which cannot read
  legacy, and reads the module through its role there. The accountAdmin
  key is space-admin on the account's top space; the noRole key holds only
  the bindings a scenario gives it.
  ref: decision 0014 § "Module versions"
  ref: report 15 § 6.7

  Background:
    Given the release indexes serve the recorded fixtures
    And a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database, behind the registry's HTTPS front that runs reach
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"{top}","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "legacy" through A
    And token "h" releases the versions "1.0.0, 1.1.0" of "terraform-aws-vpc" through A
    And a commit to "main" of "infra" writing "main.tf":
      """
      module "m" {
        source  = "{registry.host}/acme/vpc/aws"
        version = "1.0.0"
      }
      resource "terraform_data" "pin" {
        input = "1.0.0"
      }
      """
    And the head of "main" of "infra" is kept as "first"
    And a commit to "next" of "infra" writing "main.tf":
      """
      module "m" {
        source  = "{registry.host}/acme/vpc/aws"
        version = "1.1.0"
      }
      resource "terraform_data" "pin" {
        input = "1.1.0"
      }
      """
    And the head of "next" of "infra" is kept as "second"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And it answers 201
    And token "h" sends "POST /api/v1/stack-role-bindings" with '{"stackID":"infra","roleID":"space-reader","spaceID":"legacy"}' through B
    And it answers 201

  @op:stack @op:searchStacks @op:moduleVersion @op:moduleVersions @case:success
  Scenario: A stack lists the registry module versions its last tracked run used
    Given the noRole key is space-reader on the space "{team}"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Broken","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterInit":["exit 1"]},"manageState":true}' through B
    And token "h" sends "POST /api/v1/stack-role-bindings" with '{"stackID":"broken","roleID":"space-reader","spaceID":"legacy"}' through B
    And a Git repository "plain" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "plain" is kept as "bare"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Plain","repository":"plain","branch":"main","provider":"GIT","repositoryURL":"{plain.url}","space":"{team}","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{first}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the stack "infra" using the module versions "" through A
    When token "h" sends "POST /api/v1/stacks/broken/runs" with '{"commitSha":"{first}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And token "h" reads the stack "broken" using the module versions "" through A
    When token "h" sends "POST /api/v1/stacks/plain/runs" with '{"commitSha":"{bare}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the stack "plain" using the module versions "" through A
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{first}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" reads the stack "infra" using the module versions "terraform-aws-vpc 1.0.0" through A
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through B
    And token "m" reads the stack "infra" using the module versions "" through B

  @op:moduleVersion @op:moduleVersions @case:success
  Scenario: A module version lists the stacks that consume it
    Given the noRole key is space-reader on the space "legacy"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{first}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through A
    When token "h" sends "POST /api/v1/stacks/infra/runs/discard" with '{"run":"{run}"}' through B
    Then it answers 200
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "" and counting 0 through A
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{first}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through B
    Then token "h" eventually reads the run "run" in the state "FINISHED" through A
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through B
    And token "h" reads the version "1.1.0" of "terraform-aws-vpc" consumed by "" and counting 0 through A
    And token "m" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "" and counting 1 through A

  @op:stack @op:moduleVersion @op:moduleVersions @case:success
  Scenario: A stack that moves to a newer version stops consuming the old one once a tracked run initializes
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{first}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through B
    Then token "h" eventually reads the run "run" in the state "FINISHED" through A
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{second}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the stack "infra" using the module versions "terraform-aws-vpc 1.0.0" through A
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through B
    And token "h" reads the version "1.1.0" of "terraform-aws-vpc" consumed by "" and counting 0 through A
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{second}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" reads the stack "infra" using the module versions "terraform-aws-vpc 1.1.0" through A
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "" and counting 0 through B
    And token "h" reads the version "1.1.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through A
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through B
    Then token "h" eventually reads the run "run" in the state "FINISHED" through A
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "" and counting 0 through B
    And token "h" reads the version "1.1.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through A
    And token "h" reads the stack "infra" using the module versions "terraform-aws-vpc 1.1.0" through A
    Given a commit to "next" of "infra" writing "main.tf":
      """
      module "m" {
        source  = "{registry.host}/acme/vpc/aws"
        version = "9.9.9"
      }
      """
    And the head of "next" of "infra" is kept as "third"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{third}"}' through A
    And the answer's id names "failed"
    Then token "h" eventually reads the run "failed" in the state "FAILED" through B
    And token "h" reads the stack "infra" using the module versions "terraform-aws-vpc 1.1.0" through A
    And token "h" reads the version "1.1.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through B

  @op:stack @op:moduleVersion @op:moduleVersions @case:success
  Scenario: A stack whose run did not succeed consumes the versions of its last finished run again
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{first}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through B
    Then token "h" eventually reads the run "run" in the state "FINISHED" through A
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{second}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" reads the version "1.1.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through A
    When token "h" sends "POST /api/v1/stacks/infra/runs/discard" with '{"run":"{run}"}' through B
    Then it answers 200
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through A
    And token "h" reads the version "1.1.0" of "terraform-aws-vpc" consumed by "" and counting 0 through B
    And token "h" reads the stack "infra" using the module versions "terraform-aws-vpc 1.1.0" through A
    Given a commit to "next" of "infra" writing "main.tf":
      """
      module "m" {
        source  = "{registry.host}/acme/vpc/aws"
        version = "1.1.0"
      }
      resource "terraform_data" "pin" {
        input = "1.0.0"
      }
      """
    And the head of "next" of "infra" is kept as "unchanged"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{unchanged}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "" and counting 0 through A
    And token "h" reads the version "1.1.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through B
    Given a commit to "next" of "infra" writing "main.tf":
      """
      module "m" {
        source  = "{registry.host}/acme/vpc/aws"
        version = "1.0.0"
      }
      variable "allowed" {
        default = false
      }
      resource "terraform_data" "pin" {
        input = "1.0.0"
        lifecycle {
          precondition {
            condition     = var.allowed
            error_message = "refused at plan"
          }
        }
      }
      """
    And the head of "next" of "infra" is kept as "unplannable"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{unplannable}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And token "h" reads the stack "infra" using the module versions "terraform-aws-vpc 1.0.0" through A
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "" and counting 0 through B
    And token "h" reads the version "1.1.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through A
    Given a commit to "next" of "infra" writing "main.tf":
      """
      module "m" {
        source  = "{registry.host}/acme/vpc/aws"
        version = "1.0.0"
      }
      resource "terraform_data" "pin" {
        input = "1.0.0"
      }
      resource "terraform_data" "broken" {
        provisioner "local-exec" {
          command = "exit 1"
        }
      }
      """
    And the head of "next" of "infra" is kept as "unappliable"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{unappliable}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through A
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through B
    Then token "h" eventually reads the run "run" in the state "FAILED" through A
    And token "h" reads the stack "infra" using the module versions "terraform-aws-vpc 1.0.0" through A
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "" and counting 0 through B
    And token "h" reads the version "1.1.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through A

  @op:stackDelete @op:moduleVersion @case:success
  Scenario: Deleting a stack removes it from every version's consumers
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{first}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through B
    Then token "h" eventually reads the run "run" in the state "FINISHED" through A
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through B
    When token "h" sends "DELETE /api/v1/stacks/infra" through A
    Then it answers 200
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "" and counting 0 through B

  @op:versionDelete @op:stack @case:success
  Scenario: Deleting a version removes it from the stacks that used it
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{second}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" reads the stack "infra" using the module versions "terraform-aws-vpc 1.1.0" through A
    When token "h" sends "DELETE /api/v1/modules/terraform-aws-vpc/versions/{v1.1.0}" through B
    Then it answers 200
    And token "h" reads the stack "infra" using the module versions "" through A
