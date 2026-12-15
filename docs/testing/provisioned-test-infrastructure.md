# Provisioned test infrastructure

What `infraweave-lab` stands up before tests run. Each capability profile
file names one value in `provisionedTestInfrastructure` and the Terraform
roots it applies in `terraformRoots`; each value is a package under
`internal/devtools/lab`, registered in `infraweave-lab`'s registry. This
page says, for each value, what it stands up, from which Terraform root,
and how it is removed. The pages of the capability profiles that run on
it say what they prove there.

| Value | Package | Registered | Capability profiles |
|---|---|---|---|
| `local-testcontainers` | `internal/devtools/lab/localtestcontainers` | yes | [`product-feature-acceptance`](product-feature-acceptance.md), [`go-acceptance-packages`](go-acceptance-packages.md), [`scim-protocol-compliance`](scim-protocol-compliance.md) |
| `local-docker-services` | `internal/devtools/lab/localdockerservices` | yes | [`policy-workflows`](policy-workflows.md), [`deployed-server-journeys`](deployed-server-journeys.md) on `local-machine` |
| `local-k3s-cluster` | `internal/devtools/lab/localk3scluster` | yes | [`kubernetes-worker-execution`](kubernetes-worker-execution.md) |
| `hosted-vcs-providers` | `internal/devtools/lab/hostedvcsproviders` | yes | [`vcs-provider-integration`](vcs-provider-integration.md) on `local-machine` |
| `managed-cloud-platform` | `internal/devtools/lab/managedcloudplatform` | no | [`cross-cloud-workers`](cross-cloud-workers.md), [`cloud-credential-federation`](cloud-credential-federation.md), and `deployed-server-journeys` and `vcs-provider-integration` on `aws`, `azure` and `gcp` |
| `bootstrapped-cloud-resources` | none | no | [`object-storage-drivers`](object-storage-drivers.md), [`key-encryption-keys`](key-encryption-keys.md) |

## local-testcontainers

**Stands up.** Nothing ahead of the tests: the acceptance harness, or a
package's own tests, start each dependency a gherkin feature scenario's
tags or a test name on the runner's Docker through testcontainers, from
the digests in `test/deps/images.go`. The capability profiles on it run
`TestAccFeatures` or, for `go-acceptance-packages`, the `TestAcc` go
test functions beside the code.

**Terraform root.** None.

**Removed by.** Each test binary removes its own containers; a runner's
containers end with the runner. The infrastructure provisions, hands over
and removes nothing.

## local-docker-services

**Stands up.** PostgreSQL, RustFS and TLS Gitea on an owned Docker
network, each published to a random `127.0.0.1` port and labelled with
the run's owner, and, for `deployed-server-journeys`, Dex and the server
container beside them. Its capability profiles run `TestE2EFeatures`
against the deployment manifest it writes.

**Terraform root.** `test/terraform/local-docker-services`, with the
`kreuzwerker/docker` provider, at the Terraform release
`test/deps/tools.go` pins.

**Removed by.** Every exit path destroys the root, then reads back an
empty state and no container, volume or network with the run's
`io.infraweave.lab.*` owner labels; `infraweave-lab down` resumes a <!-- vocabulary:allow -->
cleanup and verifies absence again. Private keys and the saved plan are
deleted only after absence is verified.

## local-k3s-cluster

**Stands up.** `local-docker-services` with a privileged k3s cluster at
the `ImageK3s` digest beside its services, on the same owned network,
publishing its API to a random loopback port, with its image-pulling
add-ons off. Up waits for the cluster: its container's owner labels, then
the kubeconfig it exports reaching a ready API with one Ready node and the
namespace annotated with the owner.

**Terraform root.** `test/terraform/local-docker-services`, with the
cluster enabled.

**Removed by.** As `local-docker-services`; the kubeconfig is deleted
only after absence is verified. `infraweave-lab controls kubernetes`
proves the ownership and readiness failure controls on two owners.

## hosted-vcs-providers

**Stands up.** For the one version control provider
`--version-control-provider` names: two private repositories named
`infraweave-lab-<Unix time>-<run>` and `…-other` on the provider, seeded
with one fixed history by `infraweave-lab seed-repository`; for `gitlab` a GitLab CE container
(`ImageGitLabCE`) and for `bitbucket-data-center` a Bitbucket Data
Center container (`ImageBitbucketDC`), each the run's own; the webhook
path, a `cloudflared` quick tunnel for GitHub, Bitbucket Cloud and Azure
DevOps; and a fresh `local-docker-services` deployment for each feature.

**Terraform roots.** `test/terraform/hosted-vcs-providers/<provider>`
(`azure-devops`, `bitbucket-cloud`, `bitbucket-data-center`, `github`,
`gitlab`), and `test/terraform/local-docker-services` for each feature's
deployment.

**Removed by.** Every exit path removes each feature's deployment,
restores the GitHub App's hook or detaches the repository hooks a failed
gherkin feature scenario left, destroys the provider's root, stops the
tunnel and the containers, and reads back that no owned repository or
hook remains. Before applying, a sweep deletes any `infraweave-lab-`
repository older than a day. The cleanup reads the run from its journals,
so `infraweave-lab down` in another process resumes where a run stopped.
[`vcs-provider-integration`](vcs-provider-integration.md#cleanup-and-readback)
has the details per provider.

## managed-cloud-platform

**Stands up.** The hosting environment's cloud deployment in its
dedicated account, then, in each of the three clouds' dedicated accounts
and in parallel, the worker pool's cluster, a TLS check and its
deployment, with the runner's Dex behind the run's tunnel as the
deployment's identity provider. Not runnable yet: `infraweave-lab`
registers no provisioner for it.

**Terraform roots.** `test/terraform/cloud/<cloud>` for the hosting
environment's deployment (`test/terraform/cloud/aws`,
`test/terraform/cloud/azure`, `test/terraform/cloud/gcp`), then
`test/terraform/cloud/workers/<cloud>/cluster` and
`test/terraform/cloud/workers/<cloud>/deployment` for each worker pool
cloud, and `test/terraform/local-docker-services` for Dex alone.

**Removed by.** Every exit path, per cloud and in parallel, copies out
coverage, then destroys `deployment/`, then `cluster/`, then reads back
by owner tag or label that nothing owned remains; the hosting
environment's deployment goes last. A cancelled, failed or lost run's
cleanup resumes on a fresh runner from its state and journal under
`runs/`, and both are deleted once readback finds nothing left. Every
taggable resource carries `io.infraweave.lab.owner` and <!-- vocabulary:allow -->
`io.infraweave.lab.expires-at`. <!-- vocabulary:allow -->

- **One-time roots.** `landing-zone/<cloud>`, `dns/<cloud>` and
  `workers-identity/<cloud>`, with remote state, applied through
  [bootstrap](bootstrap.md). The runs depend on them, and no run creates
  or deletes one. The parent domain delegates
  `infraweave-lab.weaveplatform.run` to `dns/aws`, whose zone validates
  the deployment's certificate.
- **Run state.** `--run-state` names the run-state store, and a
  managed-cloud-platform run fails without one; no bucket is built into
  the tool. `s3://<bucket>` is the state bucket (bootstrap.yaml's
  `state.bucket`, `infraweave-lab-tfstate` by default; see
  [bootstrap](bootstrap.md)), reached with the run's credentials through
  `--run-state-role`, the run-state role `workers-identity/aws` creates,
  which reads, writes and deletes only `runs/*`. `file:///<directory>`
  is a directory store with the same layout, for the fake provider's run.
  The run roots under `test/terraform/cloud` declare `backend "s3" {}`,
  which the S3 store configures at `init`; the fake provider's fixture roots declare
  `backend "local"`, for a directory store. A stage whose root declares
  any other backend than its store's, or none, fails at `init`, before it
  plans. Below `runs/<owner>/` the store keeps:

  | Key | What | Written |
  | --- | --- | --- |
  | `journal.json` | the run's journal, `deployment.json` | when the run creates it, before any apply, and at every later write |
  | `<stage>/variables.tfvars.json` | the stage's variables | after the variables file is written, before `init` |
  | `<stage>/terraform.tfstate` | the stage's state | by Terraform's S3 backend, locked by `terraform.tfstate.tflock` beside it; on the local backend of a directory store, copied after every apply, passed or failed |
  | `<stage>/no-state` | an apply on the local backend that left no state file | after that apply |
  | `preflight` | the probe that proves the store is writable | written, read back and deleted at once |

  `<stage>` is the stage's place in the run directory: `hosting`,
  `runner-services`, `<cloud>/cluster` and `<cloud>/pool-deployment`. A
  copy that fails fails its stage, and the run stops while its own
  directory still holds what cleanup needs. Each stage's
  `backend.s3.tfbackend` beside its state names the bucket, key, region,
  encryption, the lockfile and the role. A fresh process with only the
  owner and the store rebuilds a run directory to destroy from: it refuses
  a directory that holds anything and a started stage whose variables, or
  local state without `no-state`, the store lacks, and its journal says
  `"resumed": true`, which the stored copy never carries. Everything
  below `runs/<owner>/` is deleted once cleanup's readback finds nothing
  left. The bucket encrypts with SSE-S3; on `runs/`, noncurrent versions
  expire after 14 days and incomplete uploads are aborted after a day.
- **Terraform.** Never runs in Go's FIPS-only mode, whatever the Go test
  processes use: each stage drops `GOFIPS140` and the `fips140` element of
  `GODEBUG`, keeping its other settings, because the S3 backend computes
  MD5 checksums and the provider installer verifies OpenPGP signatures
  with SHA-1.
- **Credentials.** GitHub's OIDC token, federated to the
  `workers-identity/<cloud>` identity, in the GitHub environment
  `managed-cloud-platform`, which admits `main` and `cloud-run/*`. No key
  is stored.
- **Inputs.** The `WORKERS_<CLOUD>_*` secrets, which name the account and
  hold no credential.
- **Published artifacts.** The worker artifacts and the server image,
  built with `-cover`, from `worker-artifacts.yml` and `server-image.yml`'s
  run of the commit on `main`, or the latest successful one.
- **Dex.** One Dex serves every hosting environment: the runner's Dex
  container, from `test/terraform/local-docker-services`, which the run's
  `cloudflared` tunnel exposes. The cloud deployment trusts that issuer
  for onboarding. No cloud root runs Dex.

### Identity provider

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
| `RunningVCPUs` | `aws ec2 describe-instances --filters Name=tag:io.infraweave.lab.owner,Values=<owner> Name=instance-state-name,Values=pending,running` | sum of `CpuOptions.CoreCount` times `CpuOptions.ThreadsPerCore` | <!-- vocabulary:allow -->
| `Cluster` | `aws eks describe-cluster --name <name>` | `ResourceNotFoundException` is absent; `cluster.status` `ACTIVE` is ready; any other status is not ready |
| `ClusterID` | none | `arn:aws:eks:<region>:<account_id>:cluster/<name>` |
| `ClusterCredential` | none | kubectl runs `aws eks get-token --cluster-name <name> --region <region> --output json` |
| `Owned` | `aws resourcegroupstaggingapi get-resources --tag-filters Key=io.infraweave.lab.owner,Values=<owner>`, a page at a time | each hit kept only if `Present` | <!-- vocabulary:allow -->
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

### What the tool asks azure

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

### What the tool asks gcp

`internal/devtools/lab/managedcloudplatform/provider/gcp` issues these
commands through `gcloud`, each with `--format=json`; the ones that take a
project also take `--project`. A command the cloud refuses for any reason
but the one named below is read as unavailable, never as absent.

| Method | Command | Reading |
|---|---|---|
| `VerifyIdentity` | `gcloud projects describe <project_id>` | `projectNumber` equals `project_number` and `lifecycleState` is `ACTIVE` |
| `AvailableVCPUs` | `gcloud compute regions describe <region of location>` | the one quota whose `metric` is `CPUS`: `limit` less `usage` |
| `DeclaredVCPUs` | `gcloud compute machine-types describe <machine_type> --zone <first node location>` | `guestCpus` times the cluster output's `node_pool.total_max_nodes`; declared |
| `RunningVCPUs` | `gcloud compute instances list --filter 'labels.io_infraweave_lab_owner=<owner> AND status=RUNNING'`, then `machine-types describe` for each machine type | sum of `guestCpus` |
| `Cluster` | `gcloud container clusters describe <name> --location <location>` | `NOT_FOUND` or `Not found` is absent; `status` `RUNNING` is ready; any other status is not ready |
| `ClusterID` | none | `projects/<project_id>/locations/<location>/clusters/<name>` |
| `ClusterCredential` | none | kubectl runs `gke-gcloud-auth-plugin`, which reads the cluster's endpoint and CA from the kubeconfig and stores no token |
| `Owned` | `gcloud asset search-all-resources --scope=projects/<project_id> --query=labels.io_infraweave_lab_owner=<owner>` | every hit except Cloud KMS keys and key rings: a destroyed key keeps its record |
| `Present` | `describe` by kind, below | `was not found`, `NOT_FOUND` or `Not found` is absent; a kind with no entry is present |

Google cannot label networks, subnetworks, routers or node pools, so the
owner search never lists them and `UnlabelledKinds` names them for the
readback to check with `Present`:

| Kind | Command |
|---|---|
| `compute:network` | `gcloud compute networks describe <name>` |
| `compute:subnetwork` | `gcloud compute networks subnets describe <name> --region <region>` |
| `compute:router` | `gcloud compute routers describe <name> --region <region>` |
| `container:node-pool` | `gcloud container node-pools describe <name> --cluster <cluster> --location <location>` |

The ID must be in the run's project and have the layout of its kind, such
as `projects/<project>/regions/<region>/routers/<name>`.

`Refresh` does nothing and `Environment` returns its input: the credential
file `google-github-actions/auth` writes names GitHub's token endpoint as
its credential source, so `gcloud`, the plugin and Terraform's provider
renew their own tokens.

## bootstrapped-cloud-resources

**Stands up.** Nothing per run: the run uses the one-time roots
[bootstrap](bootstrap.md) applies in each cloud's dedicated account, and
takes its cloud identity from the GitHub environment's secrets those
roots feed. No cloud deployment, cluster or root is applied for a run.

**Terraform roots.** `objectstore/<cloud>` (a bucket that deletes objects
after a day, and the writer and deleter identities) and `kek/<cloud>`
(the KEK and signing keys), under `test/terraform/cloud`.

**Removed by.** Nothing: the one-time roots outlive every run. An
`object-storage-drivers` run deletes its own prefix, and the bucket's
one-day lifecycle rule clears what a failed run leaves; a
`key-encryption-keys` run creates no key.
