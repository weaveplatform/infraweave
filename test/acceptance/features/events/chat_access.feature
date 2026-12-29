@postgres
Feature: What a chat channel may do
  Nobody can act on an account from a Slack or Microsoft Teams channel until
  an admin allows it, among other ways with a grant to the people in the
  channel. A channel has one grant in an account.
  ref: decision 0007 § "Schemes and login"

  Background:
    Given two infraweave servers, A and B, on one database, with an operator key
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"

  @op:managedUserGroupIntegrationCreate @op:managedUserGroupIntegrations @op:managedUserGroupIntegration @op:managedUserGroupIntegrationUpdate @op:managedUserGroupIntegrationPatch @op:managedUserGroupIntegrationDelete @case:success
  Scenario: An admin grants channels access, changes it and takes it back
    When token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"SLACK","slackChannelID":"C0OPS","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
    Then it answers 201
    And the answer's id names "slack"
    And the answer's slackChannelID is '"C0OPS"'
    And the answer's teamsChannelID is 'null'
    And the accountAdmin account's audit trail holds "managed_user_group_integration.create"
    When token "h" sends "GET /api/v1/managed-user-group-integrations?integrationType=MICROSOFT_TEAMS" through B
    Then it answers 200
    And the answer's items is '[]'
    When token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"C0OPS","accessRules":[]}' through B
    Then it answers 201
    And the answer's integrationType is '"MICROSOFT_TEAMS"'
    And the answer's teamsChannelID is '"C0OPS"'
    When token "h" sends "PUT /api/v1/managed-user-group-integrations/{slack}" with '{"integrationName":"on call","slackChannelID":"C0CALL","accessRules":[{"space":"legacy","spaceAccessLevel":"READ"}]}' through B
    Then it answers 200
    And the answer's slackChannelID is '"C0CALL"'
    And the accountAdmin account's audit trail holds "managed_user_group_integration.update"
    When token "h" sends "PATCH /api/v1/managed-user-group-integrations/{slack}" with '{"accessRules":[]}' through A
    Then it answers 200
    And the answer's accessRules is '[]'
    And the answer's integrationName is '"on call"'
    When token "h" sends "DELETE /api/v1/managed-user-group-integrations/{slack}" through B
    Then it answers 200
    And the accountAdmin account's audit trail holds "managed_user_group_integration.delete"
    When token "h" sends "GET /api/v1/managed-user-group-integrations/{slack}" through A
    Then it answers a 404 problem "not-found"

  @op:managedUserGroupIntegrationCreate @op:managedUserGroupIntegrations @op:managedUserGroupIntegration @op:managedUserGroupIntegrationUpdate @op:managedUserGroupIntegrationPatch @op:managedUserGroupIntegrationDelete @case:denial
  Scenario: Only an admin manages grants
    Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"SLACK","slackChannelID":"C0OPS","accessRules":[]}' through A
    And the answer's id names "slack"
    Then "GET /api/v1/managed-user-group-integrations" through A with token "m" answers a 403 problem "forbidden"
    And "GET /api/v1/managed-user-group-integrations/{slack}" through B with token "m" answers a 403 problem "forbidden"
    And "POST /api/v1/managed-user-group-integrations" through A with token "m" and '{"integrationName":"mine","integrationType":"SLACK","slackChannelID":"C0MINE","accessRules":[]}' answers a 403 problem "forbidden"
    And "PUT /api/v1/managed-user-group-integrations/{slack}" through B with token "m" and '{"integrationName":"mine","slackChannelID":"C0MINE","accessRules":[]}' answers a 403 problem "forbidden"
    And "PATCH /api/v1/managed-user-group-integrations/{slack}" through A with token "m" and '{"integrationName":"mine"}' answers a 403 problem "forbidden"
    And "DELETE /api/v1/managed-user-group-integrations/{slack}" through B with token "m" answers a 403 problem "forbidden"
    When token "h" sends "GET /api/v1/managed-user-group-integrations/{slack}" through B
    Then the answer's slackChannelID is '"C0OPS"'

  @op:managedUserGroupIntegrationCreate @op:managedUserGroupIntegrationUpdate @op:managedUserGroupIntegrationPatch @op:managedUserGroupIntegration @op:managedUserGroupIntegrationDelete @op:managedUserGroupIntegrations @case:failure
  Scenario: A second grant for a channel, a channel of the other system and an unknown space are refused
    Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"SLACK","slackChannelID":"C0OPS","accessRules":[]}' through A
    When token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"again","integrationType":"SLACK","slackChannelID":"C0OPS","accessRules":[]}' through B
    Then it answers a 409 problem "already-exists"
    And the problem's detail names "integration for this slack channel ID already exists"
    When token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"other","integrationType":"SLACK","slackChannelID":"C0OTHER","accessRules":[]}' through A
    Then it answers 201
    And the answer's id names "other"
    When token "h" sends "PATCH /api/v1/managed-user-group-integrations/{other}" with '{"slackChannelID":"C0OPS"}' through B
    Then it answers a 409 problem "already-exists"
    When token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"x","integrationType":"MICROSOFT_TEAMS","slackChannelID":"C0X","accessRules":[]}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/teamsChannelID"
    When token "h" sends "PUT /api/v1/managed-user-group-integrations/{other}" with '{"integrationName":"x","teamsChannelID":"C0X","accessRules":[]}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/slackChannelID"
    When token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"x","integrationType":"SLACK","slackChannelID":"C0X","accessRules":[{"space":"nowhere","spaceAccessLevel":"READ"}]}' through B
    Then it answers a 422 problem "validation-failed"
    When token "h" sends "GET /api/v1/managed-user-group-integrations?cursor=nonsense" through A
    Then it answers a 400 problem "invalid-cursor"
    When token "h" sends "GET /api/v1/managed-user-group-integrations/nobody" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/managed-user-group-integrations/nobody" through B
    Then it answers a 404 problem "not-found"
