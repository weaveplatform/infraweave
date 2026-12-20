@postgres
Feature: Removing an installation with infraweave uninstall
  infraweave uninstall signs in to the operator API with an operator key
  and lists, organization by organization, every stack and every AWS,
  Azure and Google Cloud integration the installation holds, then the
  organization, deleting nothing. With --delete it deletes them through
  the API's own deletions: the stacks, each with its Google Cloud
  integration and that integration's service account, then the Azure
  integrations, each with its Entra application, then the AWS ones, each
  read back as a 404, then the organization, read back as a 404. Once
  every organization is gone it deletes the Entra applications the
  operator application still owns and the iw- service accounts still in
  the integration project, which only a call that failed half-way
  leaves. A Microsoft Graph refusal keeps that Azure integration and its
  organization, names them and exits non-zero, and a later run finishes.
  A second installation on a database of its own, with its own operator
  application and integration project in the same Entra ID and
  Google Cloud, keeps everything it created.
  ref: decision 0020

  Background:
    Given the installation registers an Entra application for Azure integrations
    And the servers run on Google Cloud as the service account "100000000000000000001"
    And the installation creates stacks' Google Cloud service accounts in the project "infraweave-acceptance" as the servers' service account
    And two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through A for token "h"
    And the otherAccount key is exchanged through B for token "d"
    And the otherOrg key is exchanged through A for token "g"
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
    And token "g" sends "POST /api/v1/aws-integrations" with '{"name":"Ops","roleArn":"arn:aws:iam::123456789012:role/ops","generateCredentialsInWorker":true,"labels":[]}' through A
    And it answers 201
    And the contents of "acme" listed one account a page through A with token "op" are "acme: stack Infra, aws Deploy, azure Prod, gcp {sa}; acme-dev: stack Web, azure Staging"
    And the contents of "globex" listed one account a page through B with token "op" are "globex: aws Ops"
    And a second installation, on a database of its own, signs in to Entra ID as the operator application "5a5b5c5d-6666-7777-8888-99990000aaaa" and creates stacks' Google Cloud service accounts in the project "second-installation", and its account "acme" holds the stack "Infra" with a Google Cloud integration and the Azure integration "Second"
    And the installation's operator application owns 2 Entra applications
    And the installation's integration project holds 1 iw- service account
    And the second installation's operator application owns 1 Entra application
    And the second installation's integration project holds 1 iw- service account

  @case:success
  Scenario: Without --delete the uninstall lists exactly what the installation holds and deletes nothing
    When the operator runs infraweave uninstall through A
    Then the uninstall exits 0 and prints exactly:
      """
      acme stack {stack:Infra} Infra
      acme stack {stack:Web} Web
      acme azure {azure:Prod} Prod
      acme azure {azure:Staging} Staging
      acme gcp {stack:Infra} {sa}
      acme aws {aws:Deploy} Deploy
      acme organization {organization:acme}
      globex aws {aws:Ops} Ops
      globex organization {organization:globex}
      """
    And the installation's operator application owns 2 Entra applications
    And the installation's integration project holds 1 iw- service account
    And the contents of "acme" listed one account a page through B with token "op" are "acme: stack Infra, aws Deploy, azure Prod, gcp {sa}; acme-dev: stack Web, azure Staging"

  @case:success
  Scenario: With --delete the uninstall deletes everything through the API, reads each deletion back, and leaves the second installation alone
    When the operator runs infraweave uninstall --delete through B
    Then the uninstall exits 0 and prints exactly:
      """
      deleted acme stack {stack:Infra} Infra
      deleted acme stack {stack:Web} Web
      deleted acme azure {azure:Prod} Prod
      deleted acme azure {azure:Staging} Staging
      deleted acme gcp {stack:Infra} {sa}
      deleted acme aws {aws:Deploy} Deploy
      deleted acme organization {organization:acme}
      deleted globex aws {aws:Ops} Ops
      deleted globex organization {organization:globex}
      No AWS principal was created: the installation assumes roles its customers create.
      Entra ID keeps a deleted application restorable for 30 days.
      Each customer tenant keeps its service principal of an integration application until that tenant's administrator removes it.
      """
    And the operator API through A with token "op" lists no organization
    And "GET /operator/v1/organizations/acme/contents" through A with token "op" answers a 404 problem "not-found"
    And the installation's operator application owns 0 Entra applications
    And the installation's integration project holds 0 iw- service accounts
    And the second installation's operator application owns 1 Entra application
    And the second installation's integration project holds 1 iw- service account

  @case:failure
  Scenario: A Microsoft Graph refusal keeps its Azure integration and its organization, and a second run finishes
    Given Microsoft Graph is unavailable
    When the operator runs infraweave uninstall --delete through A
    Then the uninstall exits 1 and prints, among its lines:
      """
      deleted acme stack {stack:Infra} Infra
      deleted acme stack {stack:Web} Web
      kept acme azure {azure:Prod} Prod: the deletion answered 503 service-unavailable:
      kept acme organization {organization:acme}: it still holds azure {azure:Prod}
      deleted globex organization {organization:globex}
      """
    And the installation's operator application owns 2 Entra applications
    And the installation's integration project holds 0 iw- service accounts
    And the contents of "acme" listed one account a page through B with token "op" are "acme: aws Deploy, azure Prod; acme-dev: azure Staging"
    Given Microsoft Graph is available again
    When the operator runs infraweave uninstall --delete through B
    Then the uninstall exits 0 and prints, among its lines:
      """
      deleted acme azure {azure:Prod} Prod
      deleted acme azure {azure:Staging} Staging
      deleted acme aws {aws:Deploy} Deploy
      deleted acme organization {organization:acme}
      """
    And the operator API through A with token "op" lists no organization
    And the installation's operator application owns 0 Entra applications
    And the second installation's operator application owns 1 Entra application

  @case:success
  Scenario: The final sweep deletes what a failed call left behind, and nothing of the second installation
    Given a failed call left the Entra application "infraweave-acme-01KLEFT000000000000000000", kept as "left", owned by the installation's operator application, and the service account "iw-01kleft0000000000000000" in its integration project
    And the installation's operator application owns 3 Entra applications
    And the installation's integration project holds 2 iw- service accounts
    When the operator runs infraweave uninstall --delete through A
    Then the uninstall exits 0 and prints, among its lines:
      """
      deleted acme organization {organization:acme}
      deleted installation entra-application {left} infraweave-acme-01KLEFT000000000000000000
      deleted installation gcp-service-account iw-01kleft0000000000000000@infraweave-acceptance.iam.gserviceaccount.com
      """
    And the installation's operator application owns 0 Entra applications
    And the installation's integration project holds 0 iw- service accounts
    And the second installation's operator application owns 1 Entra application
    And the second installation's integration project holds 1 iw- service account
