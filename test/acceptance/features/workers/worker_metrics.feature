@postgres
Feature: Worker metrics
  A launcher and the Kubernetes worker controller each serve their metrics in
  the Prometheus format at GET /metrics on their own admin listener, and push
  the same metrics to the operator's collector with the OTLP exporter. A
  launcher shows its polls, its runs by how they ended and the resources its
  host uses; the controller that leads shows the workers of each pool. No
  label names a run, a stack or a worker.
  ref: decision 0017 § "Workers"

  @objectstore @vcs @docker @terraform @case:success
  Scenario: A launcher shows its polls and a run that ran out of memory
    Given an OpenTelemetry collector
    And the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Git repository "infra" with the files:
      | main.tf | output "name" {\n  value = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the launchers started from now on send their metrics and logs to "{collector}"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    Then a scrape of the launcher "l" eventually shows 'infraweave_launcher_polls_total{outcome="ok"}' above 0
    And a scrape of the launcher "l" eventually shows "infraweave_launcher_busy" at 0
    And a scrape of the launcher "l" eventually shows "go_goroutine_count" above 0
    Given the relay holds the runners' reports
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"terraform":{}},"beforeInit":["tail /dev/zero"]},"manageState":true}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And the relay holds a report of the run "run"
    Then a scrape of the launcher "l" eventually shows "infraweave_launcher_busy" at 1
    And a scrape of the launcher "l" eventually shows "infraweave_launcher_run_startup_duration_seconds" at 1
    When the run "run"'s container is held to 128 MiB of memory
    And the relay releases the runners' reports
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And a scrape of the launcher "l" eventually shows 'infraweave_launcher_runs_total{reason="out-of-memory"}' at 1
    And no label of the launcher "l"'s scrape but worker_pool_id holds an ID
    When the launcher "l" is stopped
    Then the collector has the metric "infraweave.launcher.polls"
    And the collector has the metric "infraweave.launcher.runs"

  @kubernetes @case:success
  Scenario: The controller that leads shows each pool's workers
    Given the owned Terraform Kubernetes API and namespace are ready
    And the canonical worker CRDs are established in the owned cluster
    And two infraweave servers, A and B, on one database, with an operator key
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "team"
    And a controller namespace "home" holds the accountAdmin management key
    And 1 worker controller watch the controller namespaces
    When the Managed WorkerPool "build" of capacity 2 in the space "team" is applied in "home"
    Then the WorkerPool "build" eventually has 2 registered slots, its pool kept as "build"
    And the WorkerPool "build" eventually reports ExecutorAvailable True "LauncherRunning"
    And a scrape of the leading worker controller eventually shows 'infraweave_workerpool_controller_worker_total{worker_pool_id="{build}"}' at 2
    And a scrape of the leading worker controller eventually shows 'infraweave_workerpool_controller_worker_idle_total{worker_pool_id="{build}"}' at 2
    And a scrape of the leading worker controller eventually shows 'infraweave_workerpool_controller_worker_creation_duration_seconds{worker_pool_id="{build}"}' at 2
    And no label of the leading worker controller's scrape but worker_pool_id holds an ID
