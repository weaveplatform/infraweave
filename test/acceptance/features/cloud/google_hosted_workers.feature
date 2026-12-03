@run-credentials @postgres @objectstore @vcs @docker @tofu
Feature: Workers hosted on Google Cloud sign in to AWS and Azure as their service account
  A launcher whose only identity is a Google service account holds no
  AWS key: with launcher.cloud.aws.identity gcp it assumes its own AWS
  role, launcher.cloud.aws.role_arn, with the account's ID token for
  sts.amazonaws.com, and from that session the role of each
  WORKER_CREDENTIALS integration, chained, so for an hour at most. A
  WORKER_IDENTITY Azure integration on a pool that declares the service
  account exchanges the account's token at Entra ID as before. A
  launcher role that trusts another service account or another audience
  fails the run in preparation, naming the integration and the
  launcher's role, never a token. The launchers run as the service
  account 112233445566778899000 on a fake Google Cloud whose issuer the
  scenario keeps as identity.google, with no managed identity endpoint;
  AWS STS takes that issuer as Google's, and their own role is in the
  account 333333333333. The hooks exchange the token at the fake Entra
  ID as the azurerm provider does. The accountAdmin key is space-admin on the
  account's top space; stacks live in legacy, keep their state in
  infraweave and run on the pool, whose launcher is real.
  ref: decision 0020

  Background:
    Given the servers hold AWS credentials of the account "111111111111"
    And the installation registers an Entra application for Azure integrations
    And the launchers hold only the Google service account "112233445566778899000"
    And the launchers' AWS identity is the role "arn:aws:iam::333333333333:role/gcp-workers", which their Google service account assumes
    And the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And Entra ID serves the run containers too, verifying federation tokens against the issuer through B
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Gitea repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"GOOGLE_SERVICE_ACCOUNT","issuer":"{identity.google}","subject":"112233445566778899000"}}' through B
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["sh /mnt/workspace/azure-exchange.sh"],"afterApply":["sh /mnt/workspace/azure-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "Azure" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "azure/azure-exchange.sh" and setting:
      | AZURE_AUTHORITY_HOST | {entra.url} |
    And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Deploy","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/deploy","generateCredentialsInWorker":true,"labels":[]}' through A
    And the answer's id names "deploy"
    And the AWS role "arn:aws:iam::222222222222:role/deploy" trusts the launchers' identity with the external ID "acme@{deploy}@infra@*" for up to 1 hours
    And token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{deploy}" with '{"read":true,"write":true}' through B
    And token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Azure","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","credentialType":"WORKER_IDENTITY","labels":[]}' through A
    And the answer's id names "azure"
    And the tenant "9a9b9c9d-0000-1111-2222-333344445555" consents to the application of the Azure integration "azure"
    And token "h" sends "PUT /api/v1/stacks/infra/azure-integrations/{azure}" with '{"read":true,"write":true}' through B

  @op:workerPoolPatch @op:awsIntegrationCreate @op:awsIntegrationAttach @op:azureIntegrationCreate @op:azureIntegrationAttach @op:runTrigger @op:runConfirm @op:runLogs @case:success
  Scenario: A tracked run plans and applies with an AWS role and an Entra token the launcher's Google service account obtains
    Given the application of the Azure integration "azure" trusts the worker identities:
      | {identity.google} | 112233445566778899000 |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And AWS STS issued the run "run" credentials with the external IDs "acme@{deploy}@infra@read, acme@{deploy}@infra@write" alone
    And each assumption that issued the run "run" credentials was signed by a session the launchers' Google service account opened
    And AWS STS issued the run "run" credentials of the role "arn:aws:iam::222222222222:role/deploy" with the external ID "acme@{deploy}@infra@write", the session name "{run}@infra@acme", 3600 seconds and the session tags ""
    And token "h" reads the run "run"'s PLANNING log through A, which holds "entra: issued a Bearer token" and not "entra: refused"
    And token "h" reads the run "run"'s APPLYING log through B, which holds "entra: issued a Bearer token" and not "entra: refused"
    And Entra ID issued the application of the Azure integration "azure" tokens for the launchers' Google service account
    And the launchers' Azure managed identity answered 0 tokens
    And no credential AWS STS issued is in an answer, a server's log, the database or any of at least 3 objects of the scenario's bucket
    And no token of the launchers' identities is in an answer, a server's log, the database or any of at least 3 objects of the scenario's bucket

  @op:runTrigger @op:run @case:failure
  Scenario: A launcher role that trusts another service account or another audience fails the run in preparation, naming the integration
    Given the launchers' AWS role trusts the service account "112233445566778899001" for the audience "sts.amazonaws.com"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "other"
    Then token "h" eventually reads the run "other" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, FAILED"
    And the answer's last state transition's note contains 'AWS integration Deploy could not assume role arn:aws:iam::222222222222:role/deploy: the launcher'
    And the answer's last state transition's note contains 'Google service account could not assume its AWS role arn:aws:iam::333333333333:role/gcp-workers: AccessDenied.'
    And AWS STS issued the run "other" credentials with the external IDs "" alone
    Given the launchers' AWS role trusts the service account "112233445566778899000" for the audience "https://infraweave.example.com"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "audience"
    Then token "h" eventually reads the run "audience" in the state "FAILED" through A
    And the answer's last state transition's note contains 'AWS integration Deploy could not assume role arn:aws:iam::222222222222:role/deploy: the launcher'
    And the answer's last state transition's note contains 'Google service account could not assume its AWS role arn:aws:iam::333333333333:role/gcp-workers: AccessDenied.'
    And AWS STS issued the run "audience" credentials with the external IDs "" alone
    And no token of the launchers' identities is in an answer, a server's log, the database or any of at least 0 objects of the scenario's bucket
