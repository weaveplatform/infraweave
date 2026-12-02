# Managed cloud platform

Status: target strategy, owned by LAB-09 #1028, LAB-10 #1029, LAB-11 #1030, LAB-12 #1031, LAB-13 #1032, ACC-04 #1047 and LAB-15 #1058; today `managed-cloud-workers.yml` runs `labctl.py` and `cloudlab.py` on dispatch only, only `workers-azure` has ever passed, and the one-time roots' state is local to one machine.

## What it proves

That one infraweave platform, deployed behind public HTTPS in a cloud's
dedicated account, serves real runs on that cloud's managed worker pool:

- **`workers-aws`:** `platform/aws` (ECS Fargate, RDS for PostgreSQL, S3,
  KMS) with an EKS pool.
- **`workers-azure`:** `platform/azure` (Container Apps, PostgreSQL
  Flexible Server, Blob Storage, Key Vault) with an AKS pool.
- **`workers-google`:** `platform/google` (Cloud Run, Cloud SQL, GCS,
  Cloud KMS) with a GKE pool.

Through the deployed server, a stack in a per-scenario space selects the
pool; a registered worker on the cluster claims the run, which executes in
a Pod of its runner image, and its state, logs and outputs read back
through the API. Another tenant's run never lands on the pool.

**Kind.** `TestE2E`, on outside infrastructure: the managed clouds.

## Trigger and cadence

Weekly on a schedule and before every release, each approved once by a
maintainer. On dispatch.

## Selection

| Where | What runs |
|---|---|
| Pull request, merge queue | never: pull requests and the queue run the `kubernetes` suite on k3s (see [local-platforms.md](local-platforms.md)) |
| Nightly | nothing |
| Weekly, release | `workers-aws`, `workers-azure` and `workers-google` |

## Platform and prerequisites

The `cloudplatform` applies, in the cloud's dedicated account,
`platform/<cloud>`, then `platform/workers/<cloud>/cluster`, then
`platform/workers/<cloud>/deployment`, and destroys them in reverse.

- **One-time roots.** `landing-zone/<cloud>`, `dns/<cloud>` and
  `workers-identity/<cloud>`, with remote state, applied through
  [bootstrap](bootstrap.md). The weekly runs depend on it.
- **Credentials.** GitHub's OIDC token, federated to the
  `workers-identity/<cloud>` identity, in the `workers-cloud` environment,
  which admits only `main`. No key is stored.
- **Inputs.** The `WORKERS_<CLOUD>_*` secrets, which name the account and
  hold no credential.
- **Published artifacts.** The worker artifacts and the server image from
  `worker-artifacts.yml` and `server-image.yml`'s run of the commit on
  `main`, or the latest successful one.
- **Optional.** Nothing: a cloud a suite names is required.

## Entry point

```sh
infraweave-lab run workers-aws --fips
infraweave-lab run workers-azure --fips
infraweave-lab run workers-google --fips
```

Preflight checks the committed roots and lock files, the private inputs,
that the credentials resolve to the inputs' account, the quota (16 vCPUs)
and any existing cluster, before anything is provisioned.

## System under test

The deployed platform scenario at its public URL, onboarded through the
public API (#1032), with the cloud's pool attached. Steps sign in
through the lab's Dex. Onboarding creates one run space under the root
space, named for the run's owner tag. The suite's target is `deployed`:
`TestE2EFeatures` runs its features, which carry
`@target:deployed @managed-cloud-workers`.

## Evidence

Redacted evidence only leaves the runner: each run's ID, pool, worker and
cluster, the organization, account, root space and run space IDs
onboarding created, Cucumber counts, the review, result and cleanup
records, with
account, tenant, subscription and project IDs replaced by names.
Journals, inputs and state stay private.

## Cleanup and readback

Every exit path destroys `deployment/`, then `cluster/`, then the platform,
and reads back by owner tag or label that nothing owned remains. A
cancelled or failed run retries cleanup from the private journal. Every
taggable resource carries `io.infraweave.lab.owner` and
`io.infraweave.lab.expires-at`.

## Pass, skip and fail rules

- Pass: at least one run completes on the cloud's pool through the
  deployed server, every step passes, and cleanup readback is clean.
- Fail: a missing secret, credential or quota fails preflight; any failed
  step or cleanup fails the run.
- Skip: none; a missing prerequisite fails.

## Cost and approval

Billable: the platform scenario and a cluster for up to 240 minutes per
cloud. The `workers-cloud` environment's required reviewers approve each
run once.

## Owning tickets

- LAB-09 #1028: the staged `cloudplatform`.
- LAB-10 #1029, LAB-11 #1030, LAB-12 #1031: the AWS, Azure and Google
  providers.
- LAB-13 #1032: onboarding and offboarding the platform's organization.
- ACC-04 #1047: the deployed cloud suites, their weekly schedule and the
  pre-release run.
- LAB-15 #1058: the one-time roots' remote state and bootstrap.
