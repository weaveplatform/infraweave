@postgres
Feature: An operator's organizations
  The operator key is the process target's alone, so a deployed run
  refuses this feature before its scenario starts.

  Scenario: An operator creates an organization
    Given two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"

  Scenario: A home key reads its viewer
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
