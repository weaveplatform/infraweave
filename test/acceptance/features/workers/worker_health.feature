@postgres
Feature: Worker health
  A pool's reader sees what each worker runs on and how current it is: its
  launcher's version, operating system and architecture, when it last called,
  and whether its version is the server's, the one before, or older than the
  server supports. A poll's version replaces the one the worker registered
  with. The server under test is no release, so every version is current to it.
  A poll may also carry the CPU, memory and disk its launcher's host uses,
  which the worker shows with the time they were reported.
  ref: decision 0017 § "Workers"

  Background:
    Given two infraweave servers, A and B, on one database, with an operator key
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through B for token "m"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "cert"
    And the launcher "l" registers with the key of "csr" and the certificate "cert" through A

  @op:workerPool @op:workerPoolSearchWorkers @op:workerPoolSearchWorkersSuggestions @case:success
  Scenario: A worker shows its version, its host and its last contact
    When token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5,"version":"97.3.1"}' through B
    And token "h" sends "GET /api/v1/worker-pools/{pool}" through A
    Then the answer's workers.0.version is '"97.3.1"'
    And the answer's workers.0.os is '"linux"'
    And the answer's workers.0.arch is '"amd64"'
    And the answer's workers.0.versionStatus is '"CURRENT"'
    And the answer's workers.0.lastSeenAt is a time within the scenario's run
    And the answer's outdatedWorkers is '0'
    And a scrape of the server eventually shows 'infraweave_workers_outdated{worker_pool_id="{pool}"}' at 0
    When token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through A
    And token "h" sends "GET /api/v1/worker-pools/{pool}/search-workers?input=%7B%22predicates%22%3A%5B%7B%22field%22%3A%22versionStatus%22%2C%22constraint%22%3A%7B%22enumEquals%22%3A%5B%22CURRENT%22%5D%7D%7D%2C%7B%22field%22%3A%22version%22%2C%22constraint%22%3A%7B%22stringMatches%22%3A%5B%2297.3.1%22%5D%7D%7D%5D%2C%22orderBy%22%3A%5B%7B%22field%22%3A%22version%22%7D%5D%7D" through B
    Then the answer lists the workers "l"
    And the answer's edges.0.node.version is '"97.3.1"'
    When token "h" sends "GET /api/v1/worker-pools/{pool}/search-workers?input=%7B%22predicates%22%3A%5B%7B%22field%22%3A%22versionStatus%22%2C%22constraint%22%3A%7B%22enumEquals%22%3A%5B%22BEHIND%22%2C%22UNSUPPORTED%22%5D%7D%7D%5D%7D" through A
    Then the answer lists the workers ""

  @op:workerPool @op:workerPoolSearchWorkers @case:denial
  Scenario: A caller who cannot read the pool's space sees none of its workers
    When token "m" sends "GET /api/v1/worker-pools/{pool}" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/worker-pools/{pool}/search-workers?input=%7B%7D" through A
    Then it answers a 404 problem "not-found"

  @op:workerPoolSearchWorkers @case:failure
  Scenario: A version status that does not exist is refused
    When token "h" sends "GET /api/v1/worker-pools/{pool}/search-workers?input=%7B%22predicates%22%3A%5B%7B%22field%22%3A%22versionStatus%22%2C%22constraint%22%3A%7B%22enumEquals%22%3A%5B%22STALE%22%5D%7D%7D%5D%7D" through A
    Then it answers a 422 problem "validation-failed"

  @op:workerPool @op:workerPoll @case:success
  Scenario: A worker shows the resources its launcher last reported
    When token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
    And token "h" sends "GET /api/v1/worker-pools/{pool}" through A
    Then the answer's workers.0.resources is 'null'
    When token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5,"resources":{"cpuUtilization":0.25,"memoryUsedBytes":3221225472,"memoryTotalBytes":8589934592,"diskUsedBytes":5,"diskTotalBytes":10}}' through A
    And token "h" sends "GET /api/v1/worker-pools/{pool}" through B
    Then the answer's workers.0.resources.cpuUtilization is '0.25'
    And the answer's workers.0.resources.memoryUsedBytes is '3221225472'
    And the answer's workers.0.resources.memoryTotalBytes is '8589934592'
    And the answer's workers.0.resources.diskUsedBytes is '5'
    And the answer's workers.0.resources.diskTotalBytes is '10'
    And the answer's workers.0.resources.reportedAt is a time within the scenario's run
    When token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through A
    And token "h" sends "GET /api/v1/worker-pools/{pool}" through A
    Then the answer's workers.0.resources.cpuUtilization is '0.25'

  @op:workerPoll @case:failure
  Scenario Outline: Resource figures that cannot be right are refused
    When token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5,"resources":{"cpuUtilization":<cpu>,"memoryUsedBytes":<memory>,"memoryTotalBytes":8,"diskUsedBytes":<disk>,"diskTotalBytes":8}}' through A
    Then it answers a <status> problem "<problem>"
    And the answer's errors.0.pointer is '"<pointer>"'
    When token "h" sends "GET /api/v1/worker-pools/{pool}" through B
    Then the answer's workers.0.resources is 'null'

    Examples:
      | cpu | memory | disk | status | problem           | pointer                    |
      | 1.5 | 1      | 1    | 400    | invalid-request   | /resources/cpuUtilization  |
      | 0.5 | 9      | 1    | 422    | validation-failed | /resources/memoryUsedBytes |
      | 0.5 | 1      | 9    | 422    | validation-failed | /resources/diskUsedBytes   |
