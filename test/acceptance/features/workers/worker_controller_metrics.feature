@kubernetes-worker-execution @kubernetes @postgres
Feature: Worker controller metrics
  The Kubernetes worker controller serves its metrics in the Prometheus format
  at GET /metrics on its own admin listener. The controller that leads shows
  the workers of each pool. No label names a run, a stack or a worker.
  ref: decision 0017 § "Workers"

  @case:success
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
