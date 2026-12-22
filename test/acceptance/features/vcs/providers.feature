@postgres
Feature: VCS providers usable in the account and in a space
  The account and each space list the VCS providers a source may name:
  GITHUB when the account has its default GitHub App integration, then
  GIT and SHOWCASE, which need no integration. The account starts with
  no integration; each scenario writes its own.
  ref: decision 0012 § "Integrations, the default and spaces"

  Background:
    Given two infraweave servers, A and B, on one database, with an operator key
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Secret","description":"","inheritEntities":false,"parentSpace":"acme"}' through B
    And the answer's id is the space "secret"

  @op:providers @op:providersInSpace @case:success
  Scenario: An account lists the providers Spacelift lists for one GitHub integration
    When token "h" sends "GET /api/v1/providers" through A
    Then it answers 200
    And the answer's items is '["GIT","SHOWCASE"]'
    When token "h" sends "GET /api/v1/providers-in-space?id=acme" through B
    Then it answers 200
    And the answer's items is '["GIT","SHOWCASE"]'
    Given a GITHUB_ENTERPRISE integration "App" in the space "acme" as the default is kept as "app"
    When token "h" sends "GET /api/v1/providers" through A
    Then it answers 200
    And the answer's items is '["GITHUB","GIT","SHOWCASE"]'
    When token "h" sends "GET /api/v1/providers-in-space?id=acme" through B
    Then it answers 200
    And the answer's items is '["GITHUB","GIT","SHOWCASE"]'

  @op:providers @op:providersInSpace @case:failure
  Scenario: A space the account lacks, no space and a bad cursor are refused
    When token "h" sends "GET /api/v1/providers-in-space" through A
    Then it answers a 400 problem "invalid-request"
    When token "h" sends "GET /api/v1/providers-in-space?id=absent" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/providers?cursor=nope" through A
    Then it answers a 400 problem "invalid-cursor"
    When token "h" sends "GET /api/v1/providers-in-space?id=acme&cursor=nope" through B
    Then it answers a 400 problem "invalid-cursor"

  @op:providers @op:providersInSpace @case:success
  Scenario: A space lists the providers of the integrations it and its ancestors hold
    Given a GITLAB integration "Main" in the space "acme" is kept as "main"
    And a GITHUB_ENTERPRISE integration "Team" in the space "{team}" is kept as "tgh"
    And a GITHUB_ENTERPRISE integration "Secret" in the space "{secret}" is kept as "sgh"
    When token "h" sends "GET /api/v1/providers-in-space?id={team}" through A
    Then it answers 200
    And the answer's items holds exactly "GIT,SHOWCASE,GITHUB_ENTERPRISE,GITLAB"
    When token "h" sends "GET /api/v1/providers-in-space?id={secret}" through B
    Then it answers 200
    And the answer's items holds exactly "GIT,SHOWCASE,GITHUB_ENTERPRISE"
    When token "h" sends "GET /api/v1/providers-in-space?id=acme" through A
    Then it answers 200
    And the answer's items holds exactly "GIT,SHOWCASE,GITLAB"
    When token "h" sends "GET /api/v1/providers" through B
    Then it answers 200
    And the answer's items holds exactly "GIT,SHOWCASE,GITHUB_ENTERPRISE,GITLAB"

  @op:providers @op:providersInSpace @case:denial
  Scenario: A space reader lists the providers of its spaces alone
    Given a GITLAB integration "Main" in the space "acme" is kept as "main"
    And a GITHUB_ENTERPRISE integration "Team" in the space "{team}" is kept as "tgh"
    And a GITHUB_ENTERPRISE integration "Secret" in the space "{secret}" is kept as "sgh"
    When token "m" sends "GET /api/v1/providers" through A
    Then it answers 200
    And the answer's items holds exactly "GIT,SHOWCASE"
    Given the noRole key is space-reader on the space "{secret}"
    When token "m" sends "GET /api/v1/providers" through B
    Then it answers 200
    And the answer's items holds exactly "GIT,SHOWCASE,GITHUB_ENTERPRISE"
    When token "m" sends "GET /api/v1/providers-in-space?id={secret}" through A
    Then it answers 200
    And the answer's items holds exactly "GIT,SHOWCASE,GITHUB_ENTERPRISE"
    When token "m" sends "GET /api/v1/providers-in-space?id={team}" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/providers-in-space?id=acme" through A
    Then it answers a 404 problem "not-found"
