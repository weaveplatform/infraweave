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
  issuer, and their own role is in the account 111111111111. The accountAdmin
  key is space-admin on the account's top space; stacks live in legacy.
  ref: decision 0020

  Background:
    Given the servers run on Azure as the managed identity "5b5b5b5b-0000-4000-8000-000000000001"
    And the servers' AWS identity is the role "arn:aws:iam::111111111111:role/infraweave", which their managed identity assumes for the Entra application "6c6c6c6c-0000-4000-8000-000000000001"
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
    And the problem's detail names "AWS integration Prod: AWS STS refused the installation's own identity: AccessDenied."
    Given the installation's AWS role trusts the managed identity "5b5b5b5b-0000-4000-8000-000000000001" for the Entra application "6c6c6c6c-0000-4000-8000-000000000002"
    When token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{prod}" with '{"read":true,"write":false}' through A
    Then it answers a 502 problem "upstream-error"
    And the problem's detail names "AWS integration Prod: AWS STS refused the installation's own identity: AccessDenied."
    And no token of the servers' managed identity is in an answer, a server's log or the database
