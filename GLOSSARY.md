# infraweave

infraweave is self-hosted infrastructure orchestration that offers Spacelift's capabilities behind its own REST API. This glossary is infraweave's own language. Spacelift's terms, in Spacelift's sense, are in the [research glossary](docs/research/reference/glossary.md).

## Language

### Tenancy

**Installation**:
One deployment of infraweave, run by an operator and hosting one or more organizations.
_Avoid_: instance, cluster, environment

**Root**:
The installation's top node, which holds organizations and nothing else.
_Avoid_: root space, global space

**Organization**:
A customer's agreement with an installation: one tier, pooled limits and one set of members, covering one or more accounts.
_Avoid_: group, enterprise, tenant

**Account**:
A separate business entity within an organization, with its own spaces, stacks and data, which no other account can see.
_Avoid_: tenant, workspace, sub-organization

**Top space**:
The space at the head of an account's tree, addressed by the account's slug.
_Avoid_: root space, root

**Account admin**:
A member who administers an account, holding the space-admin role on its top space.
_Avoid_: root admin, owner

**Account limit**:
A limit an organization admin sets for one account below the organization's pooled limit.
_Avoid_: cap, quota, sub-limit

**Break-glass admin**:
An organization's emergency sign-in, whose credential only the operator sets, used when no identity provider works.
_Avoid_: root user, superuser

**Member**:
A person in an organization, signed in through the organization's identity providers and holding roles per account.
_Avoid_: account user, login

**Operator**:
The person or team that runs an installation and manages its organizations.
_Avoid_: admin, superuser

### Scope

**Capability parity**:
Offering everything Spacelift lets a user do, with Spacelift as the reference foundation rather than an interface to copy.
_Avoid_: compatibility, clone, port

**Superseded interface**:
A Spacelift interface that a newer one replaces, with evidence, so infraweave offers only the newer one.
_Avoid_: deprecated feature, legacy feature

**Feature**:
An entry in infraweave's feature catalogue: a capability, an option or a limit. Every feature carries a tier, and an operator can switch any feature off.
_Avoid_: edition, add-on, flag

**Capability**:
A feature that gates a set of operations, such as drift detection or targeted replan.
_Avoid_: module, product area

**Option**:
A feature that gates one value or mode inside an operation, such as aggregated VCS checks.
_Avoid_: setting, toggle

**Limit**:
A feature that is a quantity, such as seats or private workers.
_Avoid_: quota, cap

**Tier**:
A named set of features and limits. Tiers are data, not an ordered ladder.
_Avoid_: edition, plan, SKU

**Grant**:
A feature or limit given to one organization on top of its tier.
_Avoid_: add-on, override

**Entitlement**:
What an organization may use: its tier plus its grants, minus the features an operator has switched off.
_Avoid_: licence, access

**Billing**:
The feature that turns entitlement enforcement on. While it is off, every organization behaves as Enterprise.
_Avoid_: licensing, paywall

### Structure and processes

**Domain**:
A business area of infraweave, such as runs, policies or the registry, that owns its data and is reached by other domains only through its published interface.
_Avoid_: module, component, service

**Process mode**:
One way of running the single `infraweave` binary, such as `serve`, `scheduler`, `launcher` or `all`.
_Avoid_: role, service, component

**Scheduler**:
The process mode that consumes the work queue and fires schedules.
_Avoid_: drain, cron

**Launcher**:
The process mode that registers a pool's workers and starts their run containers.
_Avoid_: worker (for the process)

**Runner**:
The program that executes a run's phases inside the run container.
_Avoid_: worker binary, executor

### Execution

**Worker**:
A logical executor in a worker pool that runs one run at a time.
_Avoid_: agent, runner, launcher

**Worker pool**:
A group of workers in a space that takes the runs of the stacks assigned to it.
_Avoid_: runner pool, agent pool (a Flows term)

**Private worker pool**:
A worker pool whose workers run on the customer's own hosts, holding a key that never leaves them.
_Avoid_: self-hosted pool

**Public worker pool**:
The worker pool an operator runs for every organization of an installation.
_Avoid_: shared pool, managed pool

**Pool CA**:
The installation's certificate authority that signs every private worker pool's certificate.
_Avoid_: root CA

**Pool token**:
The credential a launcher is given once when its pool is created, naming the pool, the installation and the pool's certificate.
_Avoid_: worker token, API key

**Run specification**:
Everything a worker needs to execute one run, with its secret part readable only by the pool's key holder.
_Avoid_: job, payload, manifest

**Handover**:
The interval between a worker claiming a run and the run reporting that it has started.
_Avoid_: preparation, dispatch

**Drained worker**:
A worker that finishes its current run and takes no new one.
_Avoid_: paused worker, cordoned worker

**Cycle**:
Asking every worker of a pool to exit once its current run ends.
_Avoid_: recycle, restart

**Reset**:
Replacing a pool's certificate so that its existing workers are refused.
_Avoid_: rotate, revoke

**Offline worker**:
A worker that has stopped sending heartbeats for long enough that it receives no new work.
_Avoid_: dead worker, lost worker

**Lost run**:
A run that fails because its worker stayed offline past the installation's tolerance, which is the same for every pool.
_Avoid_: orphaned run, zombie run

**Phase**:
One state of a run in which its worker does a step of the work, such as initializing, planning or applying.
_Avoid_: stage, step

**Hook**:
A command a stack or context runs before or after a phase, in the same shell session as the phase.
_Avoid_: script, plugin

**Run workspace**:
The directory a run works in: its commit's files, or a local preview's upload, and what its tool writes there. It is saved encrypted while the run waits for confirmation.
_Avoid_: workspace, which is a state workspace; working directory

**Local preview**:
A proposed run on code uploaded from a developer's machine rather than a commit.
_Avoid_: dry run, local run

**Workflow file**:
A file in a stack's project root whose command templates replace the tool's commands, one for each command a run may need.
_Avoid_: custom workflow, workflow tool, which is the stack setting that requires one

**Runner image**:
The container image a run's container starts from, which brings the shell and tools hooks use but not Terraform or OpenTofu.
_Avoid_: worker image, base image

**Masking**:
Replacing a secret's value with five asterisks in a run's log before the line leaves the run's container.
_Avoid_: redaction, scrubbing

**Log chunk**:
A piece of a run's masked log, stored as the run writes it, so readers follow the log while the run runs.
_Avoid_: log page, log batch

**Compacted log**:
One state's whole log, stored as a single file once the run has left that state.
_Avoid_: log archive, full log

**Plan delta**:
The counts of resources a plan adds, changes, deletes, imports, moves and forgets, and whether any output changes.
_Avoid_: diff, plan summary

**Action invocation**:
A provider-defined operation a plan proposes to invoke, distinct from creating, updating or deleting a resource.
_Avoid_: resource change, hook

**Deferred resource change**:
A proposed resource change that remains incomplete while a planning prerequisite is unknown or unavailable.
_Avoid_: postponed apply, ignored change

**Task**:
A run that performs one command a user gives on a stack, after initializing it, and holds the stack's lock while it does.
_Avoid_: job, ad hoc run

**Destroy run**:
A run that plans the destroy of every resource a stack manages, under the stack's plan policies, then destroys them; triggering one leaves the stack disabled when it finishes, and deleting a stack with its resources creates one, after which the stack goes.
_Avoid_: teardown, delete run

**Targeted replan**:
Planning an unconfirmed run again against chosen resource addresses only, after which it waits for confirmation again.
_Avoid_: partial plan, retarget

**Stop request**:
A user's request that a run's current command end early, reaching the run as an interrupt through its worker; a kill follows only when a stop did not end it.
_Avoid_: cancel, which ends a run that has not started

**`infraweave-issued-oidc-token`**:
The credential issuing path in which the run presents the deployment's OIDC federation token to the cloud's own token service; infraweave stores no cloud credential.
_Avoid_: OIDC mode, run OIDC

**`server-assumed-cloud-role`**:
The credential issuing path in which the server obtains the credential as the installation's identity and hands it to the run: into AWS, an AWS integration's role assumed at STS; into Azure, an Azure integration of credential type `CLIENT_SECRET`, whose application's secret the server holds sealed; into Google Cloud, a token minted for the stack's dedicated service account.
_Avoid_: server-side assumption, native integration

**`worker-assumed-cloud-role`**:
The credential issuing path in which the stack's private worker obtains the credential as its pool's identity: into AWS, an AWS integration with `generateCredentialsInWorker`; into Azure, an Azure integration of credential type `WORKER_IDENTITY`; into Google Cloud, a Google Cloud integration with `generateCredentialsInWorker`.
_Avoid_: assume role on worker, worker-side assumption

**Google Cloud integration**:
A stack's own integration with Google Cloud (`stackIntegrationGcpCreate`); deprecated in favour of the OIDC federation token, and served.
_Avoid_: GCP service account, GCP integration, google integration

**Run timer**:
A rule that ends a run nobody moves after a fixed time in a state or since its creation.
_Avoid_: expiry, timeout, which is the launcher's limit on a running container

**Stack output**:
A value the stack's last successful apply output, kept sealed and shown by name, with its value hidden when it is sensitive.
_Avoid_: export, result

**CPU profile**:
A record of where the tool spent its processor time during one state of a run, which a user downloads.
_Avoid_: trace, metrics

### State

**Managed state**:
A stack's Terraform or OpenTofu state kept by infraweave, rather than in a backend the stack's code declares.
_Avoid_: remote state, state file

**State backend**:
Where a run's Terraform or OpenTofu reads, locks and writes its stack's managed state.
_Avoid_: state server

**Workspace**:
One separately locked and versioned state of a stack: its default state, which a stack with managed state has from its creation, or one Terragrunt unit's. The API names it a Tofu workspace.
_Avoid_: Terraform workspace, which is a CLI feature infraweave does not use

**State version**:
One stored copy of a workspace's state, never changed once written; the newest is the current version.
_Avoid_: state revision, snapshot

**State lock**:
A run's claim on a workspace while it reads or changes state: shared while it plans, so plans run side by side, and exclusive while it applies.
_Avoid_: stack lock, which is a person's hold on the whole stack

**Force-unlock**:
Releasing every lock on a workspace at once, which only a run that could take the exclusive lock may do, and which the audit trail records.
_Avoid_: unlock

**Workspace unlock**:
A person's release of every lock on one workspace, or on each of a stack's, which needs `STACK_WORKSPACE_UNLOCK` and which the audit trail records; the run whose lock goes is refused its next write and its own release of the lock.
_Avoid_: force-unlock, which a run sends through the state backend

### Access

**Role**:
A named set of permissions granted to an identity in a space.
_Avoid_: process role, permission set

### Version control

**Delivery**:
One webhook request a VCS provider sent, retained before it is acknowledged.
_Avoid_: event, which records something that happened in infraweave

**Commit check**:
A run's state as its VCS provider shows it on a commit.
_Avoid_: status, build

**Ignored trigger**:
A tracked-branch or tag push that created no run on a stack, with its reason.
_Avoid_: skipped run, which would imply a run exists

### Registry

**Module**:
A versioned, reusable infrastructure package published to infraweave's module registry.
_Avoid_: using "module" for a domain

### Clients

**SDK**:
infraweave's client library for its REST API, on which every infraweave client is built.
_Avoid_: API client, bindings

**Provider**:
infraweave's Terraform and OpenTofu provider, covering Deploy and Flows.
_Avoid_: plugin

**Console**:
infraweave's web user interface.
_Avoid_: UI, dashboard, frontend, web app

### Languages

**Expression**:
A typed formula a user writes to read and shape data, evaluated by infraweave's own code rather than by code the user supplies.
_Avoid_: script, code, JavaScript

**Text template**:
A string with embedded expressions, rendered into text.
_Avoid_: Go template, interpolation string

**Policy**:
A Rego program that decides whether, or how, an action proceeds.
_Avoid_: rule, guard

**Policy language version**:
The Rego dialect a policy declares, determining the syntax and meaning of its rules.
_Avoid_: OPA version

**Policy runtime version**:
The reported version of the policy evaluator, separate from each policy's declared language version.
_Avoid_: policy dialect

**Infrastructure code**:
Code that runs on workers or agents: hooks, tasks, the IaC itself and Flows app code.
_Avoid_: script, expression

### Deploy and Flows

**Deploy**:
infraweave's infrastructure orchestration: stacks, runs, policies, state and the services around them.
_Avoid_: core, platform

**Flows**:
infraweave's event-driven automation, built on the same events as Deploy from the start.
_Avoid_: workflows, pipelines, automations

**Event**:
A record that something happened in infraweave; Deploy and Flows share one event model.
_Avoid_: message, notification

**Flows app**:
A packaged extension that contributes blocks to flows.
_Avoid_: plugin, integration

**Flows agent**:
The process mode that runs Flows apps for an agent pool.
_Avoid_: runtime, worker

### Policy evidence

**Policy receipt**:
The committed record of a policy's decision about a run.
_Avoid_: policy sample, policy log

**Policy flag**:
A value a policy gives a run, visible while at least one policy owns it.
_Avoid_: label, annotation

**Policy sample**:
A private record of one evaluation's input, policy and result.
_Avoid_: receipt, input capture

**Policy input capture**:
The newest sanitized example input for a space and policy kind.
_Avoid_: sample, receipt

**Authorization scheme**:
An account's active strategy for admitting members and granting access.
_Avoid_: authentication strategy, identity provider

**Plan sanitization**:
Replacing applicable plan value strings with comparable hashes before the plan
is made available to server-side policy evaluation.
_Avoid_: encryption, log masking

### Testing

In test vocabulary, "platform" means only the infraweave under test.

**Test dependency kind**:
What a go test function needs in order to run, carried by its name prefix: `TestUnit` needs nothing outside the test process, `TestAcc` needs only Docker on the machine, and `TestE2E` needs provisioned or live infrastructure and fails, never skips, when a prerequisite is missing.
_Avoid_: test type, test level, test tier

**Platform hosting environment**:
Where the infraweave under test is hosted for a run: `local-machine`, `aws`, `azure` or `gcp`.
_Avoid_: platform, target, lab, cloud platform, google

**Platform capability profile**:
One capability of infraweave proven on one platform hosting environment. It has one YAML file under `test/lab/hosting-environments/<hosting-environment>/`, one page under `docs/testing/` and one result.
_Avoid_: suite, lab suite, scenario, capability scenario, platform capability scenario, platform scenario, lab, batch, cell, case

**Worker pool cloud**:
The cloud a worker pool's cluster runs in during a run: `aws`, `azure` or `gcp`.
_Avoid_: pool provider, clouds

**Version control provider**:
The provider a run tests against: `github`, `gitlab`, `bitbucket-cloud`, `bitbucket-data-center` or `azure-devops`.
_Avoid_: VCS lab, provider, bitbucket-dc

**Chat service**:
The service a run posts to and reads back in a chat integration proof: `slack` or `teams`.
_Avoid_: chat provider, messenger, chat platform

**Credential issuing path**:
How a run comes to hold a cloud credential, named by whose identity the cloud trusts: `infraweave-issued-oidc-token`, `server-assumed-cloud-role` or `worker-assumed-cloud-role`.
_Avoid_: federation mode, auth path, auth mode, credential model

**Relying party**:
What a run deploys into in a federation proof: a readable value and the principal or scope that may read it.
_Avoid_: target, consumer

**Run deploys into cloud**:
The cloud whose role a run ends up holding: `aws`, `azure` or `gcp`.
_Avoid_: target cloud, destination cloud

**Provisioned test infrastructure**:
What `infraweave-lab` stands up before tests run: `local-testcontainers`, `local-docker-services`, `local-k3s-cluster`, `hosted-vcs-providers`, `hosted-chat-services`, `managed-cloud-platform` or `bootstrapped-cloud-resources`.
_Avoid_: platform, lab platform, substrate, containers, dockerservices, kubecluster

**Run trigger cadence**:
What started a run: `developer-machine`, `pull-request`, `main-publish`, `nightly-if-changed`, `weekly-if-changed`, `pre-release` or `manual-dispatch`.
_Avoid_: schedule, nightly, weekly

**Parallel job partition**:
A split of one platform capability profile across CI jobs. It exists only in CI and has no meaning for what is proven.
_Avoid_: partition, shard, suite

<!-- vocabulary:off -->
**Lab**:
The tool `infraweave-lab` and its data under `test/lab`, and nothing else.
_Avoid_: lab for a run, a deployment, a workflow, a provider's repositories or a cloud account
<!-- vocabulary:on -->

**Gherkin feature scenario**:
One `Scenario:` or `Example:` block, or one row of a `Scenario Outline`, of a feature file under `test/acceptance/features`. It is the only meaning of the word "scenario". <!-- vocabulary:allow -->
_Avoid_: scenario on its own, test scenario, gherkin test scenario, case, test

**Go test function**:
One top-level `Test…` function of a `_test.go` file.
_Avoid_: test, case, suite
