@managed-cloud-workers @postgres @target:deployed
Feature: Managed cloud worker hosting under one application control plane
  The managed worker suite provisions a cloud host and each selected
  cloud's Kubernetes workers. The scenarios use the deployed server's
  worker pool API and require the run's worker hosting manifest. Scenario
  resources carry the scenario prefix and live inside the run space.
  ref: decision 0016

  Background:
    Given the attached managed cloud worker hosting belongs to this batch
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through B for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"{prefix}Team","description":"","inheritEntities":true,"parentSpace":"{space}"}' through A
    And the answer's id is the space "team"
    And a certificate signing request for a P-256 key is kept as "csr"

  Scenario: The worker API creates and removes a pool under the control plane
    When token "h" sends "POST /api/v1/worker-pools" with '{"name":"{prefix}Managed cloud","space":"{team}","certificateSigningRequest":"{csr}"}' through A
    Then it answers 201
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and certifies the key of "csr"
    When token "h" sends "DELETE /api/v1/worker-pools/{pool}" through B
    Then it answers 200
    And the answer's deleted is 'true'

  Scenario: The worker API denies pool creation to a space reader under the control plane
    Given token "h" sends "POST /api/v1/api-key-role-bindings" with '{"apiKeyID":"{noRole.key}","roleID":"space-reader","spaceID":"{team}"}' through A
    And it answers 201
    When token "m" sends "POST /api/v1/worker-pools" with '{"name":"{prefix}Denied","space":"{team}","certificateSigningRequest":"{csr}"}' through B
    Then it answers a 403 problem "forbidden"

  Scenario: The worker API refuses a malformed pool certificate request under the control plane
    When token "h" sends "POST /api/v1/worker-pools" with '{"name":"{prefix}Invalid","space":"{team}","certificateSigningRequest":"not-a-csr"}' through A
    Then it answers a 422 problem "validation-failed"

  @op:workerPool @op:runTrigger @op:runConfirm @op:runLogs @op:stateDownloadUrl @case:success
  Scenario: A tracked run executes inside each attached cloud's worker pool
    Given the otherAccount key is exchanged through B for token "outside"
    Then token "h" runs a tracked Terraform stack on each attached cloud pool, isolated from tenant "outside"
