@run-credentials @postgres @objectstore @vcs @docker @tofu
Feature: Runs read Google Cloud with a token their worker generates
  A stack's Google Cloud integration that generates its credentials in
  the worker names the customer's workload identity provider and service
  account, and the installation creates no service account and needs no
  Google Cloud project. Before a phase starts, the launcher asks its
  platform for a token of the identity its pool declares, an AWS role's
  web identity token or a Google service account's ID token for the
  provider's default audience, or an Azure managed identity's token for
  the integration's audience, or reads the service account token its
  Kubernetes cluster projects, exchanges it at the customer's Security
  Token Service and impersonates the service account through IAM
  Credentials, handing the run GOOGLE_OAUTH_ACCESS_TOKEN, which the run's
  log masks. The run's specification names the exchange, and neither its
  clear nor its sealed part holds a Google Cloud credential. A refused
  exchange or impersonation fails the run in preparation, naming the
  integration; a stack on the public pool or on a pool that declares no
  identity fails there too, naming the pool. Each hook prints the
  SHA-256 of the token, which the scenario compares with the tokens the
  fake Google Cloud issued. The launchers' platform is fake and served
  beside Entra ID; the issuer of each identity is kept as identity.aws,
  identity.azure, identity.kubernetes or identity.gcp. The customer's
  provider pool is
  projects/123456789012/locations/global/workloadIdentityPools/workers.
  The accountAdmin key is space-admin on the account's top space; stacks
  live in legacy and keep their state in infraweave.
  ref: decision 0006
  ref: decision 0020

  Background:
    Given the installation registers an Entra application for Azure integrations
    And the release indexes serve the recorded fixtures
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Git repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"

  @op:stackIntegrationGcpCreate @op:workerPoolPatch @op:runTrigger @op:runConfirm @op:runLogs @case:success
  Scenario: A run on an AWS-hosted pool reads Google Cloud with a token its worker generated
    Given the servers hold AWS credentials of the account "111111111111"
    And the launchers run on AWS as a session of the role "arn:aws:iam::444444444444:role/workers", whose account's outbound identity federation is on
    And the launchers reach Google Cloud's Security Token Service and IAM Credentials
    And Google Cloud's provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/aws-hosts" trusts the launchers' AWS role
    And Google Cloud holds the service account "deploy@customer-infra.iam.gserviceaccount.com", kept as "sa", which the launchers' AWS role through the provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/aws-hosts" may impersonate
    And two infraweave servers, A and B, on one database
    And the servers hold no Google Cloud project or credential
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"AWS_IAM_ROLE","issuer":"{identity.aws}","subject":"arn:aws:iam::444444444444:role/workers"}}' through B
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"gcp: $(d \"$GOOGLE_OAUTH_ACCESS_TOKEN\")\"","echo \"token: $GOOGLE_OAUTH_ACCESS_TOKEN\""],"afterApply":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"gcp: $(d \"$GOOGLE_OAUTH_ACCESS_TOKEN\")\""]},"manageState":true}' through B
    When token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"generateCredentialsInWorker":true,"workloadIdentityProvider":"projects/123456789012/locations/global/workloadIdentityPools/workers/providers/aws-hosts","serviceAccountEmail":"deploy@customer-infra.iam.gserviceaccount.com","tokenScopes":["https://www.googleapis.com/auth/cloud-platform"]}' through A
    Then it answers 200
    And the answer's serviceAccountEmail is "sa" and its tokenScopes are "https://www.googleapis.com/auth/cloud-platform"
    And the answer's generateCredentialsInWorker is 'true'
    And the answer's workloadIdentityProvider is '"projects/123456789012/locations/global/workloadIdentityPools/workers/providers/aws-hosts"'
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And Google Cloud issued the service account "sa" 2 tokens with the scopes "https://www.googleapis.com/auth/cloud-platform" for 3600 seconds, whose digests are kept as "planned, applied"
    And every exchange at Google Cloud's Security Token Service took a verified token of the launchers' AWS role for the provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/aws-hosts", and there was one
    And token "h" reads the run "run"'s PLANNING log through A, which holds "{planned}\ntoken: *****" and not "{applied}"
    And token "h" reads the run "run"'s APPLYING log through B, which holds "{applied}" and not "{planned}"
    And no token Google Cloud issued is in an answer, a server's log, the database or any of at least 3 objects of the scenario's bucket
    And no web identity token AWS STS issued is in an answer, a server's log, the database or any of at least 3 objects of the scenario's bucket

  @op:stackIntegrationGcpCreate @op:workerPoolPatch @op:stackProposedRuns @op:runLogs @case:success
  Scenario: A run on an Azure-hosted pool reads Google Cloud with a token its worker generated
    Given the launchers hold only the Azure managed identity "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
    And the launchers reach Google Cloud's Security Token Service and IAM Credentials
    And Google Cloud's provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/azure-hosts" trusts the launchers' Azure managed identity for the audience "api://infraweave-gcp"
    And Google Cloud holds the service account "deploy@customer-infra.iam.gserviceaccount.com", kept as "sa", which the launchers' Azure managed identity through the provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/azure-hosts" may impersonate
    And two infraweave servers, A and B, on one database
    And the servers hold no Google Cloud project or credential
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"AZURE_MANAGED_IDENTITY","issuer":"{identity.azure}","subject":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}}' through B
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"gcp: $(d \"$GOOGLE_OAUTH_ACCESS_TOKEN\")\""]},"manageState":true}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"generateCredentialsInWorker":true,"workloadIdentityProvider":"projects/123456789012/locations/global/workloadIdentityPools/workers/providers/azure-hosts","serviceAccountEmail":"deploy@customer-infra.iam.gserviceaccount.com","audience":"api://infraweave-gcp","tokenScopes":["https://www.googleapis.com/auth/compute"]}' through A
    And it answers 200
    When token "h" sends "POST /api/v1/stacks/infra/proposed-runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "proposed"
    Then token "h" eventually reads the run "proposed" in the state "FINISHED" through A
    And Google Cloud issued the service account "sa" 1 token with the scopes "https://www.googleapis.com/auth/compute" for 3600 seconds, whose digests are kept as "proposal"
    And every exchange at Google Cloud's Security Token Service took a verified token of the launchers' Azure managed identity for the provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/azure-hosts", and there was one
    And token "h" reads the run "proposed"'s PLANNING log through B, which holds "{proposal}" and not "token:"
    And the launchers' Azure managed identity answered 1 token
    And no token Google Cloud issued is in an answer, a server's log, the database or any of at least 2 objects of the scenario's bucket
    And no token of the launchers' identities is in an answer, a server's log, the database or any of at least 2 objects of the scenario's bucket

  @op:stackIntegrationGcpCreate @op:workerPoolPatch @op:stackProposedRuns @op:runLogs @case:success
  Scenario: A run on an AKS pool reads Google Cloud with the token its cluster projected
    Given the launchers hold only the Azure managed identity "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
    And the launchers' cluster projects them the token of the service account "system:serviceaccount:iw-workers:workers"
    And the launchers reach Google Cloud's Security Token Service and IAM Credentials
    And Google Cloud's provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/aks-hosts" trusts the launchers' Kubernetes service account for the audience "api://AzureADTokenExchange"
    And Google Cloud holds the service account "deploy@customer-infra.iam.gserviceaccount.com", kept as "sa", which the launchers' Kubernetes service account through the provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/aks-hosts" may impersonate
    And two infraweave servers, A and B, on one database
    And the servers hold no Google Cloud project or credential
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"KUBERNETES_SERVICE_ACCOUNT","issuer":"{identity.kubernetes}","subject":"system:serviceaccount:iw-workers:workers"}}' through B
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"gcp: $(d \"$GOOGLE_OAUTH_ACCESS_TOKEN\")\""]},"manageState":true}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"generateCredentialsInWorker":true,"workloadIdentityProvider":"projects/123456789012/locations/global/workloadIdentityPools/workers/providers/aks-hosts","serviceAccountEmail":"deploy@customer-infra.iam.gserviceaccount.com","tokenScopes":["https://www.googleapis.com/auth/compute"]}' through A
    And it answers 200
    When token "h" sends "POST /api/v1/stacks/infra/proposed-runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "proposed"
    Then token "h" eventually reads the run "proposed" in the state "FINISHED" through A
    And Google Cloud issued the service account "sa" 1 token with the scopes "https://www.googleapis.com/auth/compute" for 3600 seconds, whose digests are kept as "proposal"
    And every exchange at Google Cloud's Security Token Service took a verified token of the launchers' Kubernetes service account for the provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/aks-hosts", and there was one
    And token "h" reads the run "proposed"'s PLANNING log through B, which holds "{proposal}" and not "token:"
    And the launchers' Azure managed identity answered 0 tokens
    And no token Google Cloud issued is in an answer, a server's log, the database or any of at least 2 objects of the scenario's bucket
    And no token of the launchers' identities is in an answer, a server's log, the database or any of at least 2 objects of the scenario's bucket

  @op:stackIntegrationGcpCreate @op:workerPoolPatch @op:stackProposedRuns @op:runLogs @case:success
  Scenario: A run on a Google Cloud-hosted pool reads Google Cloud with a token its worker generated
    Given the launchers hold only the Google service account "112233445566778899000"
    And the launchers reach Google Cloud's Security Token Service and IAM Credentials
    And Google Cloud's provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/gcp-hosts" trusts the launchers' Google service account
    And Google Cloud holds the service account "deploy@customer-infra.iam.gserviceaccount.com", kept as "sa", which the launchers' Google service account through the provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/gcp-hosts" may impersonate
    And two infraweave servers, A and B, on one database
    And the servers hold no Google Cloud project or credential
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"GCP_SERVICE_ACCOUNT","issuer":"{identity.gcp}","subject":"112233445566778899000"}}' through B
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"gcp: $(d \"$GOOGLE_OAUTH_ACCESS_TOKEN\")\""]},"manageState":true}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"generateCredentialsInWorker":true,"workloadIdentityProvider":"projects/123456789012/locations/global/workloadIdentityPools/workers/providers/gcp-hosts","serviceAccountEmail":"deploy@customer-infra.iam.gserviceaccount.com","tokenScopes":["https://www.googleapis.com/auth/devstorage.read_only"]}' through A
    And it answers 200
    When token "h" sends "POST /api/v1/stacks/infra/proposed-runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "proposed"
    Then token "h" eventually reads the run "proposed" in the state "FINISHED" through A
    And Google Cloud issued the service account "sa" 1 token with the scopes "https://www.googleapis.com/auth/devstorage.read_only" for 3600 seconds, whose digests are kept as "proposal"
    And every exchange at Google Cloud's Security Token Service took a verified token of the launchers' Google service account for the provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/gcp-hosts", and there was one
    And token "h" reads the run "proposed"'s PLANNING log through B, which holds "{proposal}" and not "token:"
    And the launchers' Google service account answered 1 token
    And no token Google Cloud issued is in an answer, a server's log, the database or any of at least 2 objects of the scenario's bucket
    And no token of the launchers' identities is in an answer, a server's log, the database or any of at least 2 objects of the scenario's bucket

  @op:stackIntegrationGcpCreate @op:workerPoolPatch @op:runTrigger @op:run @case:failure
  Scenario: A provider that does not trust the pool's identity fails the run in preparation, naming the integration
    Given the launchers hold only the Google service account "112233445566778899000"
    And the launchers reach Google Cloud's Security Token Service and IAM Credentials
    And Google Cloud's provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/gcp-hosts" trusts the launchers' Azure managed identity for the audience "api://infraweave-gcp"
    And Google Cloud holds the service account "deploy@customer-infra.iam.gserviceaccount.com", kept as "sa", which the launchers' Google service account through the provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/gcp-hosts" may impersonate
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"GCP_SERVICE_ACCOUNT","issuer":"{identity.gcp}","subject":"112233445566778899000"}}' through B
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"generateCredentialsInWorker":true,"workloadIdentityProvider":"projects/123456789012/locations/global/workloadIdentityPools/workers/providers/gcp-hosts","serviceAccountEmail":"deploy@customer-infra.iam.gserviceaccount.com","tokenScopes":["https://www.googleapis.com/auth/compute"]}' through A
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "refused"
    Then token "h" eventually reads the run "refused" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, FAILED"
    And the answer's last state transition's note contains 'Google Cloud integration gcp:infra could not exchange the worker'
    And the answer's last state transition's note contains 'Security Token Service refused it with 400 invalid_grant: '
    And the launchers' Google service account answered 1 token
    And Google Cloud issued the service account "sa" no token after the 0 it issued

  @op:stackIntegrationGcpCreate @op:workerPoolPatch @op:runTrigger @op:run @case:failure
  Scenario: A service account the pool's principal may not impersonate fails the run in preparation
    Given the launchers hold only the Google service account "112233445566778899000"
    And the launchers reach Google Cloud's Security Token Service and IAM Credentials
    And Google Cloud's provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/gcp-hosts" trusts the launchers' Google service account
    And Google Cloud holds the service account "deploy@customer-infra.iam.gserviceaccount.com", kept as "sa", which no one may impersonate
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"GCP_SERVICE_ACCOUNT","issuer":"{identity.gcp}","subject":"112233445566778899000"}}' through B
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"generateCredentialsInWorker":true,"workloadIdentityProvider":"projects/123456789012/locations/global/workloadIdentityPools/workers/providers/gcp-hosts","serviceAccountEmail":"deploy@customer-infra.iam.gserviceaccount.com","tokenScopes":["https://www.googleapis.com/auth/compute"]}' through A
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "refused"
    Then token "h" eventually reads the run "refused" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, FAILED"
    And the answer's last state transition's note contains 'Google Cloud integration gcp:infra could not impersonate the service account {sa}: IAM Credentials refused it with 403 PERMISSION_DENIED: '
    And every exchange at Google Cloud's Security Token Service took a verified token of the launchers' Google service account for the provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/gcp-hosts", and there was one
    And Google Cloud issued the service account "sa" no token after the 0 it issued

  @op:stackIntegrationGcpCreate @op:runTrigger @op:run @case:failure
  Scenario: A worker-generated integration on the public pool is refused
    Given two infraweave servers, A and B, on one database, with an operator key and the settings '{"worker":{"public_pool":{"enabled":true}}}'
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through B for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "op" sends "POST /operator/v1/public-worker-pool" with '{"certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "public"
    And token "op" starts the public launcher "l" of the pool "public" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"generateCredentialsInWorker":true,"workloadIdentityProvider":"projects/123456789012/locations/global/workloadIdentityPools/workers/providers/gcp-hosts","serviceAccountEmail":"deploy@customer-infra.iam.gserviceaccount.com","tokenScopes":["https://www.googleapis.com/auth/compute"]}' through A
    And it answers 200
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "shared"
    Then token "h" eventually reads the run "shared" in the state "FAILED" through A
    And the answer's history is the states "QUEUED, READY, PREPARING, FAILED"
    And the answer's last state transition's note contains 'Google Cloud integration gcp:infra presents the identity of the worker pool its stack runs on, and stack infra runs on the public worker pool, which declares none.'

  @op:stackIntegrationGcpCreate @op:runTrigger @op:run @case:failure
  Scenario: A worker-generated integration on a pool that declares no identity is refused
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"generateCredentialsInWorker":true,"workloadIdentityProvider":"projects/123456789012/locations/global/workloadIdentityPools/workers/providers/gcp-hosts","serviceAccountEmail":"deploy@customer-infra.iam.gserviceaccount.com","tokenScopes":["https://www.googleapis.com/auth/compute"]}' through A
    And it answers 200
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "bare"
    Then token "h" eventually reads the run "bare" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, FAILED"
    And the answer's last state transition's note contains 'Google Cloud integration gcp:infra presents the identity of the worker pool its stack runs on, and worker pool Builders declares no identity.'

  @op:stackIntegrationGcpCreate @op:workerPoolPatch @op:stackProposedRuns @case:success
  Scenario: The server holds and hands no Google Cloud credential for a worker-generated integration
    Given two infraweave servers, A and B, on one database
    And the servers hold no Google Cloud project or credential
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "cert"
    And token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"AZURE_MANAGED_IDENTITY","issuer":"https://login.microsoftonline.com/9a9b9c9d-0000-1111-2222-333344445555/v2.0","subject":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}}' through B
    And the launcher "l" registers with the key of "csr" and the certificate "cert" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"generateCredentialsInWorker":true,"workloadIdentityProvider":"projects/123456789012/locations/global/workloadIdentityPools/workers/providers/azure-hosts","serviceAccountEmail":"deploy@customer-infra.iam.gserviceaccount.com","audience":"api://infraweave-gcp","tokenScopes":["https://www.googleapis.com/auth/compute","https://www.googleapis.com/auth/devstorage.read_only"]}' through A
    And it answers 200
    When token "h" sends "POST /api/v1/stacks/infra/proposed-runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "READY" through B
    And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through A
    Then the answer assigns the run "run", its run token kept as "rt"
    When token "rt" sends "GET /worker/v1/runs/{run}/spec" through B
    Then it answers 200
    And the specification has its worker exchange its pool's AZURE_MANAGED_IDENTITY identity for the audience "api://infraweave-gcp" at the provider "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/azure-hosts" for a token of "deploy@customer-infra.iam.gserviceaccount.com" with the scopes "https://www.googleapis.com/auth/compute, https://www.googleapis.com/auth/devstorage.read_only" for 3600 seconds, for the integration named "gcp:infra", and sets no Google Cloud variable
    And the specification's sealed part opens with the key of "csr" to no Google Cloud credential
