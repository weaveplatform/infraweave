# Diagrams

Each diagram is one draw.io source (`.drawio`) with an SVG export (`.drawio.svg`) for each page. An export embeds its page, so it also opens in draw.io for editing.

## Naming

- **Folder:** the scope the diagram describes. `system/` holds views of the whole product. `access/`, `registry/`, `runs/`, `stacks/`, `vcs/` and `workers/` take the name of the `internal/` domain that owns the behaviour. `test/` holds the test architecture, with one subfolder per provisioned test infrastructure (`local-k3s-cluster/`, `hosted-vcs-providers/`, `managed-cloud-platform/`, `bootstrapped-cloud-resources/`).
- **File:** a lowercase, hyphenated subject in the product's vocabulary. The folder already says the scope, so the file name does not repeat it, and no name starts with `infraweave-`. A flow or lifecycle ends in `-flow`. Related diagrams share a prefix, such as `integration-context` and `integration-containers`.
- **One page, one export:** every diagram is a single-page `<name>.drawio` with exactly one export, `<name>.drawio.svg`. A view that needs several pages is several diagrams.
- **Page names** are short titles without numbers.

## System

Integration: every system infraweave talks to, the protocol and which side starts the connection.

- [integration-context](system/integration-context.drawio.svg): infraweave as one system with clients, identity providers, version control, webhook receivers, Slack and Microsoft Teams, worker pools, cloud accounts, upstreams and the cloud platform it runs on. The server fetches each run's source from version control; planned integrations are dashed.
- [integration-containers](system/integration-containers.drawio.svg): the serve and scheduler roles, the listener's surfaces, the scheduler's jobs, PostgreSQL, the platform stores and the worker side, which downloads each run's source archive with a signed GET and holds no Git credential. The scheduler sends webhooks; serve streams events to API clients.

Domains: the domains under `internal/` and the data each one owns.

- [domain-map](system/domain-map.drawio.svg): each domain's responsibility and tables, including registry and schedules, the domains it reads, the ports app binds between domains, and the domain events they exchange through the outbox.
- [data-model](system/data-model.drawio.svg): the tenancy chain and each domain's tables, with their key fields and references, including each cloud's integrations, the registry's modules, providers, versions and test runs, and the event deliveries, notifications and webhooks of the events domain.

- [api-surfaces](system/api-surfaces.drawio.svg): the four surfaces one listener serves, each with its own credentials and contract.

## Access

- [account-deletion-flow](access/account-deletion-flow.drawio.svg): account and organization deletion: the event each domain consumes to purge its rows, and the nightly check.

## Registry

- [version-flow](registry/version-flow.drawio.svg): a module version from versionCreate, versionTrigger or a push through PENDING, the archive job and its delete guard, and the test runs to ACTIVE or FAILED; yank and delete.
- [test-run-flow](registry/test-run-flow.drawio.svg): a test case's TESTING run: its states, no confirmation, the destroy after every apply, skipped dependants, negative cases, and the rule that sets the version's outcome.
- [protocol-flow](registry/protocol-flow.drawio.svg): service discovery, then for modules and for providers the versions list and the download through signed URLs, with the credentials the registry accepts, and last_pulled_at.

## Runs

- [reports-flow](runs/reports-flow.drawio.svg): a claimed run's phase reports and uploads. The bytes go to the object store through signed URLs.
- [specification](runs/specification.drawio.svg): a run's specification at handover: the source archive vcs builds on the first handover, the signed GET URL the specification carries, and the secrets sealed to the pool's key.

## Stacks

- [worker-pools](stacks/worker-pools.drawio.svg): which private worker pools a stack can name, and where the default runner images live.

## VCS

- [events-flow](vcs/events-flow.drawio.svg): a provider's webhook into infraweave, the stored delivery, what each event starts for a stack, what a push starts for a module, and the feedback posted back.
- [run-source-flow](vcs/run-source-flow.drawio.svg): the server fetching a run's commit on its first handover, the archive and its size limit, the signed URL the worker downloads without a Git credential, stack and module archive contents, deletion when the run ends, and the planned VCS agent pool.
- [providers](vcs/providers.drawio.svg): GitHub App, GitLab, Bitbucket Cloud, Bitbucket Data Center, Azure DevOps and raw Git: API authentication, the Git fetch credential, webhook setup and verification, and what each reports.
- [commit-feedback-flow](vcs/commit-feedback-flow.drawio.svg): check and status names, the run state each maps to, the native states per provider, deployments, pull request comments, and what posts nothing.

## Workers

The four worker configurations differ in who runs the workers, where the launcher runs and who creates the pool. Each topology draws the server along the bottom, because every connection starts on the worker's side.

- [Choosing a worker configuration](workers/configuration-choose.drawio.svg): the three questions, the cluster and namespace choice, and cloud access.
- [Private pool on a Docker host](workers/configuration-docker.drawio.svg): the pool token, the launcher and its runner containers.
- [Managed pool on Kubernetes](workers/configuration-managed.drawio.svg): the chart's controller creates the pool with a worker-pool-controller API key.
- [Existing pool on Kubernetes](workers/configuration-existing.drawio.svg): an admin creates the pool, and the controller only binds it.
- [Public pool](workers/configuration-public.drawio.svg): the operator's installation-wide pool, the organizations' waiting runs and the limits it enforces.
- [How a run reaches a cloud](workers/configuration-cloud.drawio.svg): no integration, and the three credential issuing paths: server-assumed, worker-assumed and run OIDC federation, each with the call that reaches the cloud's token service.
- [run-flow](workers/run-flow.drawio.svg): one run on a worker, from the launcher's registration through the assignment, the sealed specification, the phase reports and uploads to the end of its container.
- [pools-across-clouds](workers/pools-across-clouds.drawio.svg): one installation's private pools on EKS, AKS, GKE and a Docker host, each connecting out to the same worker API.

## Test

Diagrams marked target state show the target of the [test harness plan](../implementation/test-harness-plan.md), in its vocabulary, and name parts not yet built; the others show what runs today. The [test strategy](../testing/README.md) describes what runs today.

- [taxonomy](test/taxonomy.drawio.svg): target state: the terms and their values: the test dependency kinds, platform hosting environment, platform capability profile and the named dimensions, the provisioned test infrastructure and the run trigger cadences, with how a run, a file and a job are named.
- [architecture-matrix](test/architecture-matrix.drawio.svg): target state: the test architecture. For unit tests and each kind of acceptance run it shows the cadence and where the tests run, the entry point (`make test` or `infraweave-lab`), the provisioned test infrastructure, the tests and the infraweave under test. It ends with the lifecycle every `infraweave-lab` run shares.
- [architecture-components](test/architecture-components.drawio.svg): target state: the triggers and the one acceptance entry point, `infraweave-lab`, which the Makefile calls; the test code, `infraweave-lab`'s packages, the Terraform roots, and where tests run against the infraweave under test.
- [scheduling-and-selection](test/scheduling-and-selection.drawio.svg): target state: when each test dependency kind runs, by run trigger cadence, with what decides each run overlaid: Go's test cache, the plan's parallel job partition selection, capability profile selection or FIPS rule, a change since the last pass, or always. Above the grid, the selection flow from a change to the coverage gate.
- [terraform-layout](test/terraform-layout.drawio.svg): target state: the `test/terraform` tree: the local Docker services root, the hosted version control provider roots and the per-cloud roots, with the landing zone that every other cloud root applies into.
- [image-build](test/image-build.drawio.svg): target state: the one bake file and its nine targets, what `tools/infraweave-image` adds, and the three publishing workflows.
- [artifact-versions](test/artifact-versions.drawio.svg): target state: for each artifact kind (the release, the server image, the worker image and chart, the runner images and the pinned build and test inputs), the action that starts a version change, the workflow that runs and the version, pin or pull request that results, with what the gate runs on that pull request.
- [local-k3s-cluster/kubernetes-worker-execution](test/local-k3s-cluster/kubernetes-worker-execution.drawio.svg): `local-docker-services` and `local-k3s-cluster` on the CI machine: the Docker services root, the owned k3s cluster and the lifecycle of `kubernetes-worker-execution`.
- [hosted-vcs-providers/version-control-providers](test/hosted-vcs-providers/version-control-providers.drawio.svg): the five version control providers on `local-machine`, their roots, and the webhook paths through the tunnel or the Docker bridge gateway.
- [bootstrapped-cloud-resources/object-storage-and-keys](test/bootstrapped-cloud-resources/object-storage-and-keys.drawio.svg): target state: `object-storage-drivers` and `key-encryption-keys` in the dedicated AWS account, Azure subscription and Google Cloud project that the landing zone creates.

A cloud platform hosting environment is one infraweave behind public HTTPS in a cloud's dedicated account, with worker clusters on all three clouds attached:

- [managed-cloud-platform/hosting-environment-run](test/managed-cloud-platform/hosting-environment-run.drawio.svg): target state: one run from start to verified cleanup: the CI machine, the hosted services, the hosting deployment, the relying parties and the three worker pool clouds.
- [aws: ALB, ECS Fargate, RDS for PostgreSQL, S3](test/managed-cloud-platform/hosting-environment-aws.drawio.svg): target state.
- [azure: Container Apps, PostgreSQL Flexible Server, Blob Storage](test/managed-cloud-platform/hosting-environment-azure.drawio.svg): target state.
- [gcp: HTTPS load balancer, Cloud Run, Cloud SQL, GCS](test/managed-cloud-platform/hosting-environment-gcp.drawio.svg): target state.
- [managed-cloud-platform/cross-cloud-workers](test/managed-cloud-platform/cross-cloud-workers.drawio.svg): target state: each cloud's dedicated account, its workers identity, and the cluster and deployment stages a run applies in all three clouds.
- [managed-cloud-platform/cloud-credential-federation](test/managed-cloud-platform/cloud-credential-federation.drawio.svg): the three credential issuing paths, and the 27 combinations of path, worker pool cloud and cloud deployed into.
- [managed-cloud-platform/cost-safety](test/managed-cloud-platform/cost-safety.drawio.svg): target state: the guards between a cloud run and a bill: approval, preflight's bounds, ownership, teardown with readback, the reaper and the budget alerts.
