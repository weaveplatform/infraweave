@postgres @objectstore @vcs @docker @tofu
Feature: The policies attached to a module judge its test runs
  A plan policy that denies fails a version's test run in PLANNING, and so
  the version; its warning is recorded and holds nothing. An initialization
  policy that denies fails the run before a worker starts it. The
  accountAdmin key is space-admin on the account's top space. The module
  terraform-aws-vpc has the test case plain, which plans one resource.
  ref: report 15 § 8

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"{top}","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And a Git repository "terraform-aws-vpc" with the files:
      | main.tf                | resource "terraform_data" "this" {}\n                                                            |
      | .infraweave/config.yml | test_defaults:\n  terraform_workflow_tool: OPEN_TOFU\ntests:\n  - name: plain\n |
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{top}","workerPool":"{pool}"}}' through A
    And it answers 201

  Scenario: A plan policy on a module fails the version its test run plans
    Given token "h" sends "POST /api/v1/policies" with '{"name":"No data","type":"PLAN","space":"{top}","body":"package infraweave\ndeny contains sprintf(\"no data in %s\", [input.infraweave.module.id]) if { some r in input.terraform.resource_changes; r.type == \"terraform_data\" }\n"}' through A
    And it answers 201
    And the answer's id names "policy"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{policy}" through B
    And it answers 200
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    Then it answers 201
    And the answer's id is kept as the version "denied"
    And token "h" eventually reads the version "denied" of "terraform-aws-vpc" as "FAILED" through A
    And token "h" eventually reads the version "denied" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "run"
    And token "h" eventually reads the run "run" of the module "terraform-aws-vpc" as "FAILED" through B
    And the answer's run history is "QUEUED,READY,PREPARING,INITIALIZING,PLANNING,FAILED"
    And the answer's last state transition's note is "denied by plan policy"
    And the answer's PLAN receipt outcomes are "DENY"
    And the answer's policy receipts name the policies "No data"

  Scenario: A plan policy's warning on a module holds nothing
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Mind the data","type":"PLAN","space":"{top}","body":"package infraweave\nwarn contains \"mind the data\" if { some r in input.terraform.resource_changes; r.type == \"terraform_data\" }\n"}' through A
    And it answers 201
    And the answer's id names "policy"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{policy}" through B
    And it answers 200
    And the answer's id names "attachment"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    Then it answers 201
    And the answer's id is kept as the version "warned"
    And token "h" eventually reads the version "warned" of "terraform-aws-vpc" as "ACTIVE" through A
    And token "h" eventually reads the version "warned" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "run"
    And token "h" eventually reads the run "run" of the module "terraform-aws-vpc" as "FINISHED" through B
    And the answer's run history never names "UNCONFIRMED"
    And the answer's PLAN receipt outcomes are "WARN"
    And token "h" reads the module "terraform-aws-vpc" and its attachment "{attachment}" with the policy's evaluation "warn" through A

  Scenario: An initialization policy on a module stops its test run
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Not here","type":"INITIALIZATION","space":"{top}","body":"package infraweave\ndeny contains \"no\" if { input.module.id == \"terraform-aws-vpc\" }\n"}' through A
    And it answers 201
    And the answer's id names "policy"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{policy}" through B
    And it answers 200
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    Then it answers 201
    And the answer's id is kept as the version "stopped"
    And token "h" eventually reads the version "stopped" of "terraform-aws-vpc" as "FAILED" through A
    And token "h" eventually reads the version "stopped" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "run"
    And token "h" eventually reads the run "run" of the module "terraform-aws-vpc" as "FAILED" through B
    And the answer's run history is "QUEUED,READY,FAILED"
    And the answer's last state transition's note is "job assignment failed: denied by 1 initialization policy"
