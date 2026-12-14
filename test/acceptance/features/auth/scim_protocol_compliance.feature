@scim-protocol-compliance @oidc @postgres
Feature: The SCIM service provider passes scim2-tester's compliance checks
  scim2-tester, run through scim2-cli, checks /scim/v2 as a generic SCIM
  client: discovery of the service provider configuration, schemas and
  resource types, then create, read, replace, PATCH and delete of users
  and groups, each with generated values. It runs from a container of the
  pinned scim2-cli image with a SCIM client's bearer token from the
  organization's enabled OIDC provider, and writes its report under the
  suite's output. Every check passes but those the step package's
  scim_departures.json records, each group with the reason the service
  provider departs from it. The tester sends its checks back to back, so
  the servers' standard budget covers them all. The scenario is the
  scim-protocol-compliance capability profile's, a job of the quality gate
  that the plan selects when the scenario, what its test binary links or
  reads, or a shipped binary changes.
  ref: decision 0016
  ref: RFC 7643; RFC 7644

  Scenario: scim2-tester's checks of discovery, create, read, update, delete and PATCH of users and groups pass
    Given two infraweave servers, A and B, on one database, trusting the scenario's OIDC issuers, with a standard budget of 100000
    And the accountAdmin organization has the OIDC provider "okta" at the in-process issuer, enabled with the admin login "root"
    And the accountAdmin key is exchanged through A for token "h"
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the accountAdmin account's member holds organization-admin
    And the browser asks through A for a CLI token sealed to a new RSA key, as token "adm"
    And token "adm" sends "POST /api/v1/scim-settings" under the idempotency key "create-1" through A
    And the answer is the SCIM client "c", with its secret
    And the SCIM client "c" is granted token "scim" through A
    Then scim2-tester's compliance checks of /scim/v2 pass through A with token "scim"
