# GKE worker hosting acceptance

The Google Cloud root of the [managed Kubernetes worker hosting contract](../../../../../docs/implementation/worker-hosting-contracts.md):
two stages, `cluster/` then `deployment/`, each with its own state, calling the
shared modules in [`deploy/terraform/modules/workers/google`](../../../../../deploy/terraform/modules/workers/google)
from this checkout. The workers attach to the platform scenario
([`platform/google`](../../google) or another cloud's), whose public HTTPS
endpoint they register with; this root deploys no server.

## What it creates

| Stage | Resources |
|---|---|
| `cluster/`, create mode | a regional GKE Standard cluster with no default node pool (private nodes, Workload Identity Federation for GKE, GKE Dataplane V2, shielded nodes, a release channel, anonymous access limited to health checks, no client certificate, and a public control-plane endpoint restricted to `api_access.authorized_cidrs` unless `api_access.private`), one autoscaled node pool on Container-Optimized OS that runs as `node_pool.service_account` with the GKE metadata server, Secure Boot and integrity monitoring, and, with `network.mode` create, a custom-mode VPC, one subnetwork with Private Google Access and `pods` and `services` secondary ranges, and a Cloud Router with Cloud NAT |
| `cluster/`, existing mode | nothing: it reads the cluster `existing_id` names back and requires it to run `kubernetes_version` as GKE Standard with private nodes and Workload Identity Federation in `network.existing`'s network and subnetwork, with a node pool of `node_pool`'s name, machine type and disk on the GKE metadata server |
| `deployment/` | the `infraweave-workers` chart from GHCR at the version and manifest digest `worker-artifacts.json` publishes, into a namespace the setup already created, with the WorkerPools of `pools`, all scheduled on `cluster.node_pool` |

GKE Standard rather than Autopilot: an ordinary Autopilot Pod may request at
most 10 GiB of ephemeral storage, below the 12 GiB a run needs. On Standard
the budget is a node property, so the deployment stage refuses to install
when any node of the pool has less allocatable ephemeral storage than
`resources.storage.run_size`, and its `node_capacity` output records each
node's zone, machine type and allocatable CPU, memory, ephemeral storage and
Pods. GKE creates the cluster without a default node pool from 1.36, so
`kubernetes_version` is 1.36 or later.

The controller and the run Pods hold no Google identity: the controller
speaks to the Kubernetes API and the infraweave server, and the runs'
Terraform is provider-free, so the root binds no service account through
Workload Identity Federation. The GKE metadata server still keeps the node
service account's token from every Pod. A later workload integration sets
the chart's `serviceAccount.annotations`, as its
[README](../../../../../deploy/helm/infraweave-workers/README.md) describes.

The cluster and the nodes' instances and disks carry `ownership.labels` and
`io_infraweave_lab_expires_at`, with the characters Google labels refuse
turned into underscores, so cleanup's asset search finds them by
`io_infraweave_lab_owner`. Networks, subnetworks, routers and node pools
take no labels; they are named after the cluster, and cleanup describes each
by the resource ID the cluster stage's inventory records.

## Identity

Both stages use the caller's own credentials, pinned to the lab project
that [`landing-zone/google`](../../landing-zone/google) creates: the
coordinator's preflight requires `gcloud projects describe` to answer
`cloud.identifiers.project_number`, every resource names the project, and
the cluster module refuses a project whose number differs before it changes
anything.

- In CI, `managed-cloud-workers.yml` impersonates
  `workers-identity/google`'s service account through the repository's
  OIDC token. Its `roles/container.admin` and `roles/compute.networkAdmin`
  are what these stages need, and it may act as the node service account
  and no other.
- Locally, an operator account with the same roles in the lab project:

  ```sh
  gcloud auth login --update-adc
  gcloud components install gke-gcloud-auth-plugin
  ```

`node_pool.service_account` is `workers-identity/google`'s
`node_service_account` output, which holds only
`roles/container.defaultNodeServiceAccount`; the module refuses the Compute
Engine default account, which holds Editor. The deployment stage, and the
coordinator's setup, authenticate to the cluster with
`gke-gcloud-auth-plugin`, which mints a token from the caller's gcloud
credentials for each connection; `roles/container.admin` makes the caller
a cluster administrator.

## Inputs

The coordinator's `--inputs google=/absolute/path` file is private (0600),
names the project and holds no credential. The coordinator adds `ownership`,
`cloud` and, for `deployment/`, `cluster_stage` and the values below, and
refuses inputs that set them:

```json
{
  "setup": {},
  "cloud": {"provider": "google",
            "identifiers": {"project_id": "<lab project>", "project_number": "<its number>", "location": "europe-north1"}},
  "cluster": {
    "cluster": {"mode": "create", "name": "iw-workers-lab", "kubernetes_version": "1.36", "release_channel": "REGULAR"},
    "network": {"mode": "create",
                "create": {"subnet_cidr": "10.80.0.0/20", "pods_cidr": "10.84.0.0/14", "services_cidr": "10.88.0.0/20"},
                "api_access": {"private": false, "authorized_cidrs": ["0.0.0.0/0"]}},
    "node_pool": {"name": "workers", "service_account": "<workers-identity/google's node_service_account>",
                  "machine_type": "e2-standard-4", "disk_type": "pd-balanced", "disk_size_gb": 100,
                  "node_locations": ["europe-north1-a", "europe-north1-b"], "total_min_nodes": 1, "total_max_nodes": 3}
  },
  "deployment": {
    "cluster": {"mode": "create", "name": "iw-workers-lab", "cluster_id": "lab-google", "kubernetes_version": "1.36",
                "node_pool": "workers"},
    "namespace": {"name": "iw-workers", "setup_owned": true},
    "installation": {"release_name": "workers", "crds": "owned"},
    "management_credentials_ref": {"name": "management", "id_key": "id", "secret_key": "secret"},
    "pools": [
      {"resource_name": "build", "mode": "Managed",
       "capacity": 2, "credentials_ref": "build-credentials", "settings": {"name": "GKE build"}},
      {"resource_name": "deploy", "mode": "Managed",
       "capacity": 2, "credentials_ref": "deploy-credentials", "settings": {"name": "GKE deploy"}}
    ],
    "resources": {
      "controller": {"requests": {"cpu": "100m", "memory": "256Mi", "ephemeral-storage": "1Gi"},
                     "limits": {"cpu": "2", "memory": "1Gi", "ephemeral-storage": "13Gi"}},
      "runner": {"requests": {"cpu": "500m", "memory": "1Gi", "ephemeral-storage": "12Gi"},
                 "limits": {"cpu": "2", "memory": "4Gi", "ephemeral-storage": "12Gi"}},
      "storage": {"run_size": "12Gi", "controller_cache": "12Gi"}
    },
    "timeouts": {"readiness_seconds": 900}
  }
}
```

The coordinator sets:

- `server`: the platform's public origin, trusted through the system roots.
- Each Managed pool's `account` and `space`: the ID of the account onboarding
  creates, which the controller compares with its management key's account,
  and the ID of the run space.
- `module_revision`: this checkout's `HEAD` commit.
- `artifacts`: `revision`, `controller_image`, `bootstrap_image`,
  `runner_images` and `chart` of the `worker-artifacts.json` that
  `infraweave-lab run --worker-artifacts` names: a release's asset
  (`gh release download v<version> --pattern worker-artifacts.json`), or the
  `worker-artifacts` artifact of a `worker-artifacts.yml` run on `main`.
  `managed-cloud-workers.yml` downloads the run of the checkout's commit, or
  the latest successful one.

So the file holds only what stays fixed across commits and publishes: the
account, sizes and names. When this cloud hosts the suite's platform, the
file adds the `platform` section the [managed cloud runbook](../../../../../docs/testing/managed-cloud-platform.md#private-inputs)
shows.

Three `e2-standard-4` nodes stay within the batch's 16 vCPU bound, and a
100 GB `pd-balanced` boot disk leaves each node room for several 12 GiB runs once
GKE's system and eviction reservations are taken; the deployment stage's
check and `node_capacity` show the actual figure. The public endpoint must
admit wherever Terraform and the coordinator run: a GitHub-hosted runner has
no fixed address, so CI needs `0.0.0.0/0`, and IAM and Kubernetes RBAC still
authorize every request. A local run can narrow it to the operator's
address. The GHCR packages `artifacts` names must be public, because the
stage resolves the chart's version to its digest anonymously and refuses a
mismatch. Verify the signatures first, as the
[chart's README](../../../../../deploy/helm/infraweave-workers/README.md)
shows.

## Setup between the stages

The deployment stage consumes a namespace and Secrets that already exist;
it never reads Secret data or generates a key. With a `setup` section in the
inputs, the coordinator creates them between the stages and removes them
before destroying the cluster, as the
[managed cloud runbook](../../../../../docs/testing/managed-cloud-platform.md#cleanup-and-readback) describes. Each
Managed pool gets a fresh P-256 key in its `credentials_ref` Secret, and the
worker-pool-controller key onboarding mints goes into the
`management_credentials_ref` Secret. By hand, the same objects, from private
files and without printing them:

```sh
gcloud container clusters get-credentials iw-workers-lab --location europe-north1 --project "$project"
kubectl create namespace iw-workers
kubectl label namespace iw-workers io.infraweave.lab.owner="$owner"
kubectl -n iw-workers create secret generic management \
  --from-file=id="$private/management-id" --from-file=secret="$private/management-secret"
kubectl -n iw-workers create secret generic build-credentials --from-file=privateKey="$private/build.pem"
kubectl -n iw-workers create secret generic deploy-credentials --from-file=privateKey="$private/deploy.pem"
```

with `KUBECONFIG` pointing at a private file first, since `get-credentials`
writes there.

## Apply, run and destroy

The coordinator runs both stages under one owner:

```sh
infraweave-lab run workers-google --fips --directory /private/tmp/new-gke-run \
  --worker-artifacts /private/tmp/worker-artifacts.json \
  --server-image /private/tmp/server-image.json \
  --cloud-inputs google=/private/tmp/google.json
```

By hand, each stage takes the same sequence with its own private paths:

```sh
terraform -chdir=test/terraform/cloud/workers/google/cluster init -input=false -lockfile=readonly \
  -backend-config=bucket="$state_bucket" -backend-config=region="$state_region" \
  -backend-config=profile="$state_profile" -backend-config=key="runs/$owner/google/cluster/terraform.tfstate" \
  -backend-config=encrypt=true -backend-config=use_lockfile=true
terraform -chdir=test/terraform/cloud/workers/google/cluster plan -input=false \
  -var-file="$private/cluster.tfvars.json" -out="$private/cluster.tfplan"
terraform -chdir=test/terraform/cloud/workers/google/cluster apply -input=false "$private/cluster.tfplan"
terraform -chdir=test/terraform/cloud/workers/google/cluster output -json cluster > "$private/cluster.json"
```

The deployment stage's variables add `cluster_stage` from that output. A
regional GKE cluster takes about 10 minutes to create, and its node pool a
few more.

Readback after apply:

```sh
gcloud container clusters describe iw-workers-lab --location europe-north1 --project "$project" \
  --format='value(status,currentMasterVersion,autopilot.enabled,privateClusterConfig.enablePrivateNodes)'
terraform -chdir=test/terraform/cloud/workers/google/deployment output -json node_capacity
kubectl -n iw-workers get workerpools,workers,pods -o wide
kubectl -n iw-workers get workerpools -o jsonpath='{range .items[*]}{.metadata.name} {.status.poolID} {.status.registered}{"\n"}{end}'
```

Destroy runs in the reverse order. The chart's uninstall Job deletes the
WorkerPools and waits while the controller ends their runs and deregisters
their workers, so the deployment stage goes first, then the setup's Secrets
and namespace, then the cluster stage:

```sh
terraform -chdir=test/terraform/cloud/workers/google/deployment destroy -input=false -var-file="$private/deployment.tfvars.json"
kubectl delete namespace iw-workers
terraform -chdir=test/terraform/cloud/workers/google/cluster destroy -input=false -var-file="$private/cluster.tfvars.json"
gcloud asset search-all-resources --scope=projects/"$project" --query="labels.io_infraweave_lab_owner=$owner"
gcloud container clusters describe iw-workers-lab --location europe-north1 --project "$project"   # NOT_FOUND
gcloud compute networks describe iw-workers-lab --project "$project"                                # was not found
gcloud compute routers describe iw-workers-lab --region europe-north1 --project "$project"         # was not found
```

Absence needs both the empty states and that readback; the coordinator's
`down` performs it. Deleting the cluster removes its nodes, their disks,
GKE's firewall rules and the CRDs with it. Existing mode destroys only the
release: the borrowed cluster, node pool, network and CRDs survive.

## Cost

While applied, in `europe-north1`: the regional cluster's management fee at
$0.10 an hour, one to three `e2-standard-4` nodes at about $0.15 an hour each
with their 100 GB `pd-balanced` disks, and Cloud NAT at a few cents an hour;
roughly $0.30 to $0.60 an hour in all, before data processing and egress.
Destroy both stages when the batch ends.
