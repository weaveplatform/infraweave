@postgres @vcs @objectstore @gitlab @docker @tofu
Feature: A module's proposed changes are tested before they are merged
  A push to a branch other than the module's tracked one starts one
  TESTING run per test case at the pushed commit, triggered by nobody, and
  releases nothing; so does creating the branch, whatever it changes.
  Opening a merge request into the tracked branch starts the test cases of
  a head no run of the module tested, and only then. The module lists the
  open merge requests its test runs are on. A test run of a proposed
  change is retried, which a version's is not. The accountAdmin key is
  space-admin on the account's top space; the noRole key holds only the
  bindings a scenario gives it. The module terraform-aws-vpc has the test
  case plain and one released version, 0.1.0.
  ref: report 15 § 5.1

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
    And a GitLab user "dev" with a token kept as "tok"
    And a GitLab project "acme/platform/terraform-aws-vpc" that "dev" maintains, its head of "main" kept as "initial"
    And the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "seed":
      | main.tf                | resource "terraform_data" "this" {}\n                                                        |
      | .infraweave/config.yml | test_defaults:\n  terraform_workflow_tool: OPEN_TOFU\ntests:\n  - name: plain\n |
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Modules","spaceID":"{top}","isDefault":true}}' through A
    And it answers 201
    And the answer's id names "integration"
    And the GitLab webhook secret is kept privately
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","updateInput":{"branch":"main","space":"{top}","workerPool":"{pool}"}}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
    And it answers 201
    And the answer's id is kept as the version "first"
    And token "h" eventually reads the version "first" of "terraform-aws-vpc" as "ACTIVE" through A
    And the GitLab project "acme/platform/terraform-aws-vpc" branches "feature" from "seed"

  Scenario: A push to another branch tests the module and releases nothing
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "feature" as "change":
      | main.tf | resource "terraform_data" "this" { input = "change" }\n |
    And GitLab pushes "featurePush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "seed" to "change" on "feature" through A
    Then it answers 202
    And token "h" eventually lists the TESTING runs titled "plain" of the module "terraform-aws-vpc" at the commit "change" on "feature", the first kept as "test", through B
    And token "h" eventually reads the run "test" of the module "terraform-aws-vpc" as "FINISHED" through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through B
    Then it answers 200
    And the answer lists the versions "0.1.0"
    When GitLab sends request snapshots for integration "integration" through A:
      | id | action | project                         | head    | base | commit | draft |
      | 17 | open   | acme/platform/terraform-aws-vpc | feature | main | change | false |
    Then token "h" eventually lists the pull requests "17" of the module "terraform-aws-vpc" with the runs "test" through B
    And token "h" lists 2 TESTING runs of the module "terraform-aws-vpc" through A

  Scenario: Creating a branch tests the module
    When the GitLab project "acme/platform/terraform-aws-vpc" branches "second" from "seed"
    And GitLab pushes "secondPush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "zero" to "seed" on "second" through B
    Then it answers 202
    And token "h" eventually lists the TESTING runs titled "plain" of the module "terraform-aws-vpc" at the commit "seed" on "second", the first kept as "test", through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through B
    Then the answer lists the versions "0.1.0"

  Scenario: Opening a merge request tests a head no run tested
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/disable" through B
    And it answers 200
    And the GitLab project "acme/platform/terraform-aws-vpc" commits files on "feature" as "change":
      | main.tf | resource "terraform_data" "this" { input = "change" }\n |
    And GitLab pushes "featurePush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "seed" to "change" on "feature" through A
    And GitLab delivery "featurePush" for integration "integration" settles
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/enable" through A
    And it answers 200
    And token "h" lists 1 TESTING run of the module "terraform-aws-vpc" through B
    When GitLab sends request snapshots for integration "integration" through B:
      | id | action | project                         | head    | base | commit | draft |
      | 17 | open   | acme/platform/terraform-aws-vpc | feature | main | change | false |
    Then token "h" eventually lists the TESTING runs titled "plain" of the module "terraform-aws-vpc" at the commit "change" on "feature", the first kept as "test", through A
    And token "h" eventually lists the pull requests "17" of the module "terraform-aws-vpc" with the runs "test" through B

  @op:module @case:success
  Scenario: A module lists its open merge requests
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "feature" as "change":
      | main.tf | resource "terraform_data" "this" { input = "change" }\n |
    And GitLab pushes "featurePush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "seed" to "change" on "feature" through B
    Then token "h" eventually lists the TESTING runs titled "plain" of the module "terraform-aws-vpc" at the commit "change" on "feature", the first kept as "test", through A
    And token "h" eventually reads the run "test" of the module "terraform-aws-vpc" as "FINISHED" through B
    When GitLab sends request snapshots for integration "integration" through A:
      | id | action | project                         | head    | base | commit | draft |
      | 17 | open   | acme/platform/terraform-aws-vpc | feature | main | change | false |
    Then token "h" eventually lists the pull requests "17" of the module "terraform-aws-vpc" with the runs "test" through B
    Given the noRole key is exchanged through A for token "m"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then it answers a 404 problem "not-found"
    When GitLab sends request snapshots for integration "integration" through B:
      | id | action | project                         | head    | base | commit | draft |
      | 17 | close  | acme/platform/terraform-aws-vpc | feature | main | change | false |
    Then token "h" eventually lists the pull requests "" of the module "terraform-aws-vpc" with the runs "" through A

  @op:runRetry @case:success
  Scenario: A failed test run of a proposed change is retried
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "feature" as "change":
      | main.tf | resource "terraform_data" "this" {\n  provisioner "local-exec" {\n    command = "exit 1"\n  }\n}\n |
    And GitLab pushes "featurePush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "seed" to "change" on "feature" through A
    Then token "h" eventually lists the TESTING runs titled "plain" of the module "terraform-aws-vpc" at the commit "change" on "feature", the first kept as "failed", through B
    And token "h" eventually reads the run "failed" of the module "terraform-aws-vpc" as "FAILED" through A
    And the answer's canRetry is 'true'
    Given the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/roles" with '{"name":"Watchers","actions":["SPACE_READ"]}' through A
    And it answers 201
    And the noRole key is watchers on the space "{top}"
    When token "m" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/{failed}/retry" through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"RUN_RETRY"'
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/{failed}/retry" through A
    Then it answers 200
    And the answer's type is '"TESTING"'
    And the answer's title is '"plain"'
    And the answer's branch is '"feature"'
    And the answer's commit hash is "{change}"
    And the answer's id names "retry"
    And token "h" eventually reads the run "retry" of the module "terraform-aws-vpc" as "FAILED" through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through A
    Then the answer lists the versions "0.1.0"
    Given token "h" eventually reads the version "first" of "terraform-aws-vpc" naming 1 run through B
    And the answer's run 1 is kept as "tested"
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/{tested}/retry" through A
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names 'cannot retry a module testing run that belongs to a version'

  Scenario: A push policy proposes a tracked-branch push
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Propose","type":"GIT_PUSH","space":"{top}","body":"package infraweave\npropose := true\n"}' through B
    And it answers 201
    And the answer's id names "policy"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{policy}" through A
    And it answers 200
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "bump":
      | .infraweave/config.yml | module_version: 0.2.0\ntest_defaults:\n  terraform_workflow_tool: OPEN_TOFU\ntests:\n  - name: plain\n |
    And GitLab pushes "bumpPush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "seed" to "bump" on "main" through A
    Then it answers 202
    And token "h" eventually lists the TESTING runs titled "plain" of the module "terraform-aws-vpc" at the commit "bump" on "main", the first kept as "test", through B
    And GitLab delivery "bumpPush" for integration "integration" settles
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through A
    Then the answer lists the versions "0.1.0"
