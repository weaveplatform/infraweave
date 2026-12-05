# Managed cloud platform

## What it proves

That one infraweave deployment, behind public HTTPS in a cloud's
dedicated account, serves real runs on that cloud's managed worker pool:

- **`workers-aws`:** `cloud/aws` (ECS Fargate, RDS for PostgreSQL, S3,
  KMS) with an EKS pool.
- **`workers-azure`:** `cloud/azure` (Container Apps, PostgreSQL
  Flexible Server, Blob Storage, Key Vault) with an AKS pool.
- **`workers-google`:** `cloud/google` (Cloud Run, Cloud SQL, GCS,
  Cloud KMS) with a GKE pool.

Through the deployed server, a stack in the run space selects the pool; a
registered worker on the cluster claims the run, which executes in a Pod
of its runner image, and its state, logs and outputs read back through
the API. Another tenant's run never lands on the pool.

**Kind.** `TestE2E`, on outside infrastructure: the managed clouds.

## Trigger and cadence

Weekly on a schedule, each run approved once by a maintainer; the
weekly run is skipped when nothing the suite covers changed since its
last pass. Before every release and on dispatch, it always runs.

### Before a release

A maintainer dispatches the cloud suites on `main`. Each suite's run
posts the commit status `cloud/<suite>` on the commit it tested:
`success` when it passed, `failure` otherwise. The `release-check` job,
which `Quality gate` needs, acts only on release-please's pull request:
it passes when the pull request changes only release-please's files and
its base commit carries `success` for every cloud suite, and otherwise
fails, naming the suites missing. A pull request that merges first moves
the base, and the suites run again on the new one.

## Selection

| Where | What runs |
|---|---|
| Pull request | never: pull requests run the `kubernetes` suite on k3s (see [local-platforms.md](local-platforms.md)) |
| Push to `main`, nightly | nothing |
| Weekly when changed, release, dispatch | `workers-aws`, `workers-azure` and `workers-google` |

## Platform and prerequisites

The `aws`, `azure` and `google` platforms apply, in the cloud's dedicated
account, `test/terraform/cloud/<cloud>`, then
`cloud/workers/<cloud>/cluster`, then `cloud/workers/<cloud>/deployment`,
and destroy them in reverse.

- **One-time roots.** `landing-zone/<cloud>`, `dns/<cloud>` and
  `workers-identity/<cloud>`, with remote state, applied through
  [bootstrap](bootstrap.md). The weekly runs depend on them, and no run
  creates or deletes one. The parent domain delegates
  `infraweave-lab.weaveplatform.run` to `dns/aws`, whose zone validates
  the platform scenario's certificate.
- **Run state.** Each per-run root keeps its state in
  `infraweave-lab-tfstate` under `runs/<run>/<cloud>/<root>`, locked by
  an S3 lockfile, with the run's private journal beside it. Every cloud's
  job reaches the bucket through the run-state role `workers-identity/aws`
  creates, which reads, writes and deletes only `runs/*`. The bucket
  encrypts with SSE-S3; on `runs/`, noncurrent versions expire after 14
  days and incomplete uploads are aborted after a day.
- **Terraform.** Runs outside `fips140=only`, whatever the Go test
  processes use: its S3 backend computes MD5 when it writes state.
- **Credentials.** GitHub's OIDC token, federated to the
  `workers-identity/<cloud>` identity, in the `workers-cloud` environment,
  which admits only `main`. No key is stored.
- **Inputs.** The `WORKERS_<CLOUD>_*` secrets, which name the account and
  hold no credential.
- **Published artifacts.** The worker artifacts and the server image,
  built with `-cover`, from `worker-artifacts.yml` and `server-image.yml`'s
  run of the commit on `main`, or the latest successful one.
- **Dex.** One Dex serves every platform: the runner's Dex container,
  from `test/terraform/dockerservices`, which the run's `cloudflared`
  tunnel exposes. The cloud deployment trusts that issuer for
  onboarding. No cloud root runs Dex.
- **Optional.** Nothing: a cloud a suite names is required.

## Entry point

```sh
infraweave-lab run workers-aws --fips
infraweave-lab run workers-azure --fips
infraweave-lab run workers-google --fips
```

Preflight checks the committed roots and lock files, the private inputs,
that the credentials resolve to the inputs' account, the quota (16 vCPUs),
any existing cluster, the run-state role's access to `runs/` and that the
lab zone resolves, before anything is provisioned.

## System under test

The cloud deployment at its public URL, onboarded through the public API,
with the cloud's pool attached. Onboarding alone signs in through the
runner's Dex, over the tunnel: it signs the test user in, as a customer would, creates the organization,
the account and one run space, and writes the tenants' key files.
Scenarios authenticate with those key files only and create everything
in the run space, which `{space}` names. The suite's target is
`deployed`: `TestE2EFeatures` runs its features, which carry
`@target:deployed @managed-cloud-workers`.

## Evidence

Redacted evidence only leaves the runner: each run's ID, pool, worker and
cluster, the organization, account and run space IDs onboarding created,
Cucumber counts, and the review, result and cleanup records, with
account, tenant, subscription and project IDs replaced by names.
Journals, inputs and state stay private.

Before destroying anything, the platform copies `GOCOVERDIR` out of the
server's containers and the workers' Pods. That coverage merges into
`main`'s coverage baseline.

## Cleanup and readback

Every exit path copies out coverage, then destroys `deployment/`, then
`cluster/`, then the cloud deployment, and reads back by owner tag or
label that nothing owned remains. A cancelled, failed or lost run's
cleanup resumes on a fresh runner from its state and journal under
`runs/`, and both are deleted once readback finds nothing left. Every
taggable resource carries
`io.infraweave.lab.owner` and `io.infraweave.lab.expires-at`.

## Pass, skip and fail rules

- Pass: at least one run completes on the cloud's pool through the
  deployed server, every step passes, and cleanup readback is clean.
- Fail: a missing secret, credential or quota fails preflight; any failed
  step or cleanup fails the run.
- Skip: none; a missing prerequisite fails.
- A failure never blocks a merge.

## Cost and approval

Billable: the cloud deployment and a cluster for up to 240 minutes per
cloud. The `workers-cloud` environment's required reviewers approve each
run once.

## Owning tickets

- #1028: the cloud platforms in Go, the `workers-<cloud>` suites on the
  deployed target, onboarding through Dex, coverage collection, the
  weekly and pre-release runs, and the deletion of `onboard.py` and
  `cloudlab.py`. It is frozen until #1033 has landed and `main` is green.
- #1033: the `test/terraform/cloud` paths.
