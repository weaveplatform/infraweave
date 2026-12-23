@postgres
Feature: Servers hosted on AWS sign in to Entra ID with no client secret
  Servers on AWS hold only their host's role session. With
  cloud.azure.identity aws they sign in as the operator's Entra
  application with a web identity token of that role for
  api://AzureADTokenExchange, which STS's outbound identity federation
  issues through sts:GetWebIdentityToken under the account's issuer and
  whose subject is the role's ARN; with cloud.azure.identity platform
  they sign in with an assertion of the installation's own federation
  issuer, whose subject is infraweave.server, which no run's subject can
  be. Either way a federated identity credential on the application
  trusts the issuer and subject, and an application that trusts another
  subject or another audience refuses the servers, naming the
  integration and Entra's code, never a token. The servers hold a
  session of the role arn:aws:iam::111111111111:role/infraweave from a
  fake container credentials endpoint, and the account's outbound
  issuer is kept as aws.issuer. With cloud.gcp.identity aws they exchange
  the same role's web identity token, for the audience of their workload
  identity pool provider, at Google's Security Token Service, impersonate
  the installation's own service account and mint each stack's
  Google Cloud token as that account. The accountAdmin key is space-admin on the
  account's top space.
  ref: decision 0006
  ref: decision 0020

  @op:azureIntegrationCreate @case:success
  Scenario: The servers create an Azure integration's application with their AWS role's web identity token
    Given the servers run on AWS as a session of the role "arn:aws:iam::111111111111:role/infraweave", whose account's outbound identity federation is on
    And the installation registers an Entra application for Azure integrations, which the servers sign in to with their AWS role's web identity tokens
    And the installation's Entra application trusts the subject "arn:aws:iam::111111111111:role/infraweave" of the issuer "{aws.issuer}" for the audience "api://AzureADTokenExchange"
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through B
    Then it answers 201
    And the answer's id names "deploy"
    And Microsoft Graph holds the Entra application of the Azure integration "deploy" of the account "acme"
    And Entra ID signed the installation in as the subject "arn:aws:iam::111111111111:role/infraweave" alone
    And no AWS or Azure secret is in the servers' configuration or environment
    And no web identity token AWS STS issued is in an answer, a server's log or the database

  @op:azureIntegrationCreate @case:failure
  Scenario: An application that trusts another role or another audience refuses the servers' web identity token, naming the integration
    Given the servers run on AWS as a session of the role "arn:aws:iam::111111111111:role/infraweave", whose account's outbound identity federation is on
    And the installation registers an Entra application for Azure integrations, which the servers sign in to with their AWS role's web identity tokens
    And the installation's Entra application trusts the subject "arn:aws:iam::111111111111:role/other" of the issuer "{aws.issuer}" for the audience "api://AzureADTokenExchange"
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through A
    Then it answers a 503 problem "service-unavailable"
    And the problem's detail names "Azure integration Deploy: Entra ID refused the installation's own sign-in: AADSTS700213: "
    Given the installation's Entra application trusts the subject "arn:aws:iam::111111111111:role/infraweave" of the issuer "{aws.issuer}" for the audience "api://infraweave"
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through B
    Then it answers a 503 problem "service-unavailable"
    And the problem's detail names "Azure integration Deploy: Entra ID refused the installation's own sign-in: AADSTS700212: "
    And Microsoft Graph holds 0 Entra applications
    And no web identity token AWS STS issued is in an answer, a server's log or the database

  @op:azureIntegrationCreate @case:success
  Scenario: The servers create an Azure integration's application with an assertion of their own federation issuer
    Given the servers run on AWS as a session of the role "arn:aws:iam::111111111111:role/infraweave", whose account's outbound identity federation is on
    And the installation registers an Entra application for Azure integrations, which the servers sign in to with assertions of their own federation issuer
    And the installation's Entra application trusts the subject "infraweave.server" of the issuer "http://infraweave.test" for the audience "api://AzureADTokenExchange"
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through B
    Then it answers 201
    And the answer's id names "deploy"
    And Microsoft Graph holds the Entra application of the Azure integration "deploy" of the account "acme"
    And Entra ID signed the installation in as the subject "infraweave.server" alone
    And no AWS or Azure secret is in the servers' configuration or environment

  @op:azureIntegrationCreate @case:failure
  Scenario: An application that trusts a run's subject refuses the servers' own assertion, naming the integration
    Given the servers run on AWS as a session of the role "arn:aws:iam::111111111111:role/infraweave", whose account's outbound identity federation is on
    And the installation registers an Entra application for Azure integrations, which the servers sign in to with assertions of their own federation issuer
    And the installation's Entra application trusts the subject "space:legacy:stack:infra:run_type:TRACKED:scope:write" of the issuer "http://infraweave.test" for the audience "api://AzureADTokenExchange"
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through A
    Then it answers a 503 problem "service-unavailable"
    And the problem's detail names "Azure integration Deploy: Entra ID refused the installation's own sign-in: AADSTS700213: "
    And Microsoft Graph holds 0 Entra applications

  @run-credentials @objectstore @vcs @docker @tofu @op:stackIntegrationGcpCreate @op:runTrigger @op:runLogs @case:success
  Scenario: A server hosted on AWS mints a stack's Google Cloud token as its own identity
    Given the servers run on AWS as a session of the role "arn:aws:iam::111111111111:role/infraweave", whose account's outbound identity federation is on
    And the installation creates stacks' Google Cloud service accounts in the project "infraweave-acceptance" as the service account "infraweave@infraweave-acceptance.iam.gserviceaccount.com", which the servers' AWS role's web identity tokens impersonate through the provider "projects/123456789012/locations/global/workloadIdentityPools/infraweave/providers/aws"
    And the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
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
    And Google Cloud's Security Token Service exchanged a verified token of the subject "arn:aws:iam::111111111111:role/infraweave" for the installation's service account "infraweave@infraweave-acceptance.iam.gserviceaccount.com"
    And no token Google Cloud issued is in an answer, a server's log, the database or any of at least 2 objects of the scenario's bucket
