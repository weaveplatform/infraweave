@kubernetes-worker-execution @kubernetes @postgres @vcs @tofu
Feature: A worker controller assumes its runs' AWS roles
  A Managed pool's slot launcher assumes the AWS role of an integration
  that generates credentials in the worker inside the worker controller,
  with the controller's own AWS identity, as a Docker launcher does with
  its own, and hands the run Pod the four AWS variables through the
  handoff, which the run's log masks. The fake AWS STS knows the servers'
  credentials, of account 111111111111, and the controllers', of the
  identity arn:aws:iam::333333333333:role/controller, which reach it
  through AWS_ENDPOINT_URL_STS. Each hook prints the SHA-256 of the four
  variables, which the scenario compares with the credentials the fake
  issued. Repositories are Gitea's; the accountAdmin key is space-admin on the
  account's top space.
  ref: decision 0006
  ref: decision 0008

  Background:
    Given the owned Terraform Kubernetes API and namespace are ready
    And the canonical worker CRDs are established in the owned cluster
    And a controller namespace "home" holds the accountAdmin management key
    And run Pods reach the scenario's servers, and the objects they sign, through the HTTPS front
    And the servers hold AWS credentials of the account "111111111111"
    And the launchers hold AWS credentials of the identity "arn:aws:iam::333333333333:role/controller"
    And the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "team"
    And a Gitea repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And 1 worker controller watch the controller namespaces
    And the Managed WorkerPool "build" of capacity 1 in the space "team" is applied in "home"
    And the WorkerPool "build" eventually has 1 registered slots, its pool kept as "build"
    And the WorkerPool "build" eventually reports ExecutorAvailable True "LauncherRunning"

  @op:awsIntegrationAttach @op:runTrigger @op:runConfirm @op:runLogs @case:success
  Scenario: A tracked run in Pods plans and applies with roles the controller assumes with its own AWS identity
    Given token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}","workerPool":"{build}","vendorConfig":{"opentofu":{}},"afterPlan":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"aws: $(d \"$AWS_ACCESS_KEY_ID\") $(d \"$AWS_SECRET_ACCESS_KEY\") $(d \"$AWS_SECURITY_TOKEN\") $(d \"$AWS_SESSION_TOKEN\")\"","echo \"secret: $AWS_SECRET_ACCESS_KEY\""],"afterApply":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"aws: $(d \"$AWS_ACCESS_KEY_ID\") $(d \"$AWS_SECRET_ACCESS_KEY\") $(d \"$AWS_SECURITY_TOKEN\") $(d \"$AWS_SESSION_TOKEN\")\""]},"manageState":true}' through B
    And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Deploy","space":"{team}","roleArn":"arn:aws:iam::222222222222:role/deploy","generateCredentialsInWorker":true,"durationSeconds":7200,"labels":[]}' through A
    And the answer's id names "deploy"
    And the AWS role "arn:aws:iam::222222222222:role/deploy" trusts the launchers' identity with the external ID "acme@{deploy}@infra@*" for up to 2 hours
    And token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{deploy}" with '{"read":true,"write":true}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And AWS STS issued the run "run" credentials with the external IDs "acme@{deploy}@infra@read, acme@{deploy}@infra@write" alone
    And the launchers' identity made each assumption that issued the run "run" credentials
    And AWS STS issued the run "run" credentials of the role "arn:aws:iam::222222222222:role/deploy" with the external ID "acme@{deploy}@infra@read", the session name "{run}@infra@acme", 7200 seconds and the session tags ""
    And the digests of the credentials AWS STS issued the run "run" with the external ID "acme@{deploy}@infra@read" are kept as "read"
    And the digests of the credentials AWS STS issued the run "run" with the external ID "acme@{deploy}@infra@write" are kept as "write"
    And token "h" reads the run "run"'s PLANNING log through A, which holds "{read}\nsecret: *****" and not "{write}"
    And token "h" reads the run "run"'s APPLYING log through B, which holds "{write}" and not "{read}"
