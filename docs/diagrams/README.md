# Diagrams

Each diagram is one draw.io source (`.drawio`) with an SVG export (`.drawio.svg`) for each page. An export embeds its page, so it also opens in draw.io for editing.

## Naming

- **Folder:** the scope the diagram describes. `system/` holds views of the whole product. `access/`, `runs/`, `stacks/` and `workers/` take the name of the `internal/` domain that owns the behaviour. `test/` holds the test architecture, with one subfolder per `infraweave-lab` platform (`kubecluster/`, `vcsplatform/`, `cloudplatform/`).
- **File:** a lowercase, hyphenated subject in the product's vocabulary. The folder already says the scope, so the file name does not repeat it, and no name starts with `infraweave-`. A flow or lifecycle ends in `-flow`.
- **Source and exports:** a single-page diagram is `<name>.drawio` and `<name>.drawio.svg`. A diagram with several pages has one `<name>.drawio` and one export per page, `<name>.<page>.drawio.svg`, where `<page>` is a short slug for the page. There are no separate sources for individual pages and no combined exports.
- **Page names** are short titles without numbers.

## System

- [integration](system/integration.drawio): every system infraweave talks to, the protocol and which side starts the connection.
  - [System context](system/integration.context.drawio.svg): infraweave as one system with clients, identity providers, version control, worker pools, cloud accounts, upstreams and the cloud platform it runs on. Planned integrations are dashed.
  - [Containers](system/integration.containers.drawio.svg): the serve and scheduler roles, the listener's surfaces, the scheduler's jobs, PostgreSQL, the platform stores and the worker side.
- [domains](system/domains.drawio): the domains under `internal/` and the data each one owns.
  - [Domain map](system/domains.map.drawio.svg): each domain's responsibility and tables, the domains it reads, the ports app binds between domains, and the domain events they exchange through the outbox.
  - [Data model](system/domains.model.drawio.svg): the tenancy chain and each domain's tables, with their key fields and references.
- [api-surfaces](system/api-surfaces.drawio.svg): the four surfaces one listener serves, each with its own credentials and contract.

## Access

- [account-deletion-flow](access/account-deletion-flow.drawio.svg): account and organization deletion: the event each domain consumes to purge its rows, and the nightly check.

## Runs

- [reports-flow](runs/reports-flow.drawio.svg): a claimed run's phase reports and uploads. The bytes go to the object store through signed URLs.
- [specification](runs/specification.drawio.svg): a run's specification at handover, with its secrets sealed to the pool's key.

## Stacks

- [worker-pools](stacks/worker-pools.drawio.svg): which private worker pools a stack can name, and where the default runner images live.

## Workers

- [configurations](workers/configurations.drawio): the four worker configurations. They differ in who runs the workers, where the launcher runs and who creates the pool. There is one page for each:
  - [Choosing a worker configuration](workers/configurations.choose.drawio.svg): the three questions, the cluster and namespace choice, and cloud access.
  - [Private pool on a Docker host](workers/configurations.docker.drawio.svg): the pool token, the launcher and its runner containers.
  - [Managed pool on Kubernetes](workers/configurations.managed.drawio.svg): the chart's controller creates the pool with a worker-pool-controller API key.
  - [Existing pool on Kubernetes](workers/configurations.existing.drawio.svg): an admin creates the pool, and the controller only binds it.
  - [Public pool](workers/configurations.public.drawio.svg): the operator's installation-wide pool and the limits it enforces.
  - [How a run reaches a cloud](workers/configurations.cloud.drawio.svg): no integration, server-assumed, worker-assumed, and run OIDC federation.

## Test

- [architecture](test/architecture.drawio): the target test architecture.
  - [Test architecture](test/architecture.matrix.drawio.svg) follows unit tests and each kind of acceptance run (process target, local platforms, live VCS providers and managed clouds). For each, it shows the trigger and where the tests run, the entry point (`make test` or `infraweave-lab`), what the run deploys, what kind of tests run and the infraweave under test. It ends with the lifecycle every `infraweave-lab` run shares.
  - [Test architecture components](test/architecture.components.drawio.svg) shows the triggers and the two entry points (the Makefile and `infraweave-lab`). It also shows the test code, `infraweave-lab`'s packages, the Terraform roots, and where tests run against the infraweave under test.
- [terraform-layout](test/terraform-layout.drawio.svg): the `test/terraform` tree in its target state.
  - It covers the `dockerservices` root, the VCS labs and the per-cloud roots under `platform/`, with the landing zone that every other cloud root applies into.
  - `infraweave-lab` applies every per-run root, and its suites are defined in `test/lab/suites`.
- [kubecluster/lab](test/kubecluster/lab.drawio.svg): the local platform lab and the k3s lab on a runner, with the suite lifecycle.
- [vcsplatform/providers](test/vcsplatform/providers.drawio.svg): the five VCS providers, their roots, and the webhook paths through the tunnel or the Docker bridge gateway, as `infraweave-lab run vcs` runs them.
- [cloudplatform/platform](test/cloudplatform/platform.drawio): the platform scenario. It is one infraweave platform behind public HTTPS in a cloud's dedicated account, with worker clusters on all three clouds attached. There is one page per cloud:
  - [AWS: ALB, ECS Fargate, RDS for PostgreSQL, S3](test/cloudplatform/platform.aws.drawio.svg)
  - [Azure: Container Apps, PostgreSQL Flexible Server, Blob Storage](test/cloudplatform/platform.azure.drawio.svg)
  - [GCP: HTTPS load balancer, Cloud Run, Cloud SQL, GCS](test/cloudplatform/platform.google.drawio.svg)
- [cloudplatform/objectstore-kek](test/cloudplatform/objectstore-kek.drawio.svg): the object store and KEK scenarios in the dedicated AWS account, Azure subscription and Google project that the landing zone creates.
- [cloudplatform/workers](test/cloudplatform/workers.drawio.svg): each cloud's dedicated account, its workers identity, and the cluster and deployment stages.
- [cloudplatform/workers-multicloud](test/cloudplatform/workers-multicloud.drawio.svg): the concurrent three-cloud workers suite against one platform scenario, from preflight to verified cleanup.
