@postgres
Feature: Microsoft Teams while PostgreSQL is down
  Every Teams operation answers 503 service-unavailable while PostgreSQL is
  unreachable. The caller's token authenticates from the replica's session
  cache. The server runs on a PostgreSQL of its own, which the scenario
  stops.
  ref: decision 0006

  @op:teamsAppConfig @op:teamsAppConfigSet @op:teamsAppConfigDelete @op:teamsAppPackage @op:teamsIntegration @op:teamsConnectCodeCreate @case:failure
  Scenario: Teams operations answer 503 while PostgreSQL is down
    Given a running infraweave server on a PostgreSQL of its own
    When the accountAdmin key is exchanged through A for token "admin"
    Then the viewer through A with token "admin" answers 200
    When its PostgreSQL stops
    Then "GET /api/v1/teams-app-config" through A with token "admin" answers a 503 problem "service-unavailable"
    And "POST /api/v1/teams-app-config/set" through A with token "admin" and '{"tenantID":"11111111-1111-4111-8111-111111111111","appID":"22222222-2222-4222-8222-222222222222","clientSecret":"s"}' answers a 503 problem "service-unavailable"
    And "DELETE /api/v1/teams-app-config" through A with token "admin" answers a 503 problem "service-unavailable"
    And "GET /api/v1/teams-app-package" through A with token "admin" answers a 503 problem "service-unavailable"
    And "GET /api/v1/teams-integration" through A with token "admin" answers a 503 problem "service-unavailable"
    And "POST /api/v1/teams-integration/connect-code" through A with token "admin" answers a 503 problem "service-unavailable"
