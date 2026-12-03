@run-credentials @postgres @objectstore @vcs @docker @tofu
Feature: Runs sign in to Azure with the identity their worker holds
  A worker identity integration has no password and trusts no run token:
  its Entra application holds one federated identity credential for
  api://AzureADTokenExchange per identity the pools of its attached
  stacks declare, an Azure managed identity or a Google service account,
  which attachment writes and the hourly maintenance bring in line.
  Before a phase starts, the launcher asks its platform for a token of
  its own identity, from the managed identity endpoint or the metadata
  server, and exchanges it at Entra ID as the integration's application,
  so a refusal fails the run in preparation, naming the integration and
  Entra's code. The run receives ARM_CLIENT_ID, ARM_TENANT_ID and
  ARM_USE_OIDC from the server and the identity's token in
  ARM_OIDC_TOKEN from the launcher, which the run's log masks, and no
  answer, server log, database row or object of the bucket holds it. A
  stack on a pool that declares no identity fails in preparation, naming
  the pool and the integration. The launchers hold the managed identity
  aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee and the service account
  112233445566778899000, on a fake platform whose issuers the scenario
  keeps as identity.azure and identity.google. The hooks exchange the
  token at the fake Entra ID as the azurerm provider does. The accountAdmin key
  is space-admin on the account's top space; stacks live in legacy, keep
  their state in infraweave and run on the pool, whose launcher is real.
  ref: decision 0006
  ref: decision 0008

  Background:
    Given the installation registers an Entra application for Azure integrations
    And the launchers hold the Azure managed identity "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" and the Google service account "112233445566778899000"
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
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["echo \"oidc: $ARM_USE_OIDC $ARM_OIDC_TOKEN ${ARM_CLIENT_SECRET:-no-secret} ${ARM_OIDC_TOKEN_FILE_PATH:-no-file}\"","sh /mnt/workspace/azure-exchange.sh"],"afterApply":["sh /mnt/workspace/azure-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "Azure" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "azure/azure-exchange.sh" and setting:
      | AZURE_AUTHORITY_HOST | {entra.url} |

  @op:workerPoolPatch @op:azureIntegrationCreate @op:azureIntegrationAttach @op:azureIntegrationAttachmentUpdate @op:azureIntegrationPatch @op:runTrigger @op:runConfirm @op:runLogs @op:stack @case:success
  Scenario: Runs sign in to Entra ID with the managed identity, then the service account, their launcher holds
    Given token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"AZURE_MANAGED_IDENTITY","issuer":"{identity.azure}","subject":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}}' through B
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","credentialType":"WORKER_IDENTITY","labels":[]}' through A
    Then it answers 201
    And the answer's id names "deploy"
    And the answer's credentialType is '"WORKER_IDENTITY"'
    And the application of the Azure integration "deploy" holds 0 passwords and 0 federated credentials
    And the tenant "9a9b9c9d-0000-1111-2222-333344445555" consents to the application of the Azure integration "deploy"
    When token "h" sends "PUT /api/v1/stacks/infra/azure-integrations/{deploy}" with '{"read":true,"write":true}' through B
    Then it answers 200
    And the answer's id names "att"
    And the application of the Azure integration "deploy" trusts the worker identities:
      | {identity.azure} | aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee |
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then the answer's runtimeConfig lists the computed write-only variables "ARM_CLIENT_ID, ARM_OIDC_TOKEN, ARM_TENANT_ID, ARM_USE_OIDC"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s PLANNING log through A, which holds "oidc: true ***** no-secret no-file" and not "entra: refused"
    And token "h" reads the run "run"'s PLANNING log through B, which holds "entra: issued a Bearer token" and not "entra: refused"
    And token "h" reads the run "run"'s APPLYING log through A, which holds "entra: issued a Bearer token" and not "entra: refused"
    And Entra ID issued the application of the Azure integration "deploy" tokens for the launchers' Azure managed identity
    And the launchers' Google service account answered 0 tokens
    Given token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"GOOGLE_SERVICE_ACCOUNT","issuer":"{identity.google}","subject":"112233445566778899000"}}' through B
    When token "h" sends "PUT /api/v1/azure-integration-attachments/{att}" with '{"read":true,"write":false}' through A
    Then it answers 200
    And the application of the Azure integration "deploy" trusts the worker identities:
      | {identity.google} | 112233445566778899000 |
    When token "h" sends "POST /api/v1/stacks/infra/proposed-runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "proposed"
    Then token "h" eventually reads the run "proposed" in the state "FINISHED" through A
    And token "h" reads the run "proposed"'s PLANNING log through B, which holds "entra: issued a Bearer token" and not "entra: refused"
    And Entra ID issued the application of the Azure integration "deploy" tokens for the launchers' Google service account
    When token "h" sends "PATCH /api/v1/azure-integrations/{deploy}" with '{"credentialType":"CLIENT_SECRET"}' through A
    Then it answers 200
    And the application of the Azure integration "deploy" holds 1 password and 0 federated credentials
    And no token of the launchers' identities is in an answer, a server's log, the database or any of at least 3 objects of the scenario's bucket

  @op:azureIntegrationCreate @op:azureIntegrationAttach @op:azureIntegrationAttachmentUpdate @op:workerPoolPatch @op:runTrigger @op:run @case:failure
  Scenario: A pool that declares no identity, or an identity the application does not trust, fails the run in preparation
    Given token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","credentialType":"WORKER_IDENTITY","labels":[]}' through A
    And the answer's id names "deploy"
    And the tenant "9a9b9c9d-0000-1111-2222-333344445555" consents to the application of the Azure integration "deploy"
    When token "h" sends "PUT /api/v1/stacks/infra/azure-integrations/{deploy}" with '{"read":true,"write":true}' through B
    Then it answers 200
    And the answer's id names "att"
    And the application of the Azure integration "deploy" holds 0 passwords and 0 federated credentials
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "bare"
    Then token "h" eventually reads the run "bare" in the state "FAILED" through B
    And the answer's last state transition's note contains 'Azure integration Deploy trusts the identity of the worker pool its stack runs on, and worker pool Builders declares no identity.'
    And the launchers' Azure managed identity answered 0 tokens
    Given token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"AZURE_MANAGED_IDENTITY","issuer":"{identity.azure}","subject":"ffffffff-0000-0000-0000-000000000000"}}' through B
    And token "h" sends "PUT /api/v1/azure-integration-attachments/{att}" with '{"read":true,"write":true}' through A
    And the application of the Azure integration "deploy" trusts the worker identities:
      | {identity.azure} | ffffffff-0000-0000-0000-000000000000 |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "untrusted"
    Then token "h" eventually reads the run "untrusted" in the state "FAILED" through A
    And the answer's history is the states "QUEUED, READY, PREPARING, FAILED"
    And the answer's last state transition's note contains 'Azure integration Deploy could not exchange the worker'
    And the answer's last state transition's note contains 'identity: Entra ID refused it: AADSTS700213.'
    And the launchers' Azure managed identity answered 1 token
