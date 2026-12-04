@postgres
Feature: A private worker pool belongs to its run space
  An account admin controls the private worker pools in the space. An
  unbound key cannot read them.
  ref: decision 0008

  @op:workerPoolCreate @op:workerPool @op:workerPoolDelete @case:success @case:denial @target:deployed
  Scenario: An account admin creates and deletes a pool the unbound key cannot read
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through B for token "m"
    And a certificate signing request for a P-256 key is kept as "csr"
    When token "h" sends "POST /api/v1/worker-pools" with '{"name":"{prefix}Builders","space":"{space}","certificateSigningRequest":"{csr}"}' through A
    Then it answers 201
    And the answer's id names "pool"
    And the answer's space is '"{space}"'
    When token "m" sends "GET /api/v1/worker-pools/{pool}" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/worker-pools/{pool}" through A
    Then it answers 200
    When token "h" sends "GET /api/v1/worker-pools/{pool}" through B
    Then it answers a 404 problem "not-found"
