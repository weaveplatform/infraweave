@postgres @objectstore @vcs @terraform @tofu
Feature: A module from its repository to the runs that use it
  A module's versions are released by pushes to its repository, tested by
  real runs, installed by terraform init and tofu init, consumed by stacks,
  shared with a second account of the organization and withdrawn from it.
  The runs work on real launchers of private pools, one in each account,
  and reach the registry host with their own credential. The accountAdmin
  key is space-admin on the top space of the account acme; the
  otherAccount key is on that of acme-dev, an account of the same
  organization; the otherOrg key's account globex belongs to another.
  ref: decision 0014 § "Verification"

  @docker @gitlab @oidc @op:moduleCreate @op:moduleVersion @op:moduleVersions @op:moduleRun @op:stack @op:moduleShare @op:sharedModulesV2 @op:versionCreate @op:versionYank @op:runReview @op:searchRuns @op:registryModuleVersions @op:registryModuleDownload @case:success
  Scenario: A module is versioned by a push, tested, installed, consumed, shared and withdrawn
    Given the release indexes serve the recorded fixtures
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And a Git repository "edge" with the files:
      | main.tf | terraform {} |
    And a Git repository "terraform-aws-dns" with the files:
      | main.tf | variable "zone" {}\n |
    And two infraweave servers, A and B, on one database, behind the registry's HTTPS front that runs reach
    And the accountAdmin key is exchanged through A for token "h"
    And the otherAccount key is exchanged through B for token "b"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"{top}","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"

    # A push releases the number its commit names. The pool has no worker
    # yet, so the version is seen while its test runs wait.
    Given a GitLab user "dev" with a token kept as "tok"
    And a GitLab project "acme/platform/terraform-aws-vpc" that "dev" maintains, its head of "main" kept as "initial"
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Modules","spaceID":"{top}","isDefault":true}}' through A
    And it answers 201
    And the answer's id names "integration"
    And the GitLab webhook secret is kept privately
    When token "h" sends "POST /api/v1/modules" with '{"provider":"GITLAB","namespace":"acme/platform","repository":"terraform-aws-vpc","updateInput":{"branch":"main","space":"{top}","workerPool":"{pool}"}}' through A
    Then it answers 201
    And the answer's apiHost is '"{gitlabHost}"'
    Given token "h" sends "POST /api/v1/contexts" with '{"name":"Network","space":"{top}","configAttachments":[{"id":"TF_VAR_cidr","type":"ENVIRONMENT_VARIABLE","value":"10.0.0.0/16","writeOnly":false}]}' through B
    And it answers 201
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/contexts/network" with '{"priority":0}' through A
    And it answers 200
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "one":
      | main.tf                 | variable "cidr" {}\nresource "terraform_data" "vpc" { input = var.cidr }\n |
      | examples/broken/main.tf | resource "terraform_data" "broken" {\n  provisioner "local-exec" { command = "exit 1" }\n}\n |
      | .infraweave/config.yml  | module_version: 1.0.0\ntest_defaults:\n  terraform_workflow_tool: OPEN_TOFU\ntests:\n  - name: plain\n  - name: broken\n    negative: true\n    project_root: examples/broken\n |
    And GitLab pushes "onePush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "initial" to "one" on "main" through A
    Then it answers 202
    And token "h" eventually lists the version "1.0.0" of "terraform-aws-vpc" at the commit "one" with no triggeredBy, kept as the version "first", through B
    And token "h" eventually reads the version "first" of "terraform-aws-vpc" naming 2 runs through A
    And the answer's state is '"PENDING"'
    And the answer's run 1 is kept as "plain"
    And the answer's run 2 is kept as "broken"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the accountAdmin key through A
    Then the protocol lists the versions "" of "acme/vpc/aws"
    When token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    Then token "h" eventually reads the run "plain" of the module "terraform-aws-vpc" as "FINISHED" through B
    And the answer's run history is "QUEUED,READY,PREPARING,INITIALIZING,PLANNING,APPLYING,DESTROYING,FINISHED"
    And token "h" eventually reads the run "broken" of the module "terraform-aws-vpc" as "FAILED" through A
    And the answer's run history ends "APPLYING,DESTROYING,FAILED"
    And token "h" eventually reads the version "first" of "terraform-aws-vpc" as "ACTIVE" through B

    # Both tools install it, with a key's token and with a login's.
    When terraform init of "acme/vpc/aws" version "1.0.0" with the API key token of the accountAdmin key, in the workspace "terraform", exits 0
    Then the workspace "terraform" installed "acme/vpc/aws" version "1.0.0" as the module "m", whose main.tf reads:
      """
      variable "cidr" {}
      resource "terraform_data" "vpc" { input = var.cidr }
      """
    When tofu init of "acme/vpc/aws" version "1.0.0" with the API key token of the accountAdmin key, in the workspace "tofu", exits 0
    Then the workspace "tofu" installed "acme/vpc/aws" version "1.0.0" as the module "m", whose main.tf reads:
      """
      variable "cidr" {}
      resource "terraform_data" "vpc" { input = var.cidr }
      """
    Given the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the browser opens the CLI's Terraform login through A
    And the member authorizes the Terraform login through A
    And the browser is sent to the CLI's listener with the state "s1" and a code
    And the CLI redeems the code through B as token "cli"
    When tofu init of "acme/vpc/aws" version "1.0.0" with the stored login of token "cli", in the workspace "login", exits 0
    Then the workspace "login" installed "acme/vpc/aws" version "1.0.0" as the module "m", whose main.tf reads:
      """
      variable "cidr" {}
      resource "terraform_data" "vpc" { input = var.cidr }
      """

    # A stack uses it from its own runs, and consumes it from the first
    # tracked one.
    # ref: C380, C381
    Given a commit to "main" of "infra" writing "main.tf":
      """
      module "m" {
        source  = "{registry.host}/acme/vpc/aws"
        version = "1.0.0"
        cidr    = "10.0.0.0/16"
      }
      """
    And the head of "main" of "infra" is kept as "infraHead"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{top}","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And it answers 201
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Idle","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{top}","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And it answers 201
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{infraHead}"}' through A
    And the answer's id names "proposed"
    Then token "h" eventually reads the run "proposed" in the state "FINISHED" through B
    And token "h" reads the stack "infra" using the module versions "" through A
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "" and counting 0 through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{infraHead}"}' through A
    And the answer's id names "tracked"
    Then token "h" eventually reads the run "tracked" in the state "UNCONFIRMED" through B
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{tracked}"}' through B
    Then token "h" eventually reads the run "tracked" in the state "FINISHED" through A
    And token "h" reads the stack "infra" using the module versions "terraform-aws-vpc 1.0.0" through B
    And token "h" reads the version "1.0.0" of "terraform-aws-vpc" consumed by "infra" and counting 1 through A

    # The next version triggers its consumers alone, and a push that names
    # a held number releases nothing.
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Roll out","type":"TRIGGER","space":"{top}","body":"package infraweave\ntrigger contains stack.id if { some stack in input.stacks }\n"}' through A
    And it answers 201
    And the answer's id names "rollout"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{rollout}" through B
    And it answers 200
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "two":
      | .infraweave/config.yml | module_version: 1.1.0\ntest_defaults:\n  terraform_workflow_tool: OPEN_TOFU\ntests:\n  - name: plain\n  - name: broken\n    negative: true\n    project_root: examples/broken\n |
    And GitLab pushes "twoPush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "one" to "two" on "main" through B
    Then token "h" eventually lists the version "1.1.0" of "terraform-aws-vpc" at the commit "two" with no triggeredBy, kept as the version "second", through A
    And token "h" eventually reads the version "second" of "terraform-aws-vpc" as "ACTIVE" through B
    And token "h" eventually reads the single policy-triggered run of stack "infra" from stack "terraform-aws-vpc" run "second" as "triggered" through A
    And token "h" reads no policy-triggered run of stack "idle" from stack "terraform-aws-vpc" run "second" through B
    And the outbox holds the version "second"'s module_version events of the states "ACTIVE"
    And token "h" eventually reads the run "triggered" in the state "FINISHED" through B
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "readme":
      | README.md | A VPC. |
    And GitLab pushes "readmePush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "two" to "readme" on "main" through A
    And GitLab delivery "readmePush" for integration "integration" settles
    And token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through B
    Then the answer lists the versions "1.1.0, 1.0.0"
    And the GitLab project "acme/platform/terraform-aws-vpc" has no commit status "infraweave/terraform-aws-vpc" on "readme"

    # A failed number is free again.
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "faulty":
      | main.tf                | variable "cidr" {}\nresource "terraform_data" "vpc" {\n  provisioner "local-exec" { command = "exit 1" }\n}\n |
      | .infraweave/config.yml | module_version: 1.2.0\ntest_defaults:\n  terraform_workflow_tool: OPEN_TOFU\ntests:\n  - name: plain\n  - name: broken\n    negative: true\n    project_root: examples/broken\n |
    And GitLab pushes "faultyPush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "readme" to "faulty" on "main" through B
    Then token "h" eventually lists the version "1.2.0" of "terraform-aws-vpc" at the commit "faulty" with no triggeredBy, kept as the version "failed", through A
    And token "h" eventually reads the version "failed" of "terraform-aws-vpc" as "FAILED" through B
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "repair":
      | main.tf | variable "cidr" {}\nresource "terraform_data" "vpc" { input = var.cidr }\n |
    And GitLab pushes "repairPush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "faulty" to "repair" on "main" through A
    Then token "h" eventually lists the version "1.2.0" of "terraform-aws-vpc" at the commit "repair" with no triggeredBy, kept as the version "third", through B
    And token "h" eventually reads the version "third" of "terraform-aws-vpc" as "ACTIVE" through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through B
    Then the answer lists the versions "1.2.0, 1.2.0, 1.1.0, 1.0.0"
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={failed}" through A
    Then the answer's state is '"FAILED"'

    # An account of the organization uses it while it is shared, and an
    # account of another organization never does.
    # ref: DV-112
    Given a certificate signing request for a P-256 key is kept as "devcsr"
    And token "b" sends "POST /api/v1/worker-pools" with '{"name":"Dev builders","space":"legacy","certificateSigningRequest":"{devcsr}"}' through A
    And the answer's id names "devpool"
    And token "b" starts the launcher "d" of the pool "devpool" with the key of "devcsr" through B
    And a commit to "main" of "edge" writing "main.tf":
      """
      module "m" {
        source  = "{registry.host}/acme/vpc/aws"
        version = "1.1.0"
        cidr    = "10.1.0.0/16"
      }
      """
    And the head of "main" of "edge" is kept as "edgeHead"
    And token "b" sends "POST /api/v1/stacks" with '{"input":{"name":"Edge","repository":"edge","branch":"main","provider":"GIT","repositoryURL":"{edge.url}","space":"legacy","workerPool":"{devpool}","vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And it answers 201
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":["acme-dev"]}' through A
    Then it answers 200
    When token "b" sends "POST /api/v1/stacks/edge/runs" with '{"commitSha":"{edgeHead}"}' through A
    And the answer's id names "applied"
    Then token "b" eventually reads the run "applied" in the state "UNCONFIRMED" through B
    When token "b" sends "POST /api/v1/stacks/edge/runs/confirm" with '{"run":"{applied}"}' through A
    Then token "b" eventually reads the run "applied" in the state "FINISHED" through B
    And token "h" reads the version "1.1.0" of "terraform-aws-vpc" consumed by "" and counting 1 through A
    When token "b" sends "GET /api/v1/shared-modules-v2" through B
    Then the answer lists the module shares "terraform-aws-vpc acme/{top} > acme-dev"
    When token "b" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then it answers a 404 problem "not-found"
    Given a commit to "main" of "edge" writing "main.tf":
      """
      module "m" {
        source  = "{registry.host}/acme/vpc/aws"
        version = "1.1.0"
        cidr    = "10.2.0.0/16"
      }
      """
    And the head of "main" of "edge" is kept as "edgeNext"
    When token "b" sends "POST /api/v1/stacks/edge/runs" with '{"commitSha":"{edgeNext}"}' through B
    And the answer's id names "held"
    Then token "b" eventually reads the run "held" in the state "UNCONFIRMED" through A
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":[]}' through B
    Then it answers 200
    When token "b" sends "POST /api/v1/stacks/edge/runs/confirm" with '{"run":"{held}"}' through A
    Then token "b" eventually reads the run "held" in the state "FINISHED" through B
    When token "b" sends "POST /api/v1/stacks/edge/runs" with '{"commitSha":"{edgeHead}"}' through A
    And the answer's id names "refused"
    Then token "b" eventually reads the run "refused" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, INITIALIZING, FAILED"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the otherAccount key through A
    Then the protocol lists the versions "" of "acme/vpc/aws"
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":["globex"]}' through B
    Then it answers a 422 problem "validation-failed"

    # A yanked version is unlisted and still downloads.
    When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{second}/yank" with '{"note":"Leaks a route."}' through A
    Then it answers 200
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={second}" through B
    Then the answer's state is '"ACTIVE"'
    And the answer's yanked is 'true'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the accountAdmin key through A
    Then the protocol lists the versions "1.0.0, 1.2.0" of "acme/vpc/aws"
    When terraform init of "acme/vpc/aws" version "1.1.0" with the API key token of the accountAdmin key, in the workspace "yanked", exits 1
    Then the output of the workspace "yanked" holds "Unresolvable module version constraint"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.1.0/download" with the API key token of the accountAdmin key through B
    Then the protocol answers 204 with the archive of the version "second"

    # A proposed change is tested at its own commit and releases nothing.
    When the GitLab project "acme/platform/terraform-aws-vpc" branches "feature" from "repair"
    And the GitLab project "acme/platform/terraform-aws-vpc" commits files on "feature" as "change":
      | main.tf | variable "cidr" {}\nresource "terraform_data" "vpc" { input = "vpc ${var.cidr}" }\n |
    And GitLab pushes "changePush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "repair" to "change" on "feature" through A
    Then token "h" eventually lists the TESTING runs titled "broken, plain" of the module "terraform-aws-vpc" at the commit "change" on "feature", the first kept as "test" and the second as "testPlain", through B
    And the GitLab project "acme/platform/terraform-aws-vpc" eventually has the commit statuses on "change":
      | infraweave/terraform-aws-vpc/plain  | success |
      | infraweave/terraform-aws-vpc/broken | success |
    And the GitLab project "acme/platform/terraform-aws-vpc" has no commit status "infraweave/terraform-aws-vpc" on "change"
    When token "h" sends "POST /api/v1/runs/search" with '{"input":{}}' through A
    Then the answer's edge of the run "test" is '{"isModule":true,"run":{"id":"{test}"},"stack":{"id":"terraform-aws-vpc"}}'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/versions?includeFailed=true" through B
    Then the answer lists the versions "1.2.0, 1.2.0, 1.1.0, 1.0.0"
    When GitLab sends request snapshots for integration "integration" through A:
      | id | action | project                         | head    | base | commit | draft |
      | 17 | open   | acme/platform/terraform-aws-vpc | feature | main | change | false |
    Then token "h" eventually lists the pull requests "17" of the module "terraform-aws-vpc" with the runs "test,testPlain" through B
    And token "h" lists 10 TESTING runs of the module "terraform-aws-vpc" through A

    # An approval policy holds the next version's test runs until they are
    # reviewed.
    Given token "h" sends "POST /api/v1/policies" with '{"name":"One approval","type":"APPROVAL","space":"{top}","body":"package infraweave\napprove if { input.stack.state == \"NONE\"; count(input.reviews.current.approvals) > 0 }\nreject if { count(input.reviews.current.rejections) > 0 }\n"}' through A
    And it answers 201
    And the answer's id names "approval"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/policies/{approval}" through B
    And it answers 200
    When the GitLab project "acme/platform/terraform-aws-vpc" commits files on "main" as "four":
      | .infraweave/config.yml | module_version: 1.3.0\ntest_defaults:\n  terraform_workflow_tool: OPEN_TOFU\ntests:\n  - name: plain\n  - name: broken\n    negative: true\n    project_root: examples/broken\n |
    And GitLab pushes "fourPush" of the project "acme/platform/terraform-aws-vpc" for integration "integration" from "repair" to "four" on "main" through B
    Then token "h" eventually lists the version "1.3.0" of "terraform-aws-vpc" at the commit "four" with no triggeredBy, kept as the version "reviewed", through A
    And token "h" eventually reads the version "reviewed" of "terraform-aws-vpc" naming 2 runs through B
    And the answer's run 1 is kept as "reviewedPlain"
    And the answer's run 2 is kept as "reviewedBroken"
    And token "h" eventually reads the run "reviewedPlain" of the module "terraform-aws-vpc" needing an approval through A
    And the answer's state is '"QUEUED"'
    And token "h" eventually reads the run "reviewedBroken" of the module "terraform-aws-vpc" needing an approval through B
    And the answer's state is '"QUEUED"'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={reviewed}" through A
    Then the answer's state is '"PENDING"'
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/review" with '{"run":"{reviewedPlain}","decision":"APPROVE"}' through A
    Then it answers 200
    When token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/runs/review" with '{"run":"{reviewedBroken}","decision":"APPROVE"}' through B
    Then it answers 200
    And token "h" eventually reads the version "reviewed" of "terraform-aws-vpc" as "ACTIVE" through A

    # A module with a runner image has its metadata read by a run.
    # ref: C33
    Given token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-dns","repositoryURL":"{terraform-aws-dns.url}","updateInput":{"branch":"main","space":"{top}","workerPool":"{pool}","runnerImage":"{runner.opentofu}"}}' through B
    And it answers 201
    When token "h" sends "POST /api/v1/modules/terraform-aws-dns/versions" with '{"version":"1.0.0"}' through A
    Then it answers 201
    And the answer's state is '"PENDING"'
    And the answer's metadata is 'null'
    And the answer's metadataParsingRun is kept as the run "parse", and its commit's message as "message"
    And the answer's id is kept as the version "parsed"
    When token "h" sends "GET /api/v1/modules/terraform-aws-dns/run?id={parse}" through B
    Then the answer's type is '"PARSE"'
    And token "h" eventually reads the run "parse" of the module "terraform-aws-dns" as "FINISHED" through A
    And the answer's run history is "QUEUED,READY,PREPARING,PERFORMING,FINISHED"
    And token "h" eventually reads the version "parsed" of "terraform-aws-dns" as "ACTIVE" through B
    And the answer's metadata.root.inputs lists the name "zone"

  @op:registryModuleDownload @op:registryFileDownload @op:moduleShare @op:modulePublish @case:success
  Scenario: A shared module and a published module install through the server's file route
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And a Git repository "terraform-aws-edge" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database, behind the registry's HTTPS front, with the settings '{"registry":{"download":{"mode":"proxy"}}}'
    And the accountAdmin key is exchanged through A for token "h"
    And the otherAccount key is exchanged through B for token "b"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" creates a module from the Git repository "terraform-aws-edge" in the space "{top}" through B
    And the head of "main" of "terraform-aws-vpc" is kept as "shared"
    And the head of "main" of "terraform-aws-edge" is kept as "published"
    And token "h" releases the versions "2.0.0" of "terraform-aws-edge" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through B
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":["acme-dev"]}' through A
    And it answers 200
    And token "h" sends "POST /api/v1/modules/terraform-aws-edge/publish" through B
    And it answers 200
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the otherAccount key through A
    Then the protocol answers 204
    And the answer's X-Terraform-Get is the server's file URL of the archive of the version "v1.0.0", kept as "sharedFile"
    When the registry is asked "GET /registry/modules/v1/acme/edge/aws/2.0.0/download" with no credential through B
    Then the protocol answers 204
    And the answer's X-Terraform-Get is the server's file URL of the archive of the version "v2.0.0", kept as "publishedFile"
    When terraform init of "acme/vpc/aws" version "1.0.0" with the API key token of the otherAccount key, in the workspace "terraformShared", exits 0
    Then the workspace "terraformShared" installed "acme/vpc/aws" version "1.0.0" as the module "m", holding the files of "terraform-aws-vpc" at "shared"
    When tofu init of "acme/vpc/aws" version "1.0.0" with the API key token of the otherAccount key, in the workspace "tofuShared", exits 0
    Then the workspace "tofuShared" installed "acme/vpc/aws" version "1.0.0" as the module "m", holding the files of "terraform-aws-vpc" at "shared"
    When terraform init of "acme/edge/aws" version "2.0.0" with no credential, in the workspace "terraformPublished", exits 0
    Then the workspace "terraformPublished" installed "acme/edge/aws" version "2.0.0" as the module "m", holding the files of "terraform-aws-edge" at "published"
    When tofu init of "acme/edge/aws" version "2.0.0" with no credential, in the workspace "tofuPublished", exits 0
    Then the workspace "tofuPublished" installed "acme/edge/aws" version "2.0.0" as the module "m", holding the files of "terraform-aws-edge" at "published"
