@postgres
Feature: Servers hosted on Google Cloud sign in to AWS and Entra ID as their service account
  With cloud.aws.identity gcp the servers hold no AWS key: they assume
  their own AWS role, cloud.aws.role_arn, with their Google Cloud service
  account's ID token for sts.amazonaws.com, and assume each integration's
  role from that session. With cloud.azure.identity gcp they sign in as
  the operator's Entra application with the account's ID token for
  api://AzureADTokenExchange, which a federated identity credential on
  the application trusts. A role or application that trusts another
  service account or another audience refuses the servers, and the
  answer names the integration and the cloud's code, never a token. The
  servers run as the service account 100000000000000000001 on a fake
  Google Cloud whose metadata server issues its tokens; AWS STS and
  Entra ID take that server's issuer as Google's, and the servers' own
  role is in the account 111111111111. With cloud.gcp.project they create
  each stack's Google Cloud service account and mint its tokens as their
  own service account, whose access token the metadata server issues.
  The accountAdmin key is space-admin on
  the account's top space; stacks live in legacy.
  ref: decision 0020

  Background:
    Given the servers run on Google Cloud as the service account "100000000000000000001"
    And the servers' AWS identity is the role "arn:aws:iam::111111111111:role/infraweave", which their service account assumes
    And the installation registers an Entra application for Azure integrations, which the servers sign in to as their service account
    And the installation creates stacks' Google Cloud service accounts in the project "infraweave-acceptance" as the servers' service account
    And the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A

  @op:installationAwsAccountId @op:awsIntegrationCreate @op:awsIntegrationAttach @op:azureIntegrationCreate @case:success
  Scenario: The servers attach an AWS integration and create an Azure integration's application with no secret of their own
    Given the installation's AWS role and Entra application trust the service account "100000000000000000001" for the audiences "sts.amazonaws.com" and "api://AzureADTokenExchange"
    When token "h" sends "GET /api/v1/installation-aws-account-id" through A
    Then the answer is '"111111111111"'
    When token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Prod","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/deploy","generateCredentialsInWorker":false,"labels":[]}' through B
    Then it answers 201
    And the answer's id names "prod"
    And the AWS role "arn:aws:iam::222222222222:role/deploy" trusts the installation with the external ID "acme@{prod}@infra@*"
    When token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{prod}" with '{"read":true,"write":true}' through A
    Then it answers 200
    And AWS STS was asked to assume the role "arn:aws:iam::222222222222:role/deploy" with the external ID "acme@{prod}@infra@write"
    And every AWS STS call the servers signed was signed by a session their service account opened
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through B
    Then it answers 201
    And the answer's id names "deploy"
    And Microsoft Graph holds the Entra application of the Azure integration "deploy" of the account "acme"
    And Entra ID signed the installation in as its service account alone
    And no AWS or Azure secret is in the servers' configuration or environment
    And no token of the servers' service account is in an answer, a server's log or the database

  @op:awsIntegrationCreate @op:awsIntegrationAttach @op:azureIntegrationCreate @case:failure
  Scenario: A role and an application that trust another service account or another audience refuse the servers, naming the integration
    Given the installation's AWS role and Entra application trust the service account "100000000000000000002" for the audiences "sts.amazonaws.com" and "api://AzureADTokenExchange"
    And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Prod","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/deploy","generateCredentialsInWorker":false,"labels":[]}' through A
    And the answer's id names "prod"
    And the AWS role "arn:aws:iam::222222222222:role/deploy" trusts the installation with the external ID "acme@{prod}@infra@*"
    When token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{prod}" with '{"read":true,"write":false}' through B
    Then it answers a 502 problem "upstream-error"
    And the problem's detail names "AWS integration Prod: AWS STS refused the installation's own identity: AccessDenied: "
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through A
    Then it answers a 503 problem "service-unavailable"
    And the problem's detail names "Azure integration Deploy: Entra ID refused the installation's own sign-in: AADSTS700213: "
    And Microsoft Graph holds 0 Entra applications
    Given the installation's AWS role and Entra application trust the service account "100000000000000000001" for the audiences "https://infraweave.example.com" and "api://infraweave"
    When token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{prod}" with '{"read":true,"write":false}' through A
    Then it answers a 502 problem "upstream-error"
    And the problem's detail names "AWS integration Prod: AWS STS refused the installation's own identity: AccessDenied: "
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through B
    Then it answers a 503 problem "service-unavailable"
    And the problem's detail names "Azure integration Deploy: Entra ID refused the installation's own sign-in: AADSTS700212: "
    And Microsoft Graph holds 0 Entra applications
    And no token of the servers' service account is in an answer, a server's log or the database

  @run-credentials @objectstore @vcs @docker @tofu @op:stackIntegrationGcpCreate @op:runTrigger @op:runLogs @case:success
  Scenario: A server hosted on Google Cloud mints a stack's Google Cloud token as its own identity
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
    And no token Google Cloud issued is in an answer, a server's log, the database or any of at least 2 objects of the scenario's bucket
    And no token of the servers' service account is in an answer, a server's log or the database
