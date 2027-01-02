@postgres
Feature: The installation's status
  An operator reads in one answer which server processes run, at which
  version and with which checks failing, whether the systems they all depend
  on work, and what waits in the queues and the worker pools. Each process
  reports itself through the database, so the answer holds every one of them,
  and one that ended without a word leaves it within a minute.
  ref: decision 0017 § "The installation's status"

  @op:installationStatus @case:success
  Scenario: Every process is listed until it ends
    Given infraweave serve as A and infraweave scheduler beside it on one database, with an operator key
    When the operator key is exchanged through A for token "op"
    Then the installation's status read through A with token "op" has the processes "scheduler and serve" within 75 seconds, whose versions agree
    And the installation's status read through A with token "op" has the queue "default" and no worker pool
    When infraweave scheduler is killed
    Then the installation's status read through A with token "op" has the processes "serve" within 75 seconds, whose versions agree

  @objectstore @op:installationStatus @case:success
  Scenario: An object store that stops answering is failing until it answers
    Given the scenario's servers reach the object store through a relay of their own
    And two infraweave servers, A and B, on one database, with an operator key
    When the operator key is exchanged through A for token "op"
    And the scenario's object store stops answering
    Then the installation's status read through A with token "op" eventually has "objectstore" FAILING with the code "unreachable"
    When the scenario's object store answers again
    Then the installation's status read through A with token "op" eventually has "objectstore" HEALTHY

  @op:installationStatus @case:denial
  Scenario: Only an operator reads it
    Given two infraweave servers, A and B, on one database, with an operator key
    When the accountAdmin key is exchanged through A for token "h"
    Then "GET /operator/v1/status" through A with token "h" answers a 401 problem "unauthenticated"

  @op:installationStatus @case:failure
  Scenario: It needs PostgreSQL
    Given an infraweave server on a PostgreSQL of its own, with an operator key
    When the operator key is exchanged through A for token "op"
    And its PostgreSQL stops
    Then "GET /operator/v1/status" through A with token "op" answers a 503 problem "service-unavailable"
