# Diagrams

Each diagram is a draw.io source (`.drawio`) with its SVG export (`.drawio.svg`), which embeds the diagram and opens in draw.io for editing.

## Product

- [integration-architecture](integration-architecture.drawio): every system infraweave talks to, the protocol and which side starts the connection; two pages, each also on its own:
  - [System context](integration-context.drawio.svg) ([source](integration-context.drawio)): infraweave as one system with clients, identity providers, version control, worker pools, cloud accounts, upstreams and the cloud platform it runs on; planned integrations are dashed
  - [Containers](integration-containers.drawio.svg) ([source](integration-containers.drawio)): the serve and scheduler roles, the listener's surfaces, the scheduler's jobs, PostgreSQL, the platform stores and the worker side
  - [Both pages](integration-architecture-2-page.drawio.svg)
- [domain-architecture](domain-architecture.drawio): the domains under `internal/` and the data each one owns; two pages, each also on its own:
  - [Domain map](domain-map.drawio.svg) ([source](domain-map.drawio)): each domain's responsibility, tables, the domains it reads, the ports app binds between domains and the domain events they exchange through the outbox
  - [Data model](domain-data-model.drawio.svg) ([source](domain-data-model.drawio)): the tenancy chain and each domain's tables with their key fields and references
  - [Both pages](domain-architecture-2-page.drawio.svg)
- [account-deletion](account-deletion.drawio.svg): account and organization deletion: the event each domain consumes to purge its rows, and the nightly check.
- [api-surfaces](api-surfaces.drawio.svg): the four surfaces one listener serves, each with its own credentials and contract.
- [run-reports](run-reports.drawio.svg): a claimed run's phase reports and uploads, with bytes going to the object store through signed URLs.
- [run-specification](run-specification.drawio.svg): a run's specification at handover, with its secrets sealed to the pool's key.
- [stack-worker-pools](stack-worker-pools.drawio.svg): which private worker pools a stack can name, and where default runner images live.
- [worker-configurations](worker-configurations.drawio): the four worker configurations, chosen by who runs the workers, where the launcher runs and who creates the pool; one page each:
  - [Choosing a worker configuration](worker-configurations-choose.drawio.svg): the three questions, the cluster and namespace choice, and cloud access
  - [Private pool on a Docker host](worker-configurations-docker.drawio.svg): the pool token, the launcher and its runner containers
  - [Managed pool on Kubernetes](worker-configurations-managed.drawio.svg): the chart's controller creates the pool with a worker-pool-controller API key
  - [Existing pool on Kubernetes](worker-configurations-existing.drawio.svg): an admin creates the pool; the controller only binds it
  - [Public pool](worker-configurations-public.drawio.svg): the operator's installation-wide pool and the limits it enforces
  - [How a run reaches a cloud](worker-configurations-cloud.drawio.svg): no integration, server-assumed, worker-assumed and run OIDC federation

## Test infrastructure

- [test-infrastructure-overview](test-infrastructure-overview.drawio.svg) ([source](test-infrastructure-overview.drawio)): the test architecture's components. It shows the triggers, the two entry points (the Makefile and `infraweave-lab`), the test code and `infraweave-lab`'s packages, the Terraform roots, and where tests run against the infraweave under test. It complements infraweave-lab-test-architecture, which walks each kind of test from trigger to target.
- [test-terraform-layout](test-terraform-layout.drawio.svg): the `test/terraform` tree in its target state: the `dockerservices` root, the VCS labs and the per-cloud roots under `platform/`, with the landing zone every other cloud root applies into. `infraweave-lab` applies every per-run root, and its suites are defined in `test/lab/suites`.
- [lab-platform-kubernetes](lab-platform-kubernetes.drawio.svg): the local platform lab and the k3s lab on a runner, with the batch lifecycle.
- [vcs-labs](vcs-labs.drawio.svg): the five VCS providers, their roots and the webhook paths through the tunnel or the Docker bridge gateway, as `infraweave-lab run vcs` runs them in the target state.
- [cloud-objectstore-kek](cloud-objectstore-kek.drawio.svg): the object store and KEK scenarios in the dedicated AWS account, Azure subscription and Google project that the landing zone creates.
- [cloud-platform](cloud-platform.drawio): the platform scenario, one infraweave platform behind public HTTPS in a cloud's dedicated account, with worker clusters on all three clouds attached; one page per cloud:
  - [AWS: ALB, ECS Fargate, RDS for PostgreSQL, S3](cloud-platform-aws.drawio.svg)
  - [Azure: Container Apps, PostgreSQL Flexible Server, Blob Storage](cloud-platform-azure.drawio.svg)
  - [GCP: HTTPS load balancer, Cloud Run, Cloud SQL, GCS](cloud-platform-google.drawio.svg)
- [managed-cloud-workers](managed-cloud-workers.drawio.svg): the dedicated account per cloud, its workers identity and the cluster and deployment stages.
- [multicloud-worker-batch](multicloud-worker-batch.drawio.svg): the concurrent three-cloud worker batch against one platform scenario, from preflight to verified cleanup.
- [infraweave-lab-test-architecture](infraweave-lab-test-architecture.drawio.svg): the target test architecture. For unit tests and each kind of acceptance run (process target, local platforms, live VCS providers, managed clouds) it shows the trigger and where the tests run, the entry point (`make test` or `infraweave-lab`), what the run deploys, what kind of tests run and the infraweave under test, followed by the lifecycle every `infraweave-lab` run shares.
