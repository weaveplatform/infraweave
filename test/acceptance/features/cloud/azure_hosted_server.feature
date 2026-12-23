@postgres
Feature: Servers hosted on Azure assume AWS roles as their managed identity
  With cloud.aws.identity azure the servers hold no AWS key: they assume
  their own AWS role, cloud.aws.role_arn, with their managed identity's
  token for the Entra application cloud.aws.audience names, whose v2.0
  issuer an IAM OIDC provider of the role's account trusts with that
  application as its client ID, and assume each integration's role from
  that session. A role that trusts another identity or another
  application refuses the servers, and the answer names the integration
  and the cloud's code, never a token. The servers run as the managed
  identity 5b5b5b5b-0000-4000-8000-000000000001 on a fake Azure whose
  managed identity endpoint issues its tokens under its tenant's v2.0
  issuer, and their own role is in the account 111111111111. With
  cloud.gcp.identity azure they exchange their managed identity's token
  for the same application at Google's Security Token Service,
  impersonate the installation's own service account and mint each
  stack's Google Cloud token as that account. With cloud.azure.identity
  azure they sign in to Entra ID as the installation's operator
  application with their managed identity's token for
  api://AzureADTokenExchange, which a federated identity credential on the
  application trusts by the tenant's v2.0 issuer and the identity's object
  ID, so the operator application, not the managed identity, owns every
  integration application they create. The accountAdmin
  key is space-admin on the account's top space; stacks live in legacy.
  ref: decision 0020

  Background:
    Given the servers run on Azure as the managed identity "5b5b5b5b-0000-4000-8000-000000000001"
    And the servers' AWS identity is the role "arn:aws:iam::111111111111:role/infraweave", which their managed identity assumes for the Entra application "6c6c6c6c-0000-4000-8000-000000000001"
    And the installation creates stacks' Google Cloud service accounts in the project "infraweave-acceptance" as the service account "infraweave@infraweave-acceptance.iam.gserviceaccount.com", which the servers' managed identity's tokens for the Entra application "6c6c6c6c-0000-4000-8000-000000000001" impersonate through the provider "projects/123456789012/locations/global/workloadIdentityPools/infraweave/providers/azure"
    And the installation registers an Entra application for Azure integrations, which the servers sign in to with their managed identity's tokens
    And the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Prod","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/deploy","generateCredentialsInWorker":false,"labels":[]}' through B
    And the answer's id names "prod"
    And the AWS role "arn:aws:iam::222222222222:role/deploy" trusts the installation with the external ID "acme@{prod}@infra@*"

  @op:installationAwsAccountId @op:awsIntegrationAttach @case:success
  Scenario: The servers attach an AWS integration with no AWS key of their own
    Given the installation's AWS role trusts the managed identity "5b5b5b5b-0000-4000-8000-000000000001" for the Entra application "6c6c6c6c-0000-4000-8000-000000000001"
    When token "h" sends "GET /api/v1/installation-aws-account-id" through A
    Then the answer is '"111111111111"'
    When token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{prod}" with '{"read":true,"write":true}' through A
    Then it answers 200
    And AWS STS was asked to assume the role "arn:aws:iam::222222222222:role/deploy" with the external ID "acme@{prod}@infra@write"
    And every AWS STS call the servers signed was signed by a session their managed identity opened
    And no AWS or Azure secret is in the servers' configuration or environment
    And no token of the servers' managed identity is in an answer, a server's log or the database

  @op:awsIntegrationAttach @case:failure
  Scenario: A role that trusts another managed identity or another application refuses the servers, naming the integration
    Given the installation's AWS role trusts the managed identity "5b5b5b5b-0000-4000-8000-000000000002" for the Entra application "6c6c6c6c-0000-4000-8000-000000000001"
    When token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{prod}" with '{"read":true,"write":false}' through B
    Then it answers a 502 problem "upstream-error"
    And the problem's detail names "AWS integration Prod: AWS STS refused the installation's own identity: AccessDenied: "
    Given the installation's AWS role trusts the managed identity "5b5b5b5b-0000-4000-8000-000000000001" for the Entra application "6c6c6c6c-0000-4000-8000-000000000002"
    When token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{prod}" with '{"read":true,"write":false}' through A
    Then it answers a 502 problem "upstream-error"
    And the problem's detail names "AWS integration Prod: AWS STS refused the installation's own identity: AccessDenied: "
    And no token of the servers' managed identity is in an answer, a server's log or the database

  @op:azureIntegrationCreate @case:success
  Scenario: The servers create an Azure integration's application as the operator application with their managed identity's token
    Given the installation's Entra application trusts the subject "5b5b5b5b-0000-4000-8000-000000000001" of the issuer "{identity.servers}" for the audience "api://AzureADTokenExchange"
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through B
    Then it answers 201
    And the answer's id names "deploy"
    And Microsoft Graph holds the Entra application of the Azure integration "deploy" of the account "acme"
    And Entra ID signed the installation in as the subject "5b5b5b5b-0000-4000-8000-000000000001" alone
    And no AWS or Azure secret is in the servers' configuration or environment
    And no token of the servers' managed identity is in an answer, a server's log or the database

  @run-credentials @objectstore @vcs @docker @tofu @op:stackIntegrationGcpCreate @op:runTrigger @op:runLogs @case:success
  Scenario: A server hosted on Azure mints a stack's Google Cloud token as its own identity
    Given token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Git repository "web" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "web" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Web","repository":"web","branch":"main","provider":"GIT","repositoryURL":"{web.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"gcp: $(d \"$GOOGLE_OAUTH_ACCESS_TOKEN\")\""]},"manageState":true}' through B
    When token "h" sends "PUT /api/v1/stacks/web/gcp-service-account" with '{"tokenScopes":["https://www.googleapis.com/auth/cloud-platform"]}' through A
    Then it answers 200
    And the answer's serviceAccountEmail is the service account Google Cloud created for the stack "web" of the account "acme", kept as "sa"
    When token "h" sends "POST /api/v1/stacks/web/proposed-runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "proposed"
    Then token "h" eventually reads the run "proposed" in the state "FINISHED" through A
    And Google Cloud issued the service account "sa" 1 token with the scopes "https://www.googleapis.com/auth/cloud-platform" for 3600 seconds, whose digests are kept as "minted"
    And token "h" reads the run "proposed"'s PLANNING log through B, which holds "{minted}" and not "gcp: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
    And Google Cloud's Security Token Service exchanged a verified token of the subject "5b5b5b5b-0000-4000-8000-000000000001" for the installation's service account "infraweave@infraweave-acceptance.iam.gserviceaccount.com"
    And no token Google Cloud issued is in an answer, a server's log, the database or any of at least 2 objects of the scenario's bucket
    And no token of the servers' managed identity is in an answer, a server's log or the database
