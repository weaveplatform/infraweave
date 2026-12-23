@kubernetes-worker-execution @kubernetes @postgres @vcs @tofu
Feature: A worker controller signs its runs in to Azure with its own identity
  A Managed WorkerPool declares in spec.identity the platform identity
  its workers hold, which the controller writes to its remote pool. Its
  slot launcher exchanges the identity the worker controller holds for
  an Azure integration that trusts the workers' identity, inside the
  controller, as a Docker launcher does with its own, and hands the run
  Pod the identity's token in ARM_OIDC_TOKEN through the handoff, which
  the run's log masks. The server keeps a managed identity's object ID
  in lower case, which the controller does not take for drift. The
  controllers hold the managed identity
  aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee on a fake platform whose issuer
  the scenario keeps as identity.azure, and reach the fake Entra ID over
  TLS. A controller on AKS presents its own service account's token, which
  its cluster projects into its Pod and whose issuer is kept as
  identity.kubernetes, and asks for no managed identity. Repositories are
  Gitea's; the accountAdmin key is space-admin on the account's top space.
  ref: decision 0006
  ref: decision 0008

  Background:
    Given the owned Terraform Kubernetes API and namespace are ready
    And the canonical worker CRDs are established in the owned cluster
    And a controller namespace "home" holds the accountAdmin management key
    And run Pods reach the scenario's servers, and the objects they sign, through the HTTPS front
    And the installation registers an Entra application for Azure integrations
    And the launchers hold the Azure managed identity "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" and the Google service account "112233445566778899000"
    And the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "team"
    And a Git repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"

  @op:workerPool @op:azureIntegrationCreate @op:azureIntegrationAttach @op:runTrigger @op:runConfirm @op:runLogs @case:success
  Scenario: A tracked run in Pods plans and applies with the identity token the controller exchanged
    Given 1 worker controller watch the controller namespaces
    And the Managed WorkerPool "build" of capacity 1 in the space "team", declaring the Azure managed identity "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE" of the issuer "{identity.azure}", is applied in "home"
    And the WorkerPool "build" eventually has 1 registered slots, its pool kept as "build"
    And the WorkerPool "build" eventually reports ExecutorAvailable True "LauncherRunning"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "GET /api/v1/worker-pools/{build}" through A
    And the answer's identity is '{"provider":"AZURE_MANAGED_IDENTITY","issuer":"{identity.azure}","subject":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}'
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}","workerPool":"{build}","vendorConfig":{"opentofu":{}},"afterPlan":["echo \"oidc: $ARM_USE_OIDC $ARM_OIDC_TOKEN\""],"afterApply":["echo \"oidc: $ARM_USE_OIDC $ARM_OIDC_TOKEN\""]},"manageState":true}' through B
    And token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"{team}","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","credentialType":"WORKER_IDENTITY","labels":[]}' through A
    And the answer's id names "deploy"
    And the tenant "9a9b9c9d-0000-1111-2222-333344445555" consents to the application of the Azure integration "deploy"
    And token "h" sends "PUT /api/v1/stacks/infra/azure-integrations/{deploy}" with '{"read":true,"write":true}' through B
    And the application of the Azure integration "deploy" trusts the worker identities:
      | {identity.azure} | aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s PLANNING log through A, which holds "oidc: true *****" and not "oidc: true \n"
    And token "h" reads the run "run"'s APPLYING log through B, which holds "oidc: true *****" and not "oidc: true \n"
    And Entra ID issued the application of the Azure integration "deploy" tokens for the launchers' Azure managed identity

  @op:workerPool @op:azureIntegrationCreate @op:azureIntegrationAttach @op:runTrigger @op:runConfirm @op:runLogs @case:success
  Scenario: A tracked run in Pods plans and applies with the service account token the cluster projected
    Given the launchers' cluster projects them the token of the service account "system:serviceaccount:home:workers-worker-controller"
    And 1 worker controller watch the controller namespaces
    And the Managed WorkerPool "build" of capacity 1 in the space "team", declaring the Kubernetes service account "system:serviceaccount:home:workers-worker-controller" of the issuer "{identity.kubernetes}", is applied in "home"
    And the WorkerPool "build" eventually has 1 registered slots, its pool kept as "build"
    And the WorkerPool "build" eventually reports ExecutorAvailable True "LauncherRunning"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "GET /api/v1/worker-pools/{build}" through A
    And the answer's identity is '{"provider":"KUBERNETES_SERVICE_ACCOUNT","issuer":"{identity.kubernetes}","subject":"system:serviceaccount:home:workers-worker-controller"}'
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}","workerPool":"{build}","vendorConfig":{"opentofu":{}},"afterPlan":["echo \"oidc: $ARM_USE_OIDC $ARM_OIDC_TOKEN\""],"afterApply":["echo \"oidc: $ARM_USE_OIDC $ARM_OIDC_TOKEN\""]},"manageState":true}' through B
    And token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"{team}","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","credentialType":"WORKER_IDENTITY","labels":[]}' through A
    And the answer's id names "deploy"
    And the tenant "9a9b9c9d-0000-1111-2222-333344445555" consents to the application of the Azure integration "deploy"
    And token "h" sends "PUT /api/v1/stacks/infra/azure-integrations/{deploy}" with '{"read":true,"write":true}' through B
    And the application of the Azure integration "deploy" trusts the worker identities:
      | {identity.kubernetes} | system:serviceaccount:home:workers-worker-controller |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s PLANNING log through A, which holds "oidc: true *****" and not "oidc: true \n"
    And token "h" reads the run "run"'s APPLYING log through B, which holds "oidc: true *****" and not "oidc: true \n"
    And Entra ID issued the application of the Azure integration "deploy" tokens for the launchers' Kubernetes service account
    And the launchers' Azure managed identity answered 0 tokens
