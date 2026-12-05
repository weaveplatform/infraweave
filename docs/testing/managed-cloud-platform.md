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
registered worker on the cluster claims the run. The test checks the
Pod's owner, pool and pinned runner image through Kubernetes and reads
the Pod's log marker, Terraform output and managed state through the
deployed API. A stack in the other account cannot bind to the pool.

**Kind.** `TestE2E`, on outside infrastructure: the managed clouds.

## Trigger and cadence

Weekly on a schedule, each run approved once by a maintainer; the
weekly run is skipped when nothing the suite covers changed since its
last pass. Before every release and on dispatch, it always runs.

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

- **One-time roots.** `landing-zone/<cloud>` and
  `workers-identity/<cloud>` use remote state and apply through
  [bootstrap](bootstrap.md). The weekly runs depend on them.
- **Credentials.** GitHub's OIDC token, federated to the
  `workers-identity/<cloud>` identity, in the `workers-cloud` environment,
  which admits only `main`. The resulting cloud credentials are short-lived.
- **Inputs.** The `WORKERS_<CLOUD>_*` secrets, which name the account and
  hold no credential.
- **Published artifacts.** The worker artifacts and the server image are
  built with `-cover` from the exact commit the run exercises.
- **Dex.** One Dex serves every platform: the runner's Dex container,
  from `test/terraform/dockerservices`, which the run's `cloudflared`
  tunnel exposes. The runner opens the tunnel before applying the cloud
  deployment and starts Dex with the HTTPS callback origin returned by
  Terraform.
- **Optional.** Nothing: a cloud a suite names is required.

## Entry point

```sh
infraweave-lab run workers-aws --fips \
  --cloud-inputs aws=/private/tmp/aws.json \
  --worker-artifacts /private/tmp/worker-artifacts.json \
  --server-image /private/tmp/server-image.json
```

Preflight checks the committed roots and lock files, the private inputs,
that the credentials resolve to the inputs' account, the quota (16 vCPUs)
and any existing cluster, before anything is provisioned.

### Private inputs

Use `--cloud-inputs <cloud>=<file>` for each selected cloud. Give the
file mode 0600 and keep it under 64 KiB. The document has `cloud`,
`cluster` and `deployment` objects. `cloud.provider` names the cloud
and `cloud.identifiers` names the account, location and other identifiers
that provider verifies. `cluster` and `deployment` carry the settings for
the respective Terraform roots. The deployment includes the explicit
cluster request, namespace and capacity of each worker pool.

For the hosting cloud, `platform` holds the cloud server inputs such as
the region and worker identity outputs. Terraform provisions the run's
HTTPS endpoint and returns its origin. AWS uses API Gateway with a VPC
link to the private load balancer. Azure Container Apps and Google Cloud
Run use their provider-assigned hostnames.
The lab supplies ownership, the server image, its operator keys, the public
Dex issuer, and the deployment inputs that reference the onboarded server
and published worker artifacts. Preflight checks the namespace, pool identities
and Secret references. With a `setup` object, it also checks private credential
files for delegated pools, then prepares the namespace and Secrets after the
cluster is ready. The lab records the namespace UID before deploying the
workers and requires the same UID in the deployment output. For a manually
prepared namespace, the lab reads its metadata and leaves cleanup of the
namespace and its Secrets to the operator who prepared them. See the input
examples in [AWS](../../test/terraform/cloud/workers/aws/README.md),
[Azure](../../test/terraform/cloud/workers/azure/README.md), and
[Google Cloud](../../test/terraform/cloud/workers/google/README.md).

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

GitHub artifacts carry redacted evidence and coverage. Evidence includes
each run's ID, pool, worker and cluster, the organization, account and run
space IDs onboarding created, Cucumber counts, and the review, result and
cleanup records. Cloud account, tenant, subscription and project IDs are
replaced by names. The execution evidence records the cluster ID as a
SHA-256 digest and identifies the observed Kubernetes Pod by name and UID.
The existing `infraweave-lab-tfstate` S3 bucket holds encrypted state under
separate keys for each run, cloud and Terraform root. Terraform locks each
state with an S3 lockfile. Multicloud runs use separate state for each
provider.

The workflow builds coverage-enabled preview images from the exact commit
under test. While the Terraform plan is ready for review, the lab collects
coverage from the Pod that ran it and then releases the Pod to finish. Before
teardown, the lab collects coverage from the server through its authenticated
operator listener and from the worker controllers through Kubernetes exec.
The quality gate uses the complete set of snapshots from each passing suite
to replace that suite's profile in `main`'s coverage baseline.

## Cleanup and readback

The four-hour worker job counts setup and test execution against its first
165 minutes. At that deadline CI interrupts the lab, which stops its
child processes and starts cleanup while the runner and cloud credentials
are still available.

Every exit path collects coverage, destroys each worker `deployment/`,
removes its Kubernetes setup, then destroys its `cluster/` stage. Once
every pool has detached, the run offboards the tenants and records the
verified deletion before destroying the hosting cloud deployment. The lab
checks every organization against its onboarding record before deleting
any tenant resources. A retry can finish destroying the host after its
public API has gone away.
If a worker stage fails during parallel provisioning, the lab waits for
the other provisioning processes to stop before teardown. Each attempted
stage keeps its own state for recovery.
Provider readback runs in parallel across the selected clouds. It searches
by owner tag or label and directly checks worker clusters and resources that
require separate queries. Before destroying a host, the lab checkpoints
storage, key, and AWS ingress IDs from Terraform state, including after an
interrupted apply with no outputs. `cloud-readback.json` records remaining
resources and confirmed scheduled deletions after redaction.

Kubernetes setup records the intended objects before creation and their
UIDs afterward. Terraform must report the same namespace UID before the
lab attaches the worker pools. Cleanup verifies the owner label and UID,
and checks the resource version on deletion. In a delegated namespace it
removes only the run's Secrets. Fresh runners recreate kubeconfig from the
recorded cluster CA and endpoint using the cloud's credential plugin.
If an owned namespace stays in termination, cleanup reports its blocking
conditions and publishes redacted diagnostics for the recorded namespace.

A fresh runner can recover from cancellation or runner loss using the
private journal and locked state. The encrypted recovery object holds the
run's operator credential so cleanup can verify and remove the run's
organizations through the operator API after Dex has stopped. Keep the
recovery data until readback confirms that the fixtures are gone or that
automatic deletion requires no further action. Provider errors and
incomplete replies leave recovery data available for retry. Charges during
provider-managed deletion are expected. The run-owned Google Cloud Storage
bucket disables soft delete so lab artifacts do not enter an additional
retention period. Every taggable resource carries an owner and an expiration
label.

After provider readback and runner cleanup succeed, the lab removes the
run's local Terraform files, kubeconfigs, tenant keys and runner services.
The cleanup receipt, redacted evidence and coverage profiles remain. If
recovery reports a coverage or teardown failure, the lab publishes bounded,
redacted Terraform diagnostics from that runner.

If the original runner left a Terraform lock, use the recovery procedure
under [`infraweave-lab down`](infraweave-lab.md#infraweave-lab-down).

## Pass, skip and fail rules

- Pass: at least one run completes on the cloud's pool through the
  deployed server, every step passes, and cleanup readback is clean.
- Fail: a missing secret, credential or quota fails preflight; any failed
  step or cleanup fails the run.
- Skip: none; a missing prerequisite fails.
- A failed worker run opens or updates an issue for the affected suite
  with the tested revision and a link to the run. Required PR checks
  govern merges. Pre-release failures hold publication.

## Cost and approval

Billable: the cloud deployment and a cluster for up to 240 minutes per
cloud. The `workers-cloud` environment's required reviewers approve each
run once.

## Owning tickets

- #1028: the cloud platforms in Go, the `workers-<cloud>` suites on the
  deployed target, onboarding through Dex, coverage collection and the
  weekly and pre-release runs.
- #1033: the `test/terraform/cloud` paths.

### Cloud suite decisions

- The S3 bucket that stores state and recovery data is the standing
  storage exception. Billable test fixtures are provisioned for each run
  and enter teardown as soon as the run finishes.
- The `kek-cloud` environment admits `main` only and uses the same required
  reviewers as `workers-cloud`. `test/terraform/cloud/bootstrap.yaml`
  maps the standing CI identity inputs. Each run supplies its own resource
  identifiers.
- Each release candidate on `main` automatically triggers the approved
  cloud suites. Release Please creates a draft and builds the worker and
  server previews from the draft's exact commit. The protected worker,
  object-store and KEK jobs exercise that checkout. Publication waits for
  all three checks to pass.
- A single weekly workflow compares each suite to the revision from its
  last passing weekly, dispatched, or pre-release run. It reports suites
  whose inputs are unchanged. It watches
  the suite catalog, the contract packages and their shared
  dependencies, Terraform roots, and the build inputs for worker and
  server previews.
