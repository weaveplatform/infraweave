@postgres
Feature: Every API surface bounds a request body
  A request body over server.max_body_bytes, 1 MiB by default, answers 413
  payload-too-large on the API, the operator API and the worker API before
  any control or handler buffers it, whatever credential the request
  carries. A body at the bound is read as any other: the strict body check
  refuses its one member, which no schema names. A body declared as any
  media but the operation's, JSON or a merge patch for a PATCH, answers 415
  unsupported-media-type before its handler; the media's parameters, such as
  charset, are ignored. The accountAdmin key is exchanged for token "h".
  ref: decision 0003
  ref: decision 0022

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"

  @op:stackCreate @case:failure
  Scenario: A body over the bound answers 413 on every surface, and one at the bound is read
    When token "h" sends "POST /api/v1/stacks" with a body of 1048577 bytes through A
    Then it answers a 413 problem "payload-too-large"
    When token "h" sends "POST /operator/v1/organizations" with a body of 1048577 bytes through B
    Then it answers a 413 problem "payload-too-large"
    When token "h" sends "POST /worker/v1/register" with a body of 1048577 bytes through A
    Then it answers a 413 problem "payload-too-large"
    When token "h" sends "POST /api/v1/stacks" with a body of 1048576 bytes through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/x" as "unknown-field"

  @op:stackCreate @op:stackPatch @case:failure
  Scenario: A body declared as another media type answers 415 and changes nothing
    When token "h" sends "POST /api/v1/stacks" with the body '{}' as "text/plain" through A
    Then it answers a 415 problem "unsupported-media-type"
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    Then it answers 201
    When token "h" sends "PATCH /api/v1/stacks/infra" with the body '{"branch":"dev"}' as "application/json" through B
    Then it answers a 415 problem "unsupported-media-type"
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then the answer's branch is '"main"'
    When token "h" sends "POST /api/v1/stacks" with the body '{"x":""}' as "application/json; charset=utf-8" through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/x" as "unknown-field"
