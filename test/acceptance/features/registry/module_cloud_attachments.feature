@postgres @vcs
Feature: A module's cloud integrations
  AWS and Azure integrations attach to a module through the operations
  that attach them to a stack, with the module's ID in the stack's place,
  and every attachment view answers isModule true for a module's row. A
  module attaches the integrations of its own space and of the spaces it
  reaches while each inherits, and holds one read and one write attachment
  of each kind. Before an AWS attachment is stored, the server assumes the
  role with the module's external ID of each side it serves. Account
  admins attach and detach them; a space reader reads them, and the
  module's view leaves out an integration in a space the reader cannot
  read, as a stack's view does; since a reader of a module's space also
  reads every space the module reaches, and a space keeps inheriting
  while a stack or a module below it reaches a stored integration only
  through it, a reader sees every integration of a module it may read.
  The servers hold AWS credentials of account 111111111111, which a fake
  AWS STS knows, and a fake Entra ID and Graph serve the operator's tenant. Team
  inherits from acme, and the module terraform-aws-vpc, the AWS
  integration Deploy and the Azure integration Azure live in team.

  Background:
    Given the servers hold AWS credentials of the account "111111111111"
    And the installation registers an Entra application for Azure integrations
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "team"
    And a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{team}" through A
    And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Deploy","space":"{team}","roleArn":"arn:aws:iam::222222222222:role/deploy","generateCredentialsInWorker":false,"labels":[]}' through B
    And the answer's id names "deploy"
    And token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Azure","space":"{team}","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through A
    And the answer's id names "azure"

  @op:awsIntegrationExternalIdForStack @op:awsIntegrationAttach @op:awsIntegrationAttachmentUpdate @op:awsIntegrationDetach @op:awsIntegrationAttachedStack @case:success
  Scenario: An account admin attaches an AWS integration to a module
    When token "h" sends "GET /api/v1/aws-integrations/{deploy}/external-id-for-stack?stackId=terraform-aws-vpc&read=true&write=false" through A
    Then it answers 200
    And the answer's externalId is '"acme@{deploy}@terraform-aws-vpc@read"'
    When token "h" sends "GET /api/v1/aws-integrations/{deploy}/external-id-for-stack?stackId=terraform-aws-vpc&read=false&write=true" through B
    Then it answers 200
    And the answer's externalId is '"acme@{deploy}@terraform-aws-vpc@write"'
    Given the AWS role "arn:aws:iam::222222222222:role/deploy" trusts the installation with the external ID "acme@{deploy}@terraform-aws-vpc@*"
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/aws-integrations/{deploy}" with '{"read":true,"write":false}' through A
    Then it answers 200
    And the answer's id names "att"
    And the answer's isModule is 'true'
    And the answer's stackId is '"terraform-aws-vpc"'
    And the answer's read is 'true'
    And the answer's write is 'false'
    And AWS STS was asked to assume the role "arn:aws:iam::222222222222:role/deploy" with the external ID "acme@{deploy}@terraform-aws-vpc@read"
    When token "h" sends "PUT /api/v1/aws-integration-attachments/{att}" with '{"read":true,"write":true}' through B
    Then it answers 200
    And the answer's isModule is 'true'
    And the answer's write is 'true'
    And AWS STS was asked to assume the role "arn:aws:iam::222222222222:role/deploy" with the external ID "acme@{deploy}@terraform-aws-vpc@write"
    When token "h" sends "GET /api/v1/aws-integrations/{deploy}/attached-stack?id={att}" through A
    Then it answers 200
    And the answer's isModule is 'true'
    And the answer's stackId is '"terraform-aws-vpc"'
    Given token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Other","space":"{team}","roleArn":"arn:aws:iam::222222222222:role/other","generateCredentialsInWorker":true,"labels":[]}' through B
    And the answer's id names "other"
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/aws-integrations/{other}" with '{"read":false,"write":true}' through A
    Then it answers a 409 problem "invalid-state"
    Given token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Far","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/far","generateCredentialsInWorker":true,"labels":[]}' through B
    And the answer's id names "far"
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/aws-integrations/{far}" with '{"read":true,"write":false}' through A
    Then it answers a 422 problem "validation-failed"
    When token "h" sends "DELETE /api/v1/aws-integration-attachments/{att}" through B
    Then it answers 200
    And the answer's isModule is 'true'
    When token "h" sends "GET /api/v1/aws-integrations/{deploy}/attached-stack?id={att}" through A
    Then it answers a 404 problem "not-found"

  @op:awsIntegrationAttach @case:denial
  Scenario: A space reader cannot attach an AWS integration to a module
    Given the noRole key is space-reader on the space "{team}"
    When token "m" sends "PUT /api/v1/stacks/terraform-aws-vpc/aws-integrations/{deploy}" with '{"read":true,"write":false}' through A
    Then it answers a 403 problem "forbidden"

  @op:moduleAttachableAwsIntegrations @case:success
  Scenario: A reader lists the AWS integrations a module may attach
    Given token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Top","space":"acme","roleArn":"arn:aws:iam::222222222222:role/top","generateCredentialsInWorker":true,"labels":[]}' through A
    And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Far","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/far","generateCredentialsInWorker":true,"labels":[]}' through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-aws-integrations" through A
    Then it answers 200
    And the answer lists the AWS integrations "Deploy, Top"
    Given the noRole key is space-reader on the space "{team}"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-aws-integrations" through B
    Then it answers 200
    And the answer lists the AWS integrations "Deploy, Top"

  @op:moduleAttachableAwsIntegrations @case:denial
  Scenario: A reader outside a module's space cannot list its AWS integrations
    Given token "h" sends "POST /api/v1/spaces" with '{"name":"Sibling","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "sibling"
    And the noRole key is space-reader on the space "{sibling}"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-aws-integrations" through B
    Then it answers a 404 problem "not-found"

  @op:moduleAttachableAwsIntegrations @case:failure
  Scenario: Listing attachable AWS integrations needs a module
    When token "h" sends "GET /api/v1/modules/absent/attachable-aws-integrations" through A
    Then it answers a 404 problem "not-found"

  @op:azureIntegrationAttach @op:azureIntegrationAttachmentUpdate @op:azureIntegrationDetach @op:azureIntegrationAttachedStack @case:success
  Scenario: An account admin attaches an Azure integration to a module
    When token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/azure-integrations/{azure}" with '{"read":true,"write":false,"subscriptionId":"11111111-2222-3333-4444-000000000002"}' through B
    Then it answers 200
    And the answer's id names "att"
    And the answer's isModule is 'true'
    And the answer's stackId is '"terraform-aws-vpc"'
    And the answer's read is 'true'
    And the answer's write is 'false'
    And the answer's subscriptionId is '"11111111-2222-3333-4444-000000000002"'
    When token "h" sends "PUT /api/v1/azure-integration-attachments/{att}" with '{"read":true,"write":true,"subscriptionId":"11111111-2222-3333-4444-000000000002"}' through A
    Then it answers 200
    And the answer's isModule is 'true'
    And the answer's write is 'true'
    When token "h" sends "GET /api/v1/azure-integrations/{azure}/attached-stack?id={att}" through B
    Then it answers 200
    And the answer's isModule is 'true'
    And the answer's stackId is '"terraform-aws-vpc"'
    When token "h" sends "DELETE /api/v1/azure-integration-attachments/{att}" through A
    Then it answers 200
    And the answer's isModule is 'true'
    When token "h" sends "GET /api/v1/azure-integrations/{azure}/attached-stack?id={att}" through B
    Then it answers a 404 problem "not-found"

  @op:azureIntegrationAttach @case:denial
  Scenario: A space reader cannot attach an Azure integration to a module
    Given the noRole key is space-reader on the space "{team}"
    When token "m" sends "PUT /api/v1/stacks/terraform-aws-vpc/azure-integrations/{azure}" with '{"read":true,"write":false}' through A
    Then it answers a 403 problem "forbidden"

  @op:moduleAttachableAzureIntegrations @case:success
  Scenario: A reader lists the Azure integrations a module may attach
    Given token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Top","space":"acme","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through A
    And token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Far","space":"legacy","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-azure-integrations" through A
    Then it answers 200
    And the answer lists the Azure integrations "Azure, Top"
    Given the noRole key is space-reader on the space "{team}"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-azure-integrations" through B
    Then it answers 200
    And the answer lists the Azure integrations "Azure, Top"

  @op:moduleAttachableAzureIntegrations @case:denial
  Scenario: A reader outside a module's space cannot list its Azure integrations
    Given token "h" sends "POST /api/v1/spaces" with '{"name":"Sibling","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "sibling"
    And the noRole key is space-reader on the space "{sibling}"
    When token "m" sends "GET /api/v1/modules/terraform-aws-vpc/attachable-azure-integrations" through B
    Then it answers a 404 problem "not-found"

  @op:module @case:success
  Scenario: A module's view shows its cloud integrations
    Given the AWS role "arn:aws:iam::222222222222:role/deploy" trusts the installation with the external ID "acme@{deploy}@terraform-aws-vpc@*"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/aws-integrations/{deploy}" with '{"read":true,"write":false}' through A
    And it answers 200
    And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Net","space":"{team}","roleArn":"arn:aws:iam::222222222222:role/net","generateCredentialsInWorker":true,"labels":["autoattach_write:net"],"autoattachEnabled":true}' through B
    And token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"{team}","labels":["net"]}' through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then it answers 200
    And the module's integrations.awsV2 are "Deploy:r, Net:w:auto"
    And the module's attachedAzureIntegrations are ""
    And the module's attachedAwsIntegrations are "Deploy:r, Net:w:auto"
    And the answer's integrations.webhooks is '[]'
    And the answer's integrations.slack is '{"activated":false,"channelNames":[]}'
    And the answer's integrations.aws is '{"activated":false,"assumeRoleLink":"","assumeRolePolicyStatement":"","generateCredentialsInWorker":false}'
    And the answer leaves out "driftDetection"
    And the answer's integrations.gcp is '{"activated":false,"generateCredentialsInWorker":false,"tokenScopes":[]}'
    Given token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/azure-integrations/{azure}" with '{"read":true,"write":true}' through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the module's attachedAzureIntegrations are "Azure:rw"
    And the module's integrations.azure are "Azure:rw"
    Given token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"{team}","labels":[]}' through B
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the module's integrations.awsV2 are "Deploy:r"

  @op:awsIntegrationDelete @case:success
  Scenario: An AWS integration attached to a module is deleted as one attached to a stack is
    Given the AWS role "arn:aws:iam::222222222222:role/deploy" trusts the installation with the external ID "acme@{deploy}@terraform-aws-vpc@*"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/aws-integrations/{deploy}" with '{"read":false,"write":true}' through A
    And it answers 200
    When token "h" sends "DELETE /api/v1/aws-integrations/{deploy}" through B
    Then it answers 200
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then it answers 200
    And the module's integrations.awsV2 are ""

  @op:moduleUpdateV2 @op:spaceUpdate @case:failure
  Scenario: A module and its attached integration stay in each other's reach
    Given token "h" sends "POST /api/v1/spaces" with '{"name":"Child","description":"","inheritEntities":true,"parentSpace":"{team}"}' through A
    And it answers 201
    And the answer's id is the space "child"
    And token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"{child}","labels":["net"]}' through B
    And it answers 200
    And the AWS role "arn:aws:iam::222222222222:role/deploy" trusts the installation with the external ID "acme@{deploy}@terraform-aws-vpc@*"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/aws-integrations/{deploy}" with '{"read":false,"write":true}' through A
    And it answers 200
    And the answer's id names "aws"
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"legacy","labels":["net"]}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "aws integration Deploy"
    And the problem's detail names "module terraform-aws-vpc"
    When token "h" sends "PUT /api/v1/spaces/{child}" with '{"name":"Child","description":"","inheritEntities":true,"parentSpace":"legacy"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "aws integration Deploy"
    And the problem's detail names "module terraform-aws-vpc"
    When token "h" sends "DELETE /api/v1/aws-integration-attachments/{aws}" through B
    Then it answers 200
    Given token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/azure-integrations/{azure}" with '{"read":false,"write":true}' through A
    And it answers 200
    And the answer's id names "az"
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"legacy","labels":["net"]}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "azure integration Azure"
    And the problem's detail names "module terraform-aws-vpc"
    When token "h" sends "PUT /api/v1/spaces/{child}" with '{"name":"Child","description":"","inheritEntities":true,"parentSpace":"legacy"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "azure integration Azure"
    And the problem's detail names "module terraform-aws-vpc"
    When token "h" sends "DELETE /api/v1/azure-integration-attachments/{az}" through B
    Then it answers 200
    Given token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Net","space":"{team}","roleArn":"arn:aws:iam::222222222222:role/net","generateCredentialsInWorker":true,"labels":["autoattach_write:net"],"autoattachEnabled":true}' through A
    And it answers 201
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"legacy","labels":["net"]}' through B
    Then it answers 200
    When token "h" sends "PUT /api/v1/modules/terraform-aws-vpc" with '{"repository":"terraform-aws-vpc","branch":"main","space":"{child}","labels":["net"]}' through A
    Then it answers 200
    When token "h" sends "PUT /api/v1/spaces/{child}" with '{"name":"Child","description":"","inheritEntities":true,"parentSpace":"legacy"}' through B
    Then it answers 200

  @op:spaceUpdate @case:failure
  Scenario: A space keeps inheriting while a module in it reaches an integration only through its parent
    Given token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Top","space":"acme","roleArn":"arn:aws:iam::222222222222:role/top","generateCredentialsInWorker":true,"labels":[]}' through A
    And the answer's id names "top"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/aws-integrations/{top}" with '{"read":true,"write":false}' through B
    And it answers 200
    And the answer's id names "aws"
    And token "h" sends "POST /api/v1/azure-integrations" with '{"name":"Above","space":"acme","tenantID":"9a9b9c9d-0000-1111-2222-333344445555","labels":[]}' through A
    And the answer's id names "above"
    And token "h" sends "PUT /api/v1/stacks/terraform-aws-vpc/azure-integrations/{above}" with '{"read":true,"write":false}' through B
    And it answers 200
    And the answer's id names "az"
    When token "h" sends "PUT /api/v1/spaces/{team}" with '{"name":"Team","description":"","inheritEntities":false,"parentSpace":"acme"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem's detail names "module terraform-aws-vpc would no longer reach aws integration Top"
    And the problem's detail names "module terraform-aws-vpc would no longer reach azure integration Above"
    When token "h" sends "DELETE /api/v1/aws-integration-attachments/{aws}" through B
    Then it answers 200
    When token "h" sends "DELETE /api/v1/azure-integration-attachments/{az}" through A
    Then it answers 200
    Given token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Net","space":"acme","roleArn":"arn:aws:iam::222222222222:role/net","generateCredentialsInWorker":true,"labels":["autoattach:*"],"autoattachEnabled":true}' through A
    And it answers 201
    When token "h" sends "PUT /api/v1/spaces/{team}" with '{"name":"Team","description":"","inheritEntities":false,"parentSpace":"acme"}' through B
    Then it answers 200

  @op:moduleAttachableAzureIntegrations @case:failure
  Scenario: Listing attachable Azure integrations needs a module
    When token "h" sends "GET /api/v1/modules/absent/attachable-azure-integrations" through A
    Then it answers a 404 problem "not-found"
