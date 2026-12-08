# Managed cloud platform

## What it proves

That one infraweave deployment, behind public HTTPS in its host cloud's
dedicated account, serves real runs on worker pools in all three clouds
at once, whichever cloud hosts it. Each suite names its host:

- **`workers-aws`:** `cloud/aws` (ECS Fargate, RDS for PostgreSQL, S3,
  KMS).
- **`workers-azure`:** `cloud/azure` (Container Apps, PostgreSQL
  Flexible Server, Blob Storage, Key Vault).
- **`workers-gcp`:** `cloud/google` (Cloud Run, Cloud SQL, GCS,
  Cloud KMS).

Each attaches an EKS, an AKS and a GKE pool. Through the deployed server,
a stack in the run space selects a pool; a registered worker on that
cluster claims the run, which executes in a Pod of its runner image, and
its state, logs and outputs read back through the API. Every pool runs
the same scenarios, concurrently:

- the operator API grants the test organization four private workers,
  and the unchanged Business default of three refuses a fourth;
- pools on every cloud, two in one cluster: selection, capacity, account
  and space isolation, and signed initialization; another tenant's run
  never lands on a pool;
- one cloud disrupted: the others continue, and its work stays queued or
  follows loss and recovery, never rerouted; the pool recovers and its
  queued work completes;
- reruns of the GitHub, GitLab, Bitbucket Cloud and Azure DevOps
  [VCS suites](vcs-providers.md), and the run under certified FIPS.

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
| Weekly when changed, release, dispatch | `workers-aws`, `workers-azure` and `workers-gcp` |

## Platform and prerequisites

The `aws`, `azure` and `gcp` platforms apply the host's
`test/terraform/cloud/<cloud>` in its dedicated account, then, in each of
the three clouds' dedicated accounts and in parallel,
`cloud/workers/<cloud>/cluster`, a TLS check and
`cloud/workers/<cloud>/deployment`, and destroy them in reverse, the
host's deployment last. Bounds: parallelism 3, a 300-minute TTL, pool
capacity 4 and 16 vCPUs of headroom per cloud.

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
  from `test/terraform/local-docker-services`, which the run's `cloudflared`
  tunnel exposes. The cloud deployment trusts that issuer for
  onboarding. No cloud root runs Dex.
- **Optional.** Nothing: every cloud is required.

## Identity provider

The cloud deployment fetches its issuer's discovery document itself, over
the internet, so Dex's issuer is the public URL of the run's quick tunnel.
That URL exists only once the tunnel opens, and the deployment trusts one
issuer for its life, so `internal/devtools/lab/managedcloudplatform`
starts Dex in this order:

1. A front: a plain HTTP listener on a free loopback port, the tunnel's
   origin, which answers 503 until Dex exists.
2. The quick tunnel (`tunnel.Quick`, the opener the hosted version control
   providers use too) to the front, its session in `<run>/tunnel`. Its
   URL is the issuer.
3. The services root, applied in `<run>/services` with Dex alone and no
   server container: Dex's issuer is the tunnel's URL, its client
   `infraweave-lab`, its redirect URI the deployment's callback, and its
   secrets in the private `dex.json`. The services journal records the
   issuer before the apply.
4. The front proxies to Dex's HTTPS port, verifying Dex's certificate
   against the run's CA.
5. The issuer's discovery document is read through the tunnel until it
   answers 200 naming the tunnel's URL as its issuer, for up to two
   minutes.

A quick tunnel's URL changes when its process restarts, so a tunnel that
dies mid-run is fatal: the identity provider's health check reads the
discovery document again, and a failure fails the run, which cleans up.
Stopping the identity provider stops the tunnel and the front; the run's
teardown destroys the services root. The PostgreSQL, object store and
Gitea containers the services root also starts go unused on a cloud run.
`TestAccIdentityProviderServesDiscoveryThroughItsFront` proves the order
with a real Dex container and a stand-in tunnel on loopback.

## Entry point

```sh
infraweave-lab run --hosting-environment aws --capability-profile cross-cloud-workers --fips
infraweave-lab run --hosting-environment azure --capability-profile cross-cloud-workers --fips
infraweave-lab run --hosting-environment gcp --capability-profile cross-cloud-workers --fips
```

Preflight checks, in every cloud, the committed roots and lock files,
the private inputs, that the credentials resolve to the inputs' account,
the quota (16 vCPUs),
any existing cluster, the run-state role's access to `runs/` and that the
lab zone resolves, before anything is provisioned.

## System under test

The cloud deployment at its public URL, onboarded through the public API,
with the EKS, AKS and GKE pools attached concurrently under one owner. Onboarding alone signs in through the
runner's Dex, over the tunnel: it signs the test user in, as a customer would, creates the organization,
the account and one run space, and writes the tenants' key files.
Scenarios authenticate with those key files only and create everything
in the run space, which `{space}` names. The suite's target is
`deployed`: `TestE2EFeatures` runs its features, which carry
`@target:deployed @cross-cloud-workers`.

## Evidence

Redacted evidence only leaves the runner, after cleanup readback: each
run's ID, pool, worker and cluster, the organization, account and run
space IDs onboarding created, provider deliveries, Cucumber counts,
cloud resource inventories and post-destroy absence checks, and the
review, result and cleanup records, at exact revisions and image and
chart pins, with
account, tenant, subscription and project IDs replaced by names.
Journals, inputs and state stay private.

Before destroying anything, the platform copies `GOCOVERDIR` out of the
server's containers and the workers' Pods. That coverage merges into
`main`'s coverage baseline.

## Cleanup and readback

Every exit path, per cloud and in parallel, copies out coverage, then
destroys `deployment/`, then `cluster/`, then reads back by owner tag or
label that nothing owned remains; the host's cloud deployment goes last. A cancelled, failed or lost run's
cleanup resumes on a fresh runner from its state and journal under
`runs/`, and both are deleted once readback finds nothing left. Every
taggable resource carries
`io.infraweave.lab.owner` and `io.infraweave.lab.expires-at`.

<<<<<<< HEAD
## What the tool asks azure

`internal/devtools/lab/managedcloudplatform/provider/azure` runs these
commands, every one with `--output json` and, where the command takes
one, `--subscription` set to the run's `subscription_id`; nothing selects
the CLI's default subscription.

| Question | Command | Reading |
|---|---|---|
| Who is signed in | `az account show` | `tenantId` and `id` equal the identifiers |
| Quota headroom | `az vm list-usage --location` | the `cores` entry's `limit` less `currentValue` |
| vCPUs a cluster declares | `az vm list-skus --resource-type virtualMachines --size` for each pool's `vm_size` | the system pool's `node_count` and the workers pool's `max_count`, each times the size's `vCPUs` capability |
| vCPUs an owner runs | `az vmss list --query` on the owner tag | each scale set's `sku.capacity` times its size's `vCPUs`; AKS copies the cluster's tags onto the scale sets of its node resource group |
| The cluster | `az aks show --resource-group --name` | `ResourceNotFound` or `ResourceGroupNotFound` is absent; `provisioningState` `Succeeded` with `powerState.code` `Running` is ready |
| What an owner left | `az resource list --tag` and `az group list --tag` | every entry, the groups as kind `resources:group` |
| One resource | `az resource show --ids`, or `az group exists --name` for a group | `ResourceNotFound` is absent |

kubectl reaches the cluster through `kubelogin get-token --server-id`
with the AKS Entra ID server application, `--login azurecli` on a
machine and `--login workloadidentity` in a job; the kubeconfig holds the
command and no token.

In a job, `Refresh` fetches a GitHub token for the audience
`api://AzureADTokenExchange` on every call, writes it to the file
`AZURE_FEDERATED_TOKEN_FILE` names (which `workloadidentity` reads), and
runs `az login --service-principal --federated-token` when the last
sign-in is 30 minutes old: the CLI fails with `AADSTS700024` once the
assertion and its access token have both expired, which a 300-minute run
outlives. The token appears only in that command's argument list, which
no error or log names. `ARM_USE_OIDC` and the other `ARM_` variables
pass through: Terraform's provider asks GitHub's endpoint itself.
=======
### What the tool asks aws

The `aws` provider issues these commands through the AWS CLI, each with
`--output json`; the ones that take a Region also take `--region`. A
command the cloud refuses for any reason but the one named below is read as
unavailable, never as absent.

| Method | Command | Reading |
|---|---|---|
| `VerifyIdentity` | `aws sts get-caller-identity` | `Account` equals `account_id` |
| `AvailableVCPUs` | `aws service-quotas get-service-quota --service-code ec2 --quota-code L-1216C47A`; `aws service-quotas get-service-quota --service-code eks --quota-code L-1194D53C`; `aws eks list-clusters` | the vCPU quota's `Value`; fails when the cluster quota minus the number of clusters is below 1 |
| `DeclaredVCPUs` | none | not declared: EKS Auto Mode's built-in node pool has no limit |
| `RunningVCPUs` | `aws ec2 describe-instances --filters Name=tag:io.infraweave.lab.owner,Values=<owner> Name=instance-state-name,Values=pending,running` | sum of `CpuOptions.CoreCount` times `CpuOptions.ThreadsPerCore` |
| `Cluster` | `aws eks describe-cluster --name <name>` | `ResourceNotFoundException` is absent; `cluster.status` `ACTIVE` is ready; any other status is not ready |
| `ClusterID` | none | `arn:aws:eks:<region>:<account_id>:cluster/<name>` |
| `ClusterCredential` | none | kubectl runs `aws eks get-token --cluster-name <name> --region <region> --output json` |
| `Owned` | `aws resourcegroupstaggingapi get-resources --tag-filters Key=io.infraweave.lab.owner,Values=<owner>`, a page at a time | each hit kept only if `Present` |
| `Present` | the describe call of the hit's service and resource type, below | gone when the answer says so; a type with no entry is present |

The tag search lags a delete, so `Present` reads a hit back from its own
service:

| Resource | Command | Missing marker | Gone when |
|---|---|---|---|
| ECS cluster | `aws ecs describe-clusters --clusters <arn>` | none | every cluster is `INACTIVE` |
| ECS service | `aws ecs describe-services --cluster <cluster> --services <arn>` | `ClusterNotFoundException` | every service is `INACTIVE` and every failure is `MISSING` |
| ECS task definition | `aws ecs describe-task-definition --task-definition <arn>` | `Unable to describe task definition` | `INACTIVE` or `DELETE_IN_PROGRESS` |
| KMS key | `aws kms describe-key --key-id <arn>` | `NotFoundException` | `PendingDeletion` or `PendingReplicaDeletion` |
| EC2 NAT gateway | `aws ec2 describe-nat-gateways --nat-gateway-ids <id>` | `NatGatewayNotFound` | every gateway is `deleted` |
| VPC endpoint | `aws ec2 describe-vpc-endpoints --vpc-endpoint-ids <id>` | `InvalidVpcEndpointId.NotFound` | every endpoint is `deleted` |
| Security group rule | `aws ec2 describe-security-group-rules --security-group-rule-ids <id>` | `InvalidSecurityGroupRuleId.NotFound` | no rule is listed |

In a job that may mint GitHub tokens and exports `AWS_ROLE_ARN`, the CLI,
Terraform's provider and the S3 backend assume the role themselves from a
web identity token file for audience `sts.amazonaws.com`, which `Refresh`
rewrites with a token that is still valid. Elsewhere the
caller's own AWS profile is used.
>>>>>>> origin/main

## Pass, skip and fail rules

- Pass: every pool, on every cloud, executes a nonzero number of real
  scenarios concurrently through the deployed server, every step passes,
  and cleanup readback is clean. Local k3s or sequential single-cloud
  runs never stand in.
- Fail: a missing secret, credential or quota fails preflight; any failed
  step or cleanup fails the run.
- Skip: none; a missing prerequisite fails. An unlicensed Bitbucket Data
  Center in the VCS reruns is reported as skipped and not counted.
- A failure never blocks a merge.

## Cost and approval

Billable: the host's cloud deployment and three clusters, one per cloud,
for up to 300 minutes per suite; the job allows 330, so cleanup finishes
after the TTL. The `workers-cloud` environment's required reviewers approve each
run once.

## Owning tickets

- #1028: the cloud platforms in Go, the `workers-<cloud>` suites on the
  deployed target with pools on all three clouds, onboarding through Dex,
  coverage collection, and the weekly and pre-release runs. It is frozen until #1033 has landed and `main` is green.
- #1033: the `test/terraform/cloud` paths.
- HOST-06 #759: the product proof of the worker grant, which builds on
  #1028.
