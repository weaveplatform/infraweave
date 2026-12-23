@postgres @objectstore @vcs @docker @tofu
Feature: A reviewer approves or rejects a module's test run
  An approval policy attached to a module holds its test runs in QUEUED
  until it approves. A review names the run under the module's ID: an
  approval releases the run, and a rejection fails it and its version. The
  accountAdmin key is space-admin on the account's top space; the noRole
  key holds only the bindings a scenario gives it. The module
  terraform-aws-vpc has the test case plain and the version reviewed, whose
  test run is run, and an approval policy that asks for one approval.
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
    And token "h" sends "POST /api/v1/policies" with '{"name":"One approval","type":"APPROVAL","space":"{top}","body":"package infraweave\napprove if { input.stack.state == \"NONE\"; count(input.reviews.current.approvals) > 0 }\nreject if { count(input.reviews.current.rejections) > 0 }\n"}' through A
    And it answers 201
    And the answer's id names "policy"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{policy}" through B
    And it answers 200
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And it answers 201
    And the answer's id is kept as the version "reviewed"
    And token "h" eventually reads the version "reviewed" of "terraform-aws-vpc" naming 1 run through A
    And the answer's run 1 is kept as "run"

  @op:runReview @case:success
  Scenario: A review releases a module's test run
    Given token "h" eventually reads the run "run" of the module "terraform-aws-vpc" needing an approval through B
    And the answer's state is '"QUEUED"'
    And token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={reviewed}" through A
    And the answer's state is '"PENDING"'
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/review" with '{"run":"{run}","decision":"APPROVE","note":"Go"}' through A
    Then it answers 200
    And the answer's decision is '"APPROVE"'
    And token "h" eventually reads the version "reviewed" of "terraform-aws-vpc" as "ACTIVE" through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/run?id={run}" through A
    Then it answers 200
    And the answer's needsApproval is 'false'
    And the answer's review decisions are "APPROVE"

  @op:runReview @case:success
  Scenario: A rejected test run fails its version
    Given token "h" eventually reads the run "run" of the module "terraform-aws-vpc" needing an approval through B
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/review" with '{"run":"{run}","decision":"REJECT"}' through A
    Then it answers 200
    And token "h" eventually reads the version "reviewed" of "terraform-aws-vpc" as "FAILED" through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/run?id={run}" through A
    Then it answers 200
    And the answer's run history is "QUEUED,FAILED"
    And the answer's last state transition's note is "Run rejected by approval policies"
    And the answer's needsApproval is 'true'

  @op:runReview @case:denial
  Scenario: A reader cannot review a module's test run
    Given the noRole key is exchanged through A for token "m"
    And the noRole key is space-reader on the space "{top}"
    When token "m" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/review" with '{"run":"{run}","decision":"APPROVE"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"RUN_REVIEW"'

  @op:runReview @case:failure
  Scenario: A review names a run of the module
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"terraform-aws-vpc","branch":"main","provider":"GIT","repositoryURL":"{terraform-aws-vpc.url}","space":"{top}"},"manageState":true}' through B
    And it answers 201
    And the head of "main" of "terraform-aws-vpc" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And it answers 200
    And the answer's id names "stackrun"
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/review" with '{"run":"{stackrun}","decision":"APPROVE"}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/review" with '{"run":"01JBQ6Q4V2ZK5Y3W8N7M6P5R4T","decision":"APPROVE"}' through B
    Then it answers a 404 problem "not-found"
