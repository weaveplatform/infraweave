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

Each attaches four worker pools of one slot each: pools A and B in one
EKS cluster under one worker controller, pool C on AKS and pool D on GKE,
one cluster per worker pool cloud (`aws`, `azure`, `gcp`). Through the
deployed server, a stack in the run space selects a pool; a registered
worker on that cluster claims the run, which executes in a Pod of its
runner image, and its state reads back through the API.
`features/workers/cross_cloud_workers.feature` holds these
gherkin feature scenarios:

- the worker pool API under the control plane: a pool created and
  removed, denied to a space reader, and a malformed certificate request
  refused;
- **Four private workers register under a grant of four, and a fifth is
  refused:** pools A to D each read one connected worker, and a fifth
  worker, registered from the test process into a pool of its own, is
  refused `limit-reached` at 4;
- **An organization at the Business default admits three private workers
  and refuses a fourth:** in the organization of the `businessAdmin` key,
  on the Business tier with no grant, which shows that the grant is what
  admits the fourth worker of the run's organization;
- **Two pools in one cluster each run only their own space's stack:** a
  stack in each of two spaces, bound to pool A and to pool B, runs on its
  own pool, and another account's stack cannot name pool A;
- **Runs on Amazon EKS, Azure AKS and Google Cloud GKE finish at the same
  time:** a run on each of the four pools, all in progress at one moment,
  each on its own pool;
- **A run on the `<cloud>` pool plans and applies:** one example for each
  worker pool cloud;
- **Work for a stopped `<cloud>` pool waits and is never rerouted, then
  finishes once the pool returns:** one example for each worker pool
  cloud, each with another cloud's pool beside it. See
  [Disruption](#disruption).

A gherkin feature scenario names its worker pool cloud with the tag
`@worker-pool-cloud:aws`, `:azure` or `:gcp`, or `:all` when it attaches
the pools of every cloud; the three pool API ones name none.
`--worker-pool-cloud <cloud>` narrows the run's tag expression to those
of the clouds it names, and a value the hosting environment's
`workerPoolClouds` does not list is refused before provisioning.

The manifest's workers entry names each pool by its `WorkerPool`
resource and holds the pools' capacity together. The step that attaches
a pool reads the pool's ID from the resource's `status.poolID` through
the entry's kubeconfig. Placement is read from the cluster, since
neither the Run API nor Spacelift's names a run's worker or pool: from
attachment on, the step watches the pool's `workers.workers.infraweave.io`
resources, whose `status.assignment.runID` names the run a Worker holds
while the run is active, and `the run … ran on a worker of the pool …`
fails unless a Worker of that pool, and of no other attached pool, was
assigned the run.

Onboarding grants the run's organization `private-workers` equal to the
attached pools' capacity together, 4, and onboards the Business
organization beside it.

The cloud deployment also runs
[`deployed-server-journeys`](deployed-server-journeys.md) and
[`vcs-provider-integration`](vcs-provider-integration.md) for GitHub,
GitLab, Bitbucket Cloud and Azure DevOps, each a capability profile of
its own.

**Kind.** `TestE2E`, on outside infrastructure: the managed clouds.

## Disruption

The disruption is a stopped worker controller. `the worker controller of
the worker pool cloud … is stopped` records the replica count of every
Deployment in that cloud's workers namespace, which holds only the run's
controller, scales them all to zero with `kubectl`, through the workers
entry's kubeconfig, and waits until no controller Pod remains. `… is
started again` restores the recorded counts and waits for each
Deployment to be `Available`, and an `After` hook does the same for a
controller a gherkin feature scenario leaves stopped, whether it passed
or failed.

With the controller stopped, a run on the other cloud's pool finishes on
that pool, and `the run … stays unclaimed with no worker for 120 seconds`
reads the stopped pool's run every second: each read must answer
`QUEUED` or `READY`, the states of a run no worker has claimed, and no
attached pool's Worker may be seen assigned it. The pools' watches read
each cluster's API server, so they keep reading while a controller is at
zero. Once the controller is back, the run finishes on its own pool, and
`ran on a worker of the pool` fails had any Worker of the other pool held
it: the work is never rerouted.

120 seconds is the proof's window, not a product bound: nothing in the
product moves a run to another pool at any age. The controller stays
stopped well under the hour after which the server deletes workers that
stopped polling, so the restarted controller resumes its workers from
each `Worker` resource's assignment rather than registering new ones,
which the grant of 4 would refuse.

## FIPS

`--fips` deploys the server and every worker controller under FIPS 140-3
mode `only` on the certified Go Cryptographic Module, and proves it. It
sets `fips140 = "only"` in the hosting root, which sets the server
container's `GODEBUG=fips140=only`, and in each worker pool deployment
root, which sets the chart's `controller.fips140`. The capability
profiles' `go test` runs with `GOFIPS140=certified` and
`GODEBUG=fips140=only`, and records the module its binary reports in
`fips-test-binary.json` in its evidence; Terraform, `kubectl` and the
clouds' CLIs run without either setting, since `fips140=only` refuses the
MD5 Terraform's S3 backend computes.

After the capability profiles and before teardown, the run writes
`evidence/fips.json`, one `{process, cloud, mode, module}` entry for each
`server starting` line in the server's log, which the hosting cloud's log
service keeps (CloudWatch Logs, the Container Apps environment's Log
Analytics workspace, Cloud Logging), and for each worker controller Pod's
`worker controller starting` line, read with `kubectl logs`. The run
fails, naming the process, when the server or a controller logs no start
line, a mode is not `only`, or a module is `latest`, the uncertified
snapshot, or differs from the test binary's.

## Hosting environments

| Hosting environment | Capability profile file | Provisioned test infrastructure | Status |
|---|---|---|---|
| `aws` | `test/lab/hosting-environments/aws/cross-cloud-workers.yaml` | `managed-cloud-platform` | runs: the `aws · managed-cloud-platform` job of `cloud-hosting-environments.yml`; proven live ([run 52019751263](https://github.com/weaveplatform/infraweave/actions/runs/52019751263), 2026-12-27) |
| `azure` | `test/lab/hosting-environments/azure/cross-cloud-workers.yaml` | `managed-cloud-platform` | runs: the `azure · managed-cloud-platform` job of `cloud-hosting-environments.yml`; proven live ([run 52707675821](https://github.com/weaveplatform/infraweave/actions/runs/52707675821), 2026-12-30) |
| `gcp` | `test/lab/hosting-environments/gcp/cross-cloud-workers.yaml` | `managed-cloud-platform` | runs: the `gcp · managed-cloud-platform` job of `cloud-hosting-environments.yml`; no passing live run |

Each hosting environment's `environment.yaml` lists the capability
profile under its managed cloud platform, which runs it beside the
hosting environment's other capability profiles on one deployment.

## Run trigger cadence

`weekly-if-changed`, in the `<cloud> · managed-cloud-platform` job of
`cloud-hosting-environments.yml`, approved by a maintainer in the GitHub
environment `managed-cloud-platform`: the three hosting environments' jobs
wait for their reviews together, so one dialog approves them together
or each alone, and they then run at the same time, each on its own
hosting environment's test GitHub App and in its own concurrency group,
`cloud-<hosting environment>-managed-cloud-platform`, so two runs of one
hosting environment never overlap. The weekly run is skipped when nothing
the capability profile covers changed since its last `success` commit
status `cloud/<hosting environment>/cross-cloud-workers`; `pre-release`
and `manual-dispatch` always run. A run from a `cloud-run/*` branch runs
the same way and posts no status, publishes no `-cover` image and writes
no baseline or selection map.

### Before a release

A maintainer dispatches `cloud-hosting-environments.yml` on `main` with
`cadence=pre-release`, which deploys the release pins and collects no
coverage. Each run posts the commit status
`cloud/<hosting environment>/<capability profile>` on the commit it tested: `success` when it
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
| `cleanupSeconds` | 3000 |

The one-time roots it depends on come from [bootstrap](bootstrap.md).
Nothing is optional: every cloud is required.

## Entry point

```sh
infraweave-lab run --hosting-environment aws --capability-profile cross-cloud-workers --fips
infraweave-lab run --hosting-environment azure --capability-profile cross-cloud-workers --fips
infraweave-lab run --hosting-environment gcp --capability-profile cross-cloud-workers --fips
```

`--worker-pool-cloud gcp`, repeated or comma separated, runs only the
gherkin feature scenarios of the worker pool clouds it names.

None of these is runnable yet, and no Make target or CI job calls them.

Preflight checks, in every cloud, the committed roots and lock files,
the private inputs, that the credentials resolve to the inputs' account,
the quota (16 vCPUs, 4 on aws), any existing cluster, the run-state role's access
to `runs/` and that the zone is delegated: Cloudflare's and Google's
DNS-over-HTTPS resolvers each answer name servers for it, never the
runner's own resolver, before anything is provisioned.

## System under test

The cloud deployment at its public URL, onboarded through the public API,
with the EKS, AKS and GKE pools attached concurrently under one owner.
Onboarding alone signs in through the deployment's Dex: it
signs the test user in, as a customer would, creates the organization,
the account and one run space, and writes the tenants' key files.
Gherkin feature scenarios authenticate with those key files only and
create everything in the run space, which `{space}` names. The capability
profile's target is `deployed` in its file; its gherkin feature scenarios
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

Each run whose placement a gherkin feature scenario reads is listed in
`evidence/placements.json`, which a whole cloud run writes to
`profiles/cross-cloud-workers/evidence/placements.json`: the run's ID,
the pool's ID, the Worker's `status.workerID`, and the pool's worker pool
cloud and cluster ID.

A `--fips` run's `evidence/fips.json` lists every server process and
worker controller Pod with its FIPS 140-3 mode and module; see
[FIPS](#fips).

Before destroying anything, the run copies `GOCOVERDIR` out of the
server's containers and the workers' Pods. That coverage joins
`main`'s coverage baseline ([main-only coverage](README.md#main-only-coverage)).

## Cleanup and readback

Every exit path, per cloud and in parallel, copies out coverage, then
destroys `deployment/`, then `cluster/`, then reads back by owner tag or
label that nothing owned remains; the hosting environment's deployment
goes last. A cancelled, failed or lost run's cleanup resumes on a fresh
runner from its state and journal under `runs/`, and both are deleted
once readback finds nothing left. Every taggable resource carries
`io.infraweave.lab.owner` and `io.infraweave.lab.expires-at`.

## Pass, skip and fail rules

- Pass: every pool, on every cloud, executes a nonzero number of real
  gherkin feature scenarios through the deployed server, every step
  passes, and cleanup readback is clean. Local k3s or sequential
  single-cloud runs never stand in.
- The capability profile's gherkin feature scenarios run one at a time:
  each pool has one slot, and a stopped-pool gherkin feature scenario
  scales its cloud's whole worker controller to zero, which would stall
  every other gherkin feature scenario's run on that cloud. Runs on all
  pools at once are the concurrent-runs gherkin feature scenario's own
  steps.
- Fail: a missing secret, credential or quota fails preflight; any failed
  step or cleanup fails the run.
- Skip: none; a missing prerequisite fails.
- A failure never blocks a merge.

## Cost and approval

Billable: the hosting environment's cloud deployment and three clusters,
one per cloud, for up to 300 minutes per run (`ttlMinutes`); the job
allows 350, so cleanup finishes after the TTL. The required reviewers of
the GitHub environment `managed-cloud-platform` approve each hosting
environment's job. A full run reaches three deployments and nine worker
clusters at once: on each cloud one deployment, three worker clusters,
48 vCPUs and pool capacity 12, three times one run's bounds, the figure
each cloud's quotas are requested for. Preflight still checks one run's
bounds, and the budget alerts are unchanged.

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
