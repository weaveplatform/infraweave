@run-credentials @postgres @objectstore @vcs @docker @tofu
Feature: Workers hosted on AWS sign in to Azure with their IAM role
  A pool whose workers run on AWS declares AWS_IAM_ROLE, the issuer of
  its account's outbound identity federation and the role's ARN. A
  WORKER_IDENTITY Azure integration's application trusts that issuer and
  subject, and before each phase the launcher asks STS for a web
  identity token of its role for api://AzureADTokenExchange through
  sts:GetWebIdentityToken and exchanges it at Entra ID as the
  integration's application, holding no Azure secret. An application
  that trusts another role fails the run in preparation, naming the
  integration and Entra's code, never a token. The launchers hold only a
  session of the role arn:aws:iam::444444444444:role/workers from a fake
  container credentials endpoint, and the account's outbound issuer is
  kept as identity.aws. The hooks exchange the token at the fake Entra
  ID as the azurerm provider does. The accountAdmin key is space-admin on the
  account's top space; stacks live in legacy, keep their state in
  infraweave and run on the pool, whose launcher is real.
  ref: decision 0006
  ref: decision 0020

  Background:
    Given the servers hold AWS credentials of the account "111111111111"
    And the installation registers an Entra application for Azure integrations
    And the launchers run on AWS as a session of the role "arn:aws:iam::444444444444:role/workers", whose account's outbound identity federation is on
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
    And token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"AWS_IAM_ROLE","issuer":"{identity.aws}","subject":"arn:aws:iam::444444444444:role/workers"}}' through B
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["sh /mnt/workspace/azure-exchange.sh"],"afterApply":["sh /mnt/workspace/azure-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "Azure" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "azure/azure-exchange.sh" and setting:
      | AZURE_AUTHORITY_HOST | {entra.url} |
    And token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","credentialType":"WORKER_IDENTITY","labels":[]}' through A
    And the answer's id names "deploy"
    And the tenant "9a9b9c9d-0000-1111-2222-333344445555" consents to the application of the Azure integration "deploy"

  @op:workerPoolPatch @op:azureIntegrationCreate @op:azureIntegrationAttach @op:runTrigger @op:runConfirm @op:runLogs @case:success
  Scenario: A tracked run plans and applies with an Entra token the launcher's AWS role obtains
    When token "h" sends "PUT /api/v1/stacks/infra/azure-integrations/{deploy}" with '{"read":true,"write":true}' through B
    Then it answers 200
    And the application of the Azure integration "deploy" trusts the worker identities:
      | {identity.aws} | arn:aws:iam::444444444444:role/workers |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s PLANNING log through A, which holds "entra: issued a Bearer token" and not "entra: refused"
    And token "h" reads the run "run"'s APPLYING log through B, which holds "entra: issued a Bearer token" and not "entra: refused"
    And Entra ID issued the application of the Azure integration "deploy" tokens for the launchers' AWS role
    And no web identity token AWS STS issued is in an answer, a server's log, the database or any of at least 3 objects of the scenario's bucket

  @op:workerPoolPatch @op:azureIntegrationAttach @op:azureIntegrationAttachmentUpdate @op:runTrigger @op:run @case:failure
  Scenario: An application that trusts another role fails the run in preparation, naming the integration
    Given token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"AWS_IAM_ROLE","issuer":"{identity.aws}","subject":"arn:aws:iam::444444444444:role/other"}}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/azure-integrations/{deploy}" with '{"read":true,"write":true}' through A
    And the application of the Azure integration "deploy" trusts the worker identities:
      | {identity.aws} | arn:aws:iam::444444444444:role/other |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "untrusted"
    Then token "h" eventually reads the run "untrusted" in the state "FAILED" through A
    And the answer's history is the states "QUEUED, READY, PREPARING, FAILED"
    And the answer's last state transition's note contains 'Azure integration Deploy could not exchange the worker'
    And the answer's last state transition's note contains 'identity: Entra ID refused it: AADSTS700213.'
    And no web identity token AWS STS issued is in an answer, a server's log, the database or any of at least 0 objects of the scenario's bucket
