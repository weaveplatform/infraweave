# Diagrams

Each diagram is one draw.io source (`.drawio`) with an SVG export (`.drawio.svg`) for each page. An export embeds its page, so it also opens in draw.io for editing.

## Naming

- **Folder:** the scope the diagram describes. `system/` holds views of the whole product. `access/`, `runs/`, `stacks/` and `workers/` take the name of the `internal/` domain that owns the behaviour. `test/` holds the test architecture, with one subfolder per `infraweave-lab` platform (`kubecluster/`, `vcsplatform/`, `cloudplatform/`).
- **File:** a lowercase, hyphenated subject in the product's vocabulary. The folder already says the scope, so the file name does not repeat it, and no name starts with `infraweave-`. A flow or lifecycle ends in `-flow`. Related diagrams share a prefix, such as `integration-context` and `integration-containers`.
- **One page, one export:** every diagram is a single-page `<name>.drawio` with exactly one export, `<name>.drawio.svg`. A view that needs several pages is several diagrams.
- **Page names** are short titles without numbers.

## System

Integration: every system infraweave talks to, the protocol and which side starts the connection.

- [integration-context](system/integration-context.drawio.svg): infraweave as one system with clients, identity providers, version control, worker pools, cloud accounts, upstreams and the cloud platform it runs on. Planned integrations are dashed.
- [integration-containers](system/integration-containers.drawio.svg): the serve and scheduler roles, the listener's surfaces, the scheduler's jobs, PostgreSQL, the platform stores and the worker side.

Domains: the domains under `internal/` and the data each one owns.

- [domain-map](system/domain-map.drawio.svg): each domain's responsibility and tables, the domains it reads, the ports app binds between domains, and the domain events they exchange through the outbox.
- [data-model](system/data-model.drawio.svg): the tenancy chain and each domain's tables, with their key fields and references.

- [api-surfaces](system/api-surfaces.drawio.svg): the four surfaces one listener serves, each with its own credentials and contract.

## Access

- [account-deletion-flow](access/account-deletion-flow.drawio.svg): account and organization deletion: the event each domain consumes to purge its rows, and the nightly check.

## Runs

- [reports-flow](runs/reports-flow.drawio.svg): a claimed run's phase reports and uploads. The bytes go to the object store through signed URLs.
- [specification](runs/specification.drawio.svg): a run's specification at handover, with its secrets sealed to the pool's key.

## Stacks

- [worker-pools](stacks/worker-pools.drawio.svg): which private worker pools a stack can name, and where the default runner images live.

## Workers

The four worker configurations differ in who runs the workers, where the launcher runs and who creates the pool.

- [Choosing a worker configuration](workers/configuration-choose.drawio.svg): the three questions, the cluster and namespace choice, and cloud access.
- [Private pool on a Docker host](workers/configuration-docker.drawio.svg): the pool token, the launcher and its runner containers.
- [Managed pool on Kubernetes](workers/configuration-managed.drawio.svg): the chart's controller creates the pool with a worker-pool-controller API key.
- [Existing pool on Kubernetes](workers/configuration-existing.drawio.svg): an admin creates the pool, and the controller only binds it.
- [Public pool](workers/configuration-public.drawio.svg): the operator's installation-wide pool and the limits it enforces.
- [How a run reaches a cloud](workers/configuration-cloud.drawio.svg): no integration, server-assumed, worker-assumed, and run OIDC federation.

## Test

The [test strategy](../testing/README.md) describes each scenario these diagrams show: what selects it, where and when it runs, and its pass, skip and fail rules.

- [architecture-matrix](test/architecture-matrix.drawio.svg): the target test architecture. It follows unit tests and each kind of acceptance run (process target, local platforms, live VCS providers, managed clouds, the cloud object store and KEK contracts, and federation). For each, it shows the trigger and where the tests run, the entry point (`make test` or `infraweave-lab`), what the run deploys, what kind of tests run and the infraweave under test. It ends with the lifecycle every `infraweave-lab` run shares.
- [architecture-components](test/architecture-components.drawio.svg): the target test architecture's components. It shows the triggers and the one acceptance entry point, `infraweave-lab`, which the Makefile calls. It also shows the test code, `infraweave-lab`'s packages, the Terraform roots, and where tests run against the infraweave under test.
- [scheduling-and-selection](test/scheduling-and-selection.drawio.svg): when each kind of test runs (pull request, push to `main`, nightly, weekly, pre-release and dispatch), with what decides each run overlaid: Go's test cache, the plan's feature map, suite selection or FIPS rule, a change since the last pass, or always. Above the grid, the selection flow from a change to the coverage gate.
- [terraform-layout](test/terraform-layout.drawio.svg): the `test/terraform` tree in its target state.
  - It covers the `dockerservices` root, the VCS provider roots under `vcs/` and the per-cloud roots under `cloud/`, with the landing zone that every other cloud root applies into.
  - `infraweave-lab` applies every per-run root, and its suites are defined in `test/lab/suites`.
- [kubecluster/lab](test/kubecluster/lab.drawio.svg): the `dockerservices` and `kubecluster` platforms on a runner: the Docker services root, the owned k3s cluster and the `kubernetes` suite's lifecycle.
- [vcsplatform/providers](test/vcsplatform/providers.drawio.svg): the five VCS providers, their roots, and the webhook paths through the tunnel or the Docker bridge gateway, as `infraweave-lab run vcs` runs them.

The platform scenario is one infraweave platform behind public HTTPS in a cloud's dedicated account, with worker clusters on all three clouds attached. There is one diagram per cloud:

- [AWS: ALB, ECS Fargate, RDS for PostgreSQL, S3](test/cloudplatform/platform-aws.drawio.svg)
- [Azure: Container Apps, PostgreSQL Flexible Server, Blob Storage](test/cloudplatform/platform-azure.drawio.svg)
- [GCP: HTTPS load balancer, Cloud Run, Cloud SQL, GCS](test/cloudplatform/platform-google.drawio.svg)
- [cloudplatform/objectstore-kek](test/cloudplatform/objectstore-kek.drawio.svg): the object store and KEK scenarios in the dedicated AWS account, Azure subscription and Google project that the landing zone creates.
- [cloudplatform/workers](test/cloudplatform/workers.drawio.svg): each cloud's dedicated account, its workers identity, and the cluster and deployment stages every cloud suite applies in all three clouds.
- [cloudplatform/workers-run](test/cloudplatform/workers-run.drawio.svg): one `workers-<cloud>` run, the platform scenario in its host cloud with pools on all three clouds at once, from preflight to verified cleanup.
