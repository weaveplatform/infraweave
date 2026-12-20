@postgres
Feature: An organization's stacks and cloud integrations on the operator API
  The operator API lists an organization's accounts, oldest first and a
  page at a time, each with every stack and every AWS, Azure and
  Google Cloud integration it holds in any space, and deletes each through the
  deletion the API's account routes make: an Azure integration with its
  Entra application, a stack's Google Cloud integration with its service
  account, and a stack without destroying what it manages. A cloud that
  fails to delete a principal keeps the integration for a retry, and a
  stack protected from deletion stays. Only an operator token reaches
  these routes; an organization key's token and a break-glass session
  answer 401. The organization acme holds the accounts acme and acme-dev;
  a fake Entra ID and Graph serve the operator's tenant, and a fake
  Google Cloud the installation's project.
  ref: decisions 0006 and 0021

  Background:
    Given the installation registers an Entra application for Azure integrations
    And the servers run on Google Cloud as the service account "100000000000000000001"
    And the installation creates stacks' Google Cloud service accounts in the project "infraweave-acceptance" as the servers' service account
    And two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through A for token "h"
    And the otherAccount key is exchanged through B for token "d"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    And it answers 201
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":["https://www.googleapis.com/auth/compute"]}' through B
    And the answer's serviceAccountEmail is the service account Google Cloud created for the stack "infra" of the account "acme", kept as "sa"
    And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Deploy","roleArn":"arn:aws:iam::123456789012:role/deploy","generateCredentialsInWorker":true,"labels":[]}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Prod","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through B
    And it answers 201
    And token "d" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Web","repository":"web","branch":"main","space":"legacy"},"manageState":false}' through B
    And it answers 201
    And token "d" sends "POST /api/v1/azure-integrations" with '{"name":"Staging","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through A
    And it answers 201

  @op:organizationContents @op:organizationIntegrationDelete @op:organizationStackDelete @op:organizationDelete @case:success
  Scenario: The operator lists and deletes every stack and cloud integration of an organization, then the organization
    When the contents of "acme" listed one account a page through A with token "op" are "acme: stack Infra, aws Deploy, azure Prod, gcp {sa}; acme-dev: stack Web, azure Staging"
    Then Microsoft Graph holds 2 Entra applications
    And Google Cloud holds 1 service account
    When token "op" deletes the listed integrations through B, each answering 204 and then a 404 problem "not-found"
    Then Microsoft Graph holds 0 Entra applications
    And Google Cloud holds 0 service accounts
    And the contents of "acme" listed one account a page through B with token "op" are "acme: stack Infra; acme-dev: stack Web"
    When token "op" deletes the listed stacks through A, each answering 204 and then a 404 problem "not-found"
    Then the contents of "acme" listed one account a page through B with token "op" are "acme: ; acme-dev: "
    When token "op" deletes the organization "acme" through B
    Then "GET /operator/v1/organizations/acme/contents" through A with token "op" answers a 404 problem "not-found"

  @op:organizationContents @op:organizationIntegrationDelete @op:organizationStackDelete @case:failure
  Scenario: A principal a cloud fails to delete keeps its integration, and a protected stack stays
    Given Microsoft Graph is unavailable
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Guarded","repository":"infra","branch":"main","space":"legacy","protectFromDeletion":true},"manageState":false}' through A
    And it answers 201
    When the contents of "acme" listed one account a page through B with token "op" are "acme: stack Guarded, stack Infra, aws Deploy, azure Prod, gcp {sa}; acme-dev: stack Web, azure Staging"
    And token "op" sends "DELETE /operator/v1/organizations/acme/integrations/azure/{azure:Prod}" through A
    Then it answers a 503 problem "service-unavailable"
    And Microsoft Graph holds 2 Entra applications
    When token "op" sends "DELETE /operator/v1/organizations/acme/stacks/{stack:Guarded}" through B
    Then it answers a 409 problem "invalid-state"
    When token "op" sends "DELETE /operator/v1/organizations/acme/integrations/aws/{azure:Prod}" through A
    Then it answers a 404 problem "not-found"
    When token "op" sends "DELETE /operator/v1/organizations/globex/stacks/{stack:Infra}" through B
    Then it answers a 404 problem "not-found"
    When token "op" sends "GET /operator/v1/organizations/acme/contents?cursor=nope" through A
    Then it answers a 400 problem "invalid-cursor"
    Given Microsoft Graph is available again
    When token "op" sends "DELETE /operator/v1/organizations/acme/integrations/azure/{azure:Prod}" through B
    Then it answers 204
    And Microsoft Graph holds 1 Entra application
    And the contents of "acme" listed one account a page through A with token "op" are "acme: stack Guarded, stack Infra, aws Deploy, gcp {sa}; acme-dev: stack Web, azure Staging"

  @op:organizationContents @op:organizationIntegrationDelete @op:organizationStackDelete @case:denial
  Scenario: An organization key's token and a break-glass session reach none of the routes
    Given the password "correct horse" hashed by infraweave auth hash-password
    And token "op" creates the organization "initech" with the account "main" and the break-glass login "admin" through A
    And the browser signs in to "initech" as "admin" with the password "correct horse" through A
    And the browser creates the organization key "ci" through A
    And the organization key "ci" exchanges through B for token "org"
    When the contents of "acme" listed one account a page through A with token "op" are "acme: stack Infra, aws Deploy, azure Prod, gcp {sa}; acme-dev: stack Web, azure Staging"
    Then "GET /operator/v1/organizations/initech/contents" through A with token "org" answers a 401 problem "unauthenticated"
    And "DELETE /operator/v1/organizations/acme/stacks/{stack:Infra}" through B with token "org" answers a 401 problem "unauthenticated"
    And "DELETE /operator/v1/organizations/acme/integrations/azure/{azure:Prod}" through A with token "org" answers a 401 problem "unauthenticated"
    And "GET /operator/v1/organizations/acme/contents" through B with token "h" answers a 401 problem "unauthenticated"
    When the browser sends "GET /operator/v1/organizations/initech/contents" through A
    Then it answers a 401 problem "unauthenticated"
    When the browser sends "DELETE /operator/v1/organizations/initech/stacks/{stack:Infra}" through B
    Then it answers a 401 problem "unauthenticated"
    When the browser sends "DELETE /operator/v1/organizations/acme/integrations/aws/{aws:Deploy}" through A
    Then it answers a 401 problem "unauthenticated"
    And Microsoft Graph holds 2 Entra applications
    And Google Cloud holds 1 service account
    And the contents of "acme" listed one account a page through B with token "op" are "acme: stack Infra, aws Deploy, azure Prod, gcp {sa}; acme-dev: stack Web, azure Staging"
