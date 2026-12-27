@postgres
Feature: The notification inbox while PostgreSQL is down
  Every operation of the inbox answers 503 service-unavailable while
  PostgreSQL is unreachable. The caller's token authenticates from the
  replica's session cache, so each operation fails at the store. The server
  runs on a PostgreSQL of its own, which the scenario stops.
  ref: decision 0006

  @op:notificationCount @op:searchNotifications @op:searchNotificationsSuggestions @op:dismissNotifications @op:dismissNotificationGroup @op:dismissAllNotifications @case:failure
  Scenario: The inbox answers 503 while PostgreSQL is down
    Given a running infraweave server on a PostgreSQL of its own
    When the accountAdmin key is exchanged through A for token "admin"
    Then the viewer through A with token "admin" answers 200
    And "GET /api/v1/notification-count" through A with token "admin" answers '0'
    When its PostgreSQL stops
    Then "GET /api/v1/notification-count" through A with token "admin" answers a 503 problem "service-unavailable"
    And "POST /api/v1/notifications/search" through A with token "admin" and '{}' answers a 503 problem "service-unavailable"
    And "POST /api/v1/notifications/search/suggestions" through A with token "admin" and '{}' answers a 503 problem "service-unavailable"
    And "POST /api/v1/notifications/dismiss" through A with token "admin" and '{"ids":["01KACME000000000000000000A"]}' answers a 503 problem "service-unavailable"
    And "POST /api/v1/notification-groups/any/dismiss" through A with token "admin" answers a 503 problem "service-unavailable"
    And "POST /api/v1/notifications/dismiss-all" through A with token "admin" answers a 503 problem "service-unavailable"
