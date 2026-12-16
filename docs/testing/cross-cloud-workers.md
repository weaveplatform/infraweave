# cross-cloud-workers

## What it proves

That one infraweave deployment, behind public HTTPS in its hosting
environment's dedicated cloud account, serves real runs on worker pools
in all three clouds at once, whichever cloud hosts it. Each hosting
environment's deployment runs on its own cloud's services:

- **`aws`:** `test/terraform/cloud/aws` (ECS Fargate, RDS for
  PostgreSQL, S3, KMS).
- **`azure`:** `test/terraform/cloud/azure` (Container Apps, PostgreSQL
  Flexible Server, Blob Storage, Key Vault).
- **`gcp`:** `test/terraform/cloud/gcp` (Cloud Run, Cloud SQL, GCS,
  Cloud KMS).

Each attaches an EKS, an AKS and a GKE worker pool, one per worker pool
cloud (`aws`, `azure`, `gcp`). Through the deployed server, a stack in
the run space selects a pool; a registered worker on that cluster claims
the run, which executes in a Pod of its runner image, and its state, logs
and outputs read back through the API. Every pool runs the same
gherkin feature scenarios of `features/workers/cross_cloud_workers.feature`,
concurrently:

- a gherkin feature scenario puts its own organization on the Business
  tier, whose default of three private workers refuses a fourth, then the
  operator API grants it four;
- pools on every cloud, two in one cluster: selection, capacity, account
  and space isolation, and signed initialization; another tenant's run
  never lands on a pool;
- one cloud disrupted: the others continue, and its work stays queued or
  follows loss and recovery, never rerouted; the pool recovers and its
  queued work completes;
- the run under certified FIPS.

The cloud deployment also runs
[`deployed-server-journeys`](deployed-server-journeys.md) and
[`vcs-provider-integration`](vcs-provider-integration.md) for GitHub,
GitLab, Bitbucket Cloud and Azure DevOps, each a capability profile of
its own.

**Kind.** `TestE2E`, on outside infrastructure: the managed clouds.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `aws` | `test/lab/hosting-environments/aws/cross-cloud-workers.yaml` | `managed-cloud-platform` | not built |
| `azure` | `test/lab/hosting-environments/azure/cross-cloud-workers.yaml` | `managed-cloud-platform` | not built |
| `gcp` | `test/lab/hosting-environments/gcp/cross-cloud-workers.yaml` | `managed-cloud-platform` | not built |

The capability profile files and each hosting environment's
`environment.yaml` exist; `infraweave-lab` registers no
`managed-cloud-platform` provisioner yet, so none of them runs.

## Run trigger cadence

`weekly-if-changed`, each run approved once by a maintainer; the weekly
run is skipped when nothing the capability profile covers changed since
its last pass. `pre-release` and `manual-dispatch` always run.

### Before a release

A maintainer dispatches the cloud hosting environments' capability
profiles on `main`. Each run posts the commit status
`cloud/<capability profile>` on the commit it tested: `success` when it
passed, `failure` otherwise. The `release-check` job, which
`Quality gate` needs, acts only on release-please's pull request: it
passes when the pull request changes only release-please's files and its
base commit carries `success` for every cloud capability profile, and
otherwise fails, naming the ones missing. A pull request that merges
first moves the base, and the capability profiles run again on the new
one.

## Selection

| Run trigger cadence | What runs |
|---|---|
| `pull-request` | never: pull requests run [`kubernetes-worker-execution`](kubernetes-worker-execution.md) on k3s |
| `main-publish`, `nightly-if-changed` | nothing |
| `weekly-if-changed`, `pre-release`, `manual-dispatch` | `aws/cross-cloud-workers`, `azure/cross-cloud-workers` and `gcp/cross-cloud-workers` |

The `cross-cloud-workers` tag group of the gherkin placement places the
`@cross-cloud-workers` gherkin feature scenarios before the
parallel job partitions, so no pull request runs them.

## Provisioned test infrastructure and prerequisites

[`managed-cloud-platform`](provisioned-test-infrastructure.md#managed-cloud-platform),
which applies the roots of the hosting environment's `environment.yaml`
in order: `test/terraform/local-docker-services` for the runner's
services, the hosting environment's `test/terraform/cloud/<cloud>`
deployment, then each worker pool cloud's
`test/terraform/cloud/workers/<cloud>/cluster` and `deployment` roots.
The capability profile file names none of them. The bounds in
`environment.yaml` cap what a reviewer approves before billable
provisioning, and
`TestUnitCloudHostingEnvironmentsKeepTheApprovedBounds` pins them:

| Bound | Value |
|---|---|
| `parallelism` | 3 |
| `ttlMinutes` | 300 |
| `vcpus` | 16 |
| `poolCapacity` | 4 |
| `provisionSeconds` | 3600 |
| `readinessSeconds` | 1200 |
| `cleanupSeconds` | 1800 |

The one-time roots it depends on come from [bootstrap](bootstrap.md).
Nothing is optional: every cloud is required.

## Entry point

```sh
infraweave-lab run --hosting-environment aws --capability-profile cross-cloud-workers --fips
infraweave-lab run --hosting-environment azure --capability-profile cross-cloud-workers --fips
infraweave-lab run --hosting-environment gcp --capability-profile cross-cloud-workers --fips
```

None of these is runnable yet, and no Make target or CI job calls them.

Preflight checks, in every cloud, the committed roots and lock files,
the private inputs, that the credentials resolve to the inputs' account,
the quota (16 vCPUs), any existing cluster, the run-state role's access
to `runs/` and that the zone resolves, before anything is provisioned.

## System under test

The cloud deployment at its public URL, onboarded through the public API,
with the EKS, AKS and GKE pools attached concurrently under one owner.
Onboarding alone signs in through the runner's Dex, over the tunnel: it
signs the test user in, as a customer would, creates the organization,
the account and one run space, and writes the tenants' key files.
Gherkin feature scenarios authenticate with those key files only and
create everything in the run space, which `{space}` names. The capability
profile's target is `process` in its file; its gherkin feature scenarios
carry `@target:deployed @cross-cloud-workers` and run through
`TestE2EFeatures`.

## Evidence

Redacted evidence only leaves the runner, after cleanup readback: each
run's ID, pool, worker and cluster, the organization, account and run
space IDs onboarding created, Cucumber counts, cloud resource inventories
and post-destroy absence checks, and the review, result and cleanup
records, at exact revisions and image and chart pins, with account,
tenant, subscription and project IDs replaced by names. Journals, inputs
and state stay private.

Before destroying anything, the run copies `GOCOVERDIR` out of the
server's containers and the workers' Pods. That coverage merges into
`main`'s coverage baseline.

## Cleanup and readback

Every exit path, per cloud and in parallel, copies out coverage, then
destroys `deployment/`, then `cluster/`, then reads back by owner tag or
label that nothing owned remains; the hosting environment's deployment
goes last. A cancelled, failed or lost run's cleanup resumes on a fresh
runner from its state and journal under `runs/`, and both are deleted
once readback finds nothing left. Every taggable resource carries
`io.infraweave.lab.owner` and `io.infraweave.lab.expires-at`. <!-- vocabulary:allow -->

## Pass, skip and fail rules

- Pass: every pool, on every cloud, executes a nonzero number of real
  gherkin feature scenarios concurrently through the deployed server,
  every step passes, and cleanup readback is clean. Local k3s or
  sequential single-cloud runs never stand in.
- Fail: a missing secret, credential or quota fails preflight; any failed
  step or cleanup fails the run.
- Skip: none; a missing prerequisite fails.
- A failure never blocks a merge.

## Cost and approval

Billable: the hosting environment's cloud deployment and three clusters,
one per cloud, for up to 300 minutes per run (`ttlMinutes`); the job
allows 330, so cleanup finishes after the TTL. The required reviewers of
the GitHub environment `managed-cloud-platform` approve each run once.

## Owning tickets

- CLOUD-15 ([#1258](https://github.com/weaveplatform/infraweave/issues/1258)):
  `managed-cloud-platform` registered and run on the fake provider in
  the pull-request gate.
- CLOUD-16 ([#1259](https://github.com/weaveplatform/infraweave/issues/1259)):
  a whole hosting environment on one deployment.
- CLOUD-18a ([#1261](https://github.com/weaveplatform/infraweave/issues/1261)) to
  CLOUD-18d ([#1265](https://github.com/weaveplatform/infraweave/issues/1265)):
  the worker grant, two pools in one cluster, concurrent runs on three
  clouds, and a disrupted cloud's work never rerouted, under certified
  FIPS.
- CLOUD-22a ([#1275](https://github.com/weaveplatform/infraweave/issues/1275)):
  each capability profile reported as a commit status.
- CLOUD-23 ([#1277](https://github.com/weaveplatform/infraweave/issues/1277)),
  CLOUD-24 ([#1278](https://github.com/weaveplatform/infraweave/issues/1278)),
  CLOUD-25 ([#1279](https://github.com/weaveplatform/infraweave/issues/1279)):
  the `aws`, `azure` and `gcp` hosting environments run live.
- CLOUD-26 ([#1280](https://github.com/weaveplatform/infraweave/issues/1280)):
  the release check reads the cloud results.
