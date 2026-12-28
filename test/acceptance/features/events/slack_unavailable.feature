@postgres
Feature: Slack while PostgreSQL is down
  Every Slack operation answers 503 service-unavailable while PostgreSQL is
  unreachable. The caller's token authenticates from the replica's session
  cache. The server runs on a PostgreSQL of its own, which the scenario
  stops.
  ref: decision 0006

  @op:slackAppConfig @op:slackAppConfigSet @op:slackAppConfigDelete @op:slackAppManifest @op:slackIntegration @op:slackOauthRedirect @op:isGovSlackAvailable @case:failure
  Scenario: Slack operations answer 503 while PostgreSQL is down
    Given a running infraweave server on a PostgreSQL of its own
    When the accountAdmin key is exchanged through A for token "admin"
    Then the viewer through A with token "admin" answers 200
    When its PostgreSQL stops
    Then "GET /api/v1/slack-app-config" through A with token "admin" answers a 503 problem "service-unavailable"
    And "POST /api/v1/slack-app-config/set" through A with token "admin" and '{"clientId":"c","clientSecret":"s","signingSecret":"g"}' answers a 503 problem "service-unavailable"
    And "DELETE /api/v1/slack-app-config" through A with token "admin" answers a 503 problem "service-unavailable"
    And "GET /api/v1/slack-app-manifest" through A with token "admin" answers a 503 problem "service-unavailable"
    And "GET /api/v1/slack-integration" through A with token "admin" answers a 503 problem "service-unavailable"
    And "POST /api/v1/slack-integration/oauth/redirect" through A with token "admin" answers a 503 problem "service-unavailable"
    And "GET /api/v1/is-gov-slack-available" through A with token "admin" answers a 503 problem "service-unavailable"
