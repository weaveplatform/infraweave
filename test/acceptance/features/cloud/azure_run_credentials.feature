@run-credentials @postgres @objectstore @vcs @docker @tofu
Feature: Runs receive the Azure credentials of their stack's Azure integration
  A run of a stack with an Azure integration attached receives, from the
  side its phase reads, ARM_CLIENT_ID and ARM_TENANT_ID of the
  integration's Entra application, and ARM_SUBSCRIPTION_ID from the
  attachment or else the integration's default. A client secret
  integration, the default, has a password the server adds when it
  creates the application and keeps sealed, which runs receive in
  ARM_CLIENT_SECRET; the run's log masks it, and no log, artifact, saved
  workspace, answer, server log or database row holds it. A federated
  credential integration has no password: its application holds one
  federated identity credential per attached stack, run type and scope,
  which trusts the subject, issuer and audience of that run's OIDC
  federation token, and runs receive ARM_USE_OIDC and
  ARM_OIDC_TOKEN_FILE_PATH, the token's file, to present it with. Every
  attachment write brings the credentials in line, switching type removes
  the other's passwords or credentials, and an application past Entra's
  20 credentials is refused. A stack's runtimeConfig lists the computed
  variables. The hooks exchange the credentials they receive at the fake
  Entra ID as the azurerm provider does, printing whether Entra issued a
  token and the SHA-256 of a client secret, which the scenario compares
  with the password Graph holds; the customer's tenant is
  9a9b9c9d-0000-1111-2222-333344445555, whose admin consents to the
  application. The accountAdmin key is space-admin on the account's top space;
  stacks live in legacy, keep their state in infraweave and run on the
  pool, whose launcher is real. A client secret's daily rotation runs on
  a clock no scenario controls, so the domain's tests cover it.
  ref: decision 0006
  ref: decision 0013
  ref: decision 0021
  ref: report 12 section 3.1

  Background:
    Given the installation registers an Entra application for Azure integrations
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

  @op:azureIntegrationCreate @op:azureIntegrationAttach @op:runTrigger @op:runConfirm @op:runLogs @op:stack @case:success
  Scenario: A client secret integration's runs sign in to Entra ID with its sealed secret, which no log, object or answer holds
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"azure: $(d \"$ARM_CLIENT_SECRET\")\"","echo \"secret: $ARM_CLIENT_SECRET\"","echo \"arm: $ARM_TENANT_ID $ARM_SUBSCRIPTION_ID ${ARM_USE_OIDC:-no-oidc}\"","sh /mnt/workspace/azure-exchange.sh"],"afterApply":["sh /mnt/workspace/azure-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "Azure" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "azure/azure-exchange.sh" and setting:
      | AZURE_AUTHORITY_HOST | {entra.url} |
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","defaultSubscriptionId":"11111111-2222-3333-4444-000000000001","labels":[]}' through A
    Then it answers 201
    And the answer's id names "deploy"
    And the answer's credentialType is '"CLIENT_SECRET"'
    And the application of the Azure integration "deploy" holds 1 password and 0 federated credentials
    And the tenant "9a9b9c9d-0000-1111-2222-333344445555" consents to the application of the Azure integration "deploy"
    When token "h" sends "PUT /api/v1/stacks/infra/azure-integrations/{deploy}" with '{"read":true,"write":true,"subscriptionId":"11111111-2222-3333-4444-000000000002"}' through B
    Then it answers 200
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then the answer's runtimeConfig lists the computed write-only variables "ARM_CLIENT_ID, ARM_CLIENT_SECRET, ARM_SUBSCRIPTION_ID, ARM_TENANT_ID"
    And the digest of the Azure integration "deploy"'s client secret is kept as "secret"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s PLANNING log through A, which holds "{secret}\nsecret: *****" and not "entra: refused"
    And token "h" reads the run "run"'s PLANNING log through B, which holds "arm: 9a9b9c9d-0000-1111-2222-333344445555 11111111-2222-3333-4444-000000000002 no-oidc" and not "000000000001"
    And token "h" reads the run "run"'s PLANNING log through A, which holds "entra: issued a Bearer token" and not "entra: refused"
    And token "h" reads the run "run"'s APPLYING log through B, which holds "entra: issued a Bearer token" and not "entra: refused"
    And Entra ID issued the application of the Azure integration "deploy" a token for its client secret in the tenant "9a9b9c9d-0000-1111-2222-333344445555"
    And no client secret of an Azure integration is in an answer, a server's log, the database or any of at least 3 objects of the scenario's bucket

  @op:azureIntegrationCreate @op:azureIntegrationAttach @op:azureIntegrationAttachmentUpdate @op:azureIntegrationDetach @op:azureIntegrationUpdate @op:azureIntegrationPatch @op:azureIntegration @op:runTrigger @op:runConfirm @op:runLogs @op:stack @case:success
  Scenario: A federated credential integration's runs sign in to Entra ID with their own federation token, and switching type swaps its credentials
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["echo \"oidc: $ARM_USE_OIDC $ARM_OIDC_TOKEN_FILE_PATH ${ARM_CLIENT_SECRET:-no-secret}\"","sh /mnt/workspace/azure-exchange.sh"],"afterApply":["sh /mnt/workspace/azure-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "Azure" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "azure/azure-exchange.sh" and setting:
      | AZURE_AUTHORITY_HOST | {entra.url} |
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","credentialType":"FEDERATED_CREDENTIAL","labels":[]}' through A
    Then it answers 201
    And the answer's id names "deploy"
    And the answer's credentialType is '"FEDERATED_CREDENTIAL"'
    And the application of the Azure integration "deploy" holds 0 passwords and 0 federated credentials
    And the tenant "9a9b9c9d-0000-1111-2222-333344445555" consents to the application of the Azure integration "deploy"
    When token "h" sends "PUT /api/v1/stacks/infra/azure-integrations/{deploy}" with '{"read":true,"write":true}' through B
    Then it answers 200
    And the answer's id names "att"
    And the application of the Azure integration "deploy" trusts the subjects:
      | space:legacy:stack:infra:run_type:TRACKED:scope:read   |
      | space:legacy:stack:infra:run_type:PROPOSED:scope:read  |
      | space:legacy:stack:infra:run_type:TRACKED:scope:write  |
      | space:legacy:stack:infra:run_type:TASK:scope:write     |
      | space:legacy:stack:infra:run_type:DESTROY:scope:write  |
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then the answer's runtimeConfig lists the computed write-only variables "ARM_CLIENT_ID, ARM_OIDC_TOKEN_FILE_PATH, ARM_TENANT_ID, ARM_USE_OIDC"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s PLANNING log through A, which holds "oidc: true /mnt/workspace/infraweave.oidc no-secret" and not "entra: refused"
    And token "h" reads the run "run"'s PLANNING log through B, which holds "entra: issued a Bearer token" and not "entra: refused"
    And token "h" reads the run "run"'s APPLYING log through A, which holds "entra: issued a Bearer token" and not "entra: refused"
    And Entra ID issued the run "run" tokens for its verified federation tokens through the application of the Azure integration "deploy"
    When token "h" sends "PUT /api/v1/azure-integration-attachments/{att}" with '{"read":true,"write":false}' through A
    Then it answers 200
    And the application of the Azure integration "deploy" holds 0 passwords and 2 federated credentials
    When token "h" sends "PUT /api/v1/azure-integrations/{deploy}" with '{"name":"Deploy","space":"legacy","labels":[],"credentialType":"CLIENT_SECRET"}' through B
    Then it answers 200
    And the answer's credentialType is '"CLIENT_SECRET"'
    And the application of the Azure integration "deploy" holds 1 password and 0 federated credentials
    When token "h" sends "PUT /api/v1/azure-integrations/{deploy}" with '{"name":"Deploy","space":"legacy","labels":[]}' through A
    Then it answers 200
    And the answer's credentialType is '"CLIENT_SECRET"'
    When token "h" sends "PATCH /api/v1/azure-integrations/{deploy}" with '{"credentialType":"FEDERATED_CREDENTIAL"}' through B
    Then it answers 200
    And the application of the Azure integration "deploy" holds 0 passwords and 2 federated credentials
    When token "h" sends "GET /api/v1/azure-integrations/{deploy}" through A
    Then the answer's credentialType is '"FEDERATED_CREDENTIAL"'
    When token "h" sends "DELETE /api/v1/azure-integration-attachments/{att}" through B
    Then it answers 200
    And the application of the Azure integration "deploy" holds 0 passwords and 0 federated credentials

  @op:azureIntegrationCreate @op:azureIntegrationUpdate @op:azureIntegrationPatch @op:azureIntegrationAttach @op:runTrigger @op:runLogs @case:failure
  Scenario: An unknown credential type, an application past Entra's 20 federated credentials or Graph failing is refused, and a tenant without consent fails the run
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","credentialType":"PASSWORD","labels":[]}' through A
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/credentialType" as "enum"
    And Microsoft Graph holds 0 Entra applications
    Given token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","credentialType":"FEDERATED_CREDENTIAL","labels":[]}' through B
    And the answer's id names "deploy"
    When token "h" sends "PATCH /api/v1/azure-integrations/{deploy}" with '{"credentialType":"PASSWORD"}' through A
    Then it answers a 400 problem "invalid-request"
    When token "h" sends "PUT /api/v1/azure-integrations/{deploy}" with '{"name":"Deploy","space":"legacy","labels":[],"credentialType":"PASSWORD"}' through B
    Then it answers a 400 problem "invalid-request"
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"S1","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"S2","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through B
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"S3","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"S4","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through B
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"S5","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    And token "h" sends "PUT /api/v1/stacks/s1/azure-integrations/{deploy}" with '{"read":true,"write":true}' through B
    And token "h" sends "PUT /api/v1/stacks/s2/azure-integrations/{deploy}" with '{"read":true,"write":true}' through A
    And token "h" sends "PUT /api/v1/stacks/s3/azure-integrations/{deploy}" with '{"read":true,"write":true}' through B
    And token "h" sends "PUT /api/v1/stacks/s4/azure-integrations/{deploy}" with '{"read":true,"write":true}' through A
    And the application of the Azure integration "deploy" holds 0 passwords and 20 federated credentials
    When token "h" sends "PUT /api/v1/stacks/s5/azure-integrations/{deploy}" with '{"read":true,"write":false}' through B
    Then it answers a 409 problem "invalid-state"
    And the application of the Azure integration "deploy" holds 0 passwords and 20 federated credentials
    Given token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Spare","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","credentialType":"FEDERATED_CREDENTIAL","labels":[]}' through A
    And the answer's id names "spare"
    And Microsoft Graph is unavailable
    When token "h" sends "PUT /api/v1/stacks/s5/azure-integrations/{spare}" with '{"read":true,"write":false}' through A
    Then it answers a 503 problem "service-unavailable"
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Down","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through B
    Then it answers a 503 problem "service-unavailable"
    Given Microsoft Graph is available again
    And the application of the Azure integration "spare" holds 0 passwords and 0 federated credentials
    When token "h" sends "GET /api/v1/azure-integrations/{spare}" through B
    Then the answer's attached stacks are ""
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["sh /mnt/workspace/azure-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "Azure" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "azure/azure-exchange.sh" and setting:
      | AZURE_AUTHORITY_HOST | {entra.url} |
    And token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Unconsented","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through A
    And the answer's id names "unconsented"
    And token "h" sends "PUT /api/v1/stacks/infra/azure-integrations/{unconsented}" with '{"read":true,"write":true}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And token "h" reads the run "run"'s PLANNING log through A, which holds "entra: refused: AADSTS700016" and not "entra: issued"
