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
  issuer is kept as aws.issuer. The accountAdmin key is space-admin on the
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
    And the problem's detail names "Azure integration Deploy: Entra ID refused the installation's own sign-in: AADSTS700213."
    Given the installation's Entra application trusts the subject "arn:aws:iam::111111111111:role/infraweave" of the issuer "{aws.issuer}" for the audience "api://infraweave"
    When token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Deploy","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through B
    Then it answers a 503 problem "service-unavailable"
    And the problem's detail names "Azure integration Deploy: Entra ID refused the installation's own sign-in: AADSTS700212."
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
    And the problem's detail names "Azure integration Deploy: Entra ID refused the installation's own sign-in: AADSTS700213."
    And Microsoft Graph holds 0 Entra applications
