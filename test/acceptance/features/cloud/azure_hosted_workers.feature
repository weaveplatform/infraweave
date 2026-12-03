@run-credentials @postgres @objectstore @vcs @docker @tofu
Feature: Workers hosted on Azure assume AWS roles as their managed identity
  A launcher whose only identity is an Azure managed identity holds no
  AWS key: with launcher.cloud.aws.identity azure it assumes its own AWS
  role, launcher.cloud.aws.role_arn, with the identity's token for the
  Entra application launcher.cloud.aws.audience names, whose v2.0 issuer
  an IAM OIDC provider of the role's account trusts with that
  application as its client ID, and from that session the role of each
  WORKER_CREDENTIALS integration, chained, so for an hour at most. A
  launcher role that trusts another identity or another application
  fails the run in preparation, naming the integration and the
  launcher's role, never a token. The launchers run as the managed
  identity 7d7d7d7d-0000-4000-8000-000000000001 on a fake Azure whose
  issuer the scenario keeps as identity.azure, with no metadata server,
  and their own role is in the account 333333333333. The accountAdmin key is
  space-admin on the account's top space; stacks live in legacy, keep
  their state in infraweave and run on the pool, whose launcher is real.
  ref: decision 0020

  Background:
    Given the servers hold AWS credentials of the account "111111111111"
    And the installation registers an Entra application for Azure integrations
    And the launchers hold only the Azure managed identity "7d7d7d7d-0000-4000-8000-000000000001"
    And the launchers' AWS identity is the role "arn:aws:iam::333333333333:role/azure-workers", which their managed identity assumes for the Entra application "8e8e8e8e-0000-4000-8000-000000000001"
    And the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Gitea repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Deploy","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/deploy","generateCredentialsInWorker":true,"labels":[]}' through A
    And the answer's id names "deploy"
    And the AWS role "arn:aws:iam::222222222222:role/deploy" trusts the launchers' identity with the external ID "acme@{deploy}@infra@*" for up to 1 hours
    And token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{deploy}" with '{"read":true,"write":true}' through B

  @op:awsIntegrationCreate @op:awsIntegrationAttach @op:runTrigger @op:runConfirm @case:success
  Scenario: A tracked run plans and applies with an AWS role the launcher's managed identity obtains
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And AWS STS issued the run "run" credentials with the external IDs "acme@{deploy}@infra@read, acme@{deploy}@infra@write" alone
    And each assumption that issued the run "run" credentials was signed by a session the launchers' managed identity opened
    And AWS STS issued the run "run" credentials of the role "arn:aws:iam::222222222222:role/deploy" with the external ID "acme@{deploy}@infra@write", the session name "{run}@infra@acme", 3600 seconds and the session tags ""
    And the launchers' Google service account answered 0 tokens
    And no credential AWS STS issued is in an answer, a server's log, the database or any of at least 3 objects of the scenario's bucket
    And no token of the launchers' identities is in an answer, a server's log, the database or any of at least 3 objects of the scenario's bucket

  @op:runTrigger @op:run @case:failure
  Scenario: A launcher role that trusts another managed identity or another application fails the run in preparation, naming the integration
    Given the launchers' AWS role trusts the managed identity "7d7d7d7d-0000-4000-8000-000000000002" for the Entra application "8e8e8e8e-0000-4000-8000-000000000001"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "other"
    Then token "h" eventually reads the run "other" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, FAILED"
    And the answer's last state transition's note contains 'AWS integration Deploy could not assume role arn:aws:iam::222222222222:role/deploy: the launcher'
    And the answer's last state transition's note contains 'Azure managed identity could not assume its AWS role arn:aws:iam::333333333333:role/azure-workers: AccessDenied.'
    And AWS STS issued the run "other" credentials with the external IDs "" alone
    Given the launchers' AWS role trusts the managed identity "7d7d7d7d-0000-4000-8000-000000000001" for the Entra application "8e8e8e8e-0000-4000-8000-000000000002"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "audience"
    Then token "h" eventually reads the run "audience" in the state "FAILED" through A
    And the answer's last state transition's note contains 'AWS integration Deploy could not assume role arn:aws:iam::222222222222:role/deploy: the launcher'
    And the answer's last state transition's note contains 'Azure managed identity could not assume its AWS role arn:aws:iam::333333333333:role/azure-workers: AccessDenied.'
    And AWS STS issued the run "audience" credentials with the external IDs "" alone
    And no token of the launchers' identities is in an answer, a server's log, the database or any of at least 0 objects of the scenario's bucket
