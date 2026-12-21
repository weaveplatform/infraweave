# AKS worker hosting acceptance

The Azure root of the [managed Kubernetes worker hosting contract](../../../../../docs/implementation/worker-hosting-contracts.md):
two stages, `cluster/` then `deployment/`, each with its own state, calling the
shared modules in [`deploy/terraform/modules/workers/azure`](../../../../../deploy/terraform/modules/workers/azure)
from this checkout. The workers attach to the platform scenario
([`platform/azure`](../../azure) or another cloud's), whose public HTTPS
endpoint they register with; this root deploys no server.

## What it creates

| Stage | Resources |
|---|---|
| `cluster/`, create mode | an AKS cluster in `cloud.identifiers.resource_group_name` with Entra ID authentication and Azure RBAC, local accounts and run command disabled, the OIDC issuer and workload identity enabled, Azure CNI Overlay with Cilium network policy, and an API server open to `api_access.authorized_cidrs` (or private); a `system` pool tainted for critical add-ons at a fixed size and an autoscaling Azure Linux user pool `node_pools.workers`; user-assigned control plane and kubelet identities with the Managed Identity Operator and Network Contributor assignments AKS needs; the caller's Azure Kubernetes Service RBAC Cluster Admin assignment on the cluster; and, with `network.mode` create, a VNet whose node subnet leaves only through a NAT gateway with a static public address. AKS creates the node resource group `<name>-nodes` with the scale sets, disks and load balancer, and deletes it with the cluster |
| `cluster/`, existing mode | nothing: it reads the cluster `existing_id` names back and requires it to run `kubernetes_version`, authorize through Entra ID and Azure RBAC, enforce a network policy, carry a Linux pool `node_pools.workers.name` of `node_pools.workers.vm_size` and place a pool in `network.existing.subnet_id` |
| `deployment/` | the `infraweave-workers` chart from GHCR at the version and manifest digest `worker-artifacts.json` publishes, into a namespace the setup already created, with the WorkerPools of `pools` |

The system pool's `CriticalAddonsOnly` taint keeps the controller and the runs
on the user pool, whose OS disk holds the runs' Pod-local storage and the
controller's staging cache. Given `launcher`, from the inputs'
`launcherIdentity`, `deployment/` adds a federated identity credential,
named for the run's owner, to `workers-identity/azure`'s launchers' identity
`infraweave-lab-launcher` for the cluster's OIDC issuer and the controller's
service account, labels the controller's Pods and annotates its service
account for AKS workload identity, and declares the identity as each
WorkerPool's. Destroying the stage removes the credential, and the reaper
removes one whose run is gone. Its `launcher_identity` output is the provider,
issuer, subject and AWS principal the coordinator records in the manifest's
workers entry. Without `launcher` the controller holds no Azure identity. The
run Pods hold none either way: the runs' Terraform is provider-free.

Every resource carries `ownership.labels` and `io.infraweave.lab.expires-at`
as tags. Role assignments take no tags; Terraform destroys them with their
scope's owner.

## Identity

Both stages use the caller's own Azure CLI sign-in, which must resolve to
the lab tenant and subscription that [`landing-zone/azure`](../../landing-zone/azure)
records: the provider asks for no other, the cluster module refuses a sign-in
that resolves elsewhere, and the coordinator's preflight compares
`az account show` with `cloud.identifiers`.

- In CI, the cloud run signs in as `workers-identity/azure`'s
  user-assigned identity, Contributor on the worker resource group with the
  right to assign exactly the roles above to managed identities and itself.
- Locally, `az login` as an operator who may do the same, with
  `"caller": {"principal_type": "User"}` in the cluster stage's inputs.

The cluster has no local account, so Kubernetes and Helm authenticate with
an Entra ID token that [kubelogin](https://github.com/Azure/kubelogin)
mints from the Azure CLI's sign-in on each connection; kubelogin must be on
`PATH` (CI installs the release pinned in `.github/kubelogin-version`). The
cluster stage assigns the caller Azure Kubernetes Service RBAC Cluster Admin
on the new cluster, and the deployment stage installs with that identity. In
existing mode the caller must already hold an equivalent assignment.

An existing node subnet must sit where the caller may assign Network
Contributor, which for the workers identity is the worker resource group;
the assignment is owned and destroyed with the cluster stage, and the subnet
survives.

## Inputs

The `--cloud-inputs azure=/absolute/path` file, the `WORKERS_AZURE_INPUTS`
secret, is private (0600),
names the tenant and subscription and holds no credential. infraweave-lab
adds `ownership`, `cloud` and, for `deployment/`, `cluster_stage` and the
values below, and refuses inputs that set them:

```json
{
  "setup": {},
  "cloud": {"tenant_id": "<lab tenant>", "subscription_id": "<landing-zone/azure's subscription_id>",
            "location": "uksouth", "resource_group_name": "infraweave-workers-lab-rg"},
  "cluster": {
    "cluster": {"mode": "create", "name": "iw-workers-lab", "kubernetes_version": "1.35"},
    "network": {"mode": "create", "create": {"vnet_cidr": "10.90.0.0/22"},
                "pod_cidr": "10.244.0.0/16", "service_cidr": "10.245.0.0/16",
                "api_access": {"private": false, "authorized_cidrs": ["0.0.0.0/0"]}},
    "node_pools": {
      "system": {"vm_size": "Standard_D2ds_v5", "node_count": 2},
      "workers": {"name": "workers", "vm_size": "Standard_D4ds_v5", "min_count": 1, "max_count": 3,
                  "os_disk_size_gb": 128}
    },
    "caller": {"principal_type": "ServicePrincipal"}
  },
  "deployment": {
    "cluster": {"mode": "create", "name": "iw-workers-lab", "cluster_id": "lab-azure", "kubernetes_version": "1.35"},
    "namespace": {"name": "iw-workers", "setup_owned": true},
    "installation": {"release_name": "workers", "crds": "owned"},
    "management_credentials_ref": {"name": "management", "id_key": "id", "secret_key": "secret"},
    "pools": [
      {"resource_name": "build", "mode": "Managed",
       "capacity": 2, "credentials_ref": "build-credentials", "settings": {"workerPoolName": "AKS build"}},
      {"resource_name": "deploy", "mode": "Managed",
       "capacity": 2, "credentials_ref": "deploy-credentials", "settings": {"workerPoolName": "AKS deploy"}}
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
- `launcher`: the azure inputs' `launcherIdentity` (`id`, `clientId`,
  `principalId`) and the AWS role it federates to, the aws inputs'
  `launcherIdentity.hostRoleArns.azure`, with the audience of the operator
  application, once the inputs complete every worker pool cloud's launcher,
  as `docs/testing/bootstrap.md` describes; otherwise none.
- Each Managed pool's `account` and `space`: the ID of the account onboarding
  creates, which the controller compares with its management key's account,
  and that account's top space by slug.
- `module_revision`: this checkout's `HEAD` commit.
- `artifacts`: `revision`, `controller_image`, `bootstrap_image`,
  `runner_images` and `chart` of the `worker-artifacts.json` the cloud run is
  given: a release's asset
  (`gh release download v<version> --pattern worker-artifacts.json`), or the
  `worker-artifacts` artifact of a `worker-artifacts.yml` run on `main`.
- `coverage`: `true` on an `infraweave-lab run --coverage`, which puts the
  `-cover` worker image in `controller_image`; the chart then runs a
  `coverage` sidecar beside each controller, sharing its process namespace
  and a `/coverage` volume the controller writes `GOCOVERDIR` to, and
  `infraweave-lab` archives each controller Pod's coverage after every
  capability profile with `kubectl exec … infraweave-coverflush archive`,
  waiting for the controller to restart and the Deployment to be Available
  before the next Pod. `false`, the default, renders the chart as without
  it.
- `fips140`: `only` on an `infraweave-lab run --fips`, passed to the
  module's `fips140` and so to the chart's `controller.fips140`, which sets
  the controller's `GODEBUG=fips140=only`. `on` sets that mode, and `off`,
  the default, leaves the chart's default, `on`.

So the file holds only what stays fixed across commits and publishes: the
account, sizes and names. The file's
`hosting` section holds the variables of the [`azure`](../../azure) hosting
deployment root and the zone the deployment's domain lives in, which a run
this cloud hosts requires. A run another cloud hosts checks the section by
the same rules and leaves it unused, so one file per cloud serves every
hosting environment. The keys, and the identity keys the bootstrap
outputs add, are listed in
[the inputs section](../../../../../docs/testing/provisioned-test-infrastructure.md#inputs).

`kubernetes_version` is an AKS minor the location supports
(`az aks get-versions --location uksouth`); AKS picks its newest patch, which
the stages record. The Pod and Service ranges must not overlap the VNet or
anything it peers with. Two system nodes of 2 vCPUs and at most three user
nodes of 4 vCPUs stay within the `workers-azure` run's 16-vCPU bound. The
public endpoint must admit wherever Terraform and the coordinator run: a
GitHub-hosted runner has no fixed address, so CI states `0.0.0.0/0`, which
AKS takes as no allow list, and Entra ID still authenticates every request. A
local run can narrow it to the operator's address. The GHCR packages
`artifacts` names must be public, because the stage resolves the chart's
version to its digest anonymously and refuses a mismatch. Verify the
signatures first, as the [chart's README](../../../../../deploy/helm/infraweave-workers/README.md)
shows.

## Setup between the stages

The deployment stage consumes a namespace and Secrets that already exist;
it never reads Secret data or generates a key. With a `setup` section in the
inputs, the coordinator creates them between the stages, through a private
kubeconfig whose user runs kubelogin, and removes them before destroying the
cluster. Every setup file is a private (0600) JSON file of at most 16 KiB, and
Secret documents reach `kubectl apply` on standard input, so no value
reaches a command line. Cleanup removes them after the deployment stage
and before the cluster stage, reading each back as absent. Each Managed pool gets a fresh P-256 key in its `credentials_ref`
Secret; the controller registers its public half, and the
`management_credentials_ref` Secret holds the worker-pool-controller key
onboarding minted. By hand, the same objects, from private files and without
printing them:

```sh
az aks get-credentials --resource-group infraweave-workers-lab-rg --name iw-workers-lab --file "$private/kubeconfig"
kubelogin convert-kubeconfig --login azurecli --kubeconfig "$private/kubeconfig"
export KUBECONFIG="$private/kubeconfig"
kubectl create namespace iw-workers
kubectl label namespace iw-workers io.infraweave.lab.owner="$owner"
kubectl -n iw-workers create secret generic management \
  --from-file=id="$private/management-id" --from-file=secret="$private/management-secret"
kubectl -n iw-workers create secret generic build-credentials --from-file=privateKey="$private/build.pem"
kubectl -n iw-workers create secret generic deploy-credentials --from-file=privateKey="$private/deploy.pem"
```

## Apply, run and destroy

These roots have no runnable entry point until
`infraweave-lab run --hosting-environment azure` exists. By hand, each stage takes the same sequence with its own private paths:

```sh
terraform -chdir=test/terraform/cloud/workers/azure/cluster init -input=false -lockfile=readonly \
  -backend-config=path="$private/cluster.tfstate"
terraform -chdir=test/terraform/cloud/workers/azure/cluster plan -input=false \
  -var-file="$private/cluster.tfvars.json" -out="$private/cluster.tfplan"
terraform -chdir=test/terraform/cloud/workers/azure/cluster apply -input=false "$private/cluster.tfplan"
terraform -chdir=test/terraform/cloud/workers/azure/cluster output -json cluster > "$private/cluster.json"
```

The deployment stage's variables add `cluster_stage` from that output. An
AKS cluster with its user pool takes about 10 minutes to create; the chart's
first install waits while the autoscaler holds the user pool at
`min_count`.

Readback after apply:

```sh
az aks show --resource-group infraweave-workers-lab-rg --name iw-workers-lab \
  --query '[provisioningState,powerState.code,currentKubernetesVersion,aadProfile.enableAzureRbac,disableLocalAccounts]'
az aks nodepool list --resource-group infraweave-workers-lab-rg --cluster-name iw-workers-lab \
  --query '[].[name,mode,vmSize,count,minCount,maxCount]' --output table
kubectl -n iw-workers get workerpools,workers,pods -o wide
kubectl -n iw-workers get workerpools -o jsonpath='{range .items[*]}{.metadata.name} {.status.poolID} {.status.registered}{"\n"}{end}'
```

Destroy runs in the reverse order. The chart's uninstall Job deletes the
WorkerPools and waits while the controller ends their runs and deregisters
their workers, so the deployment stage goes first, then the setup's Secrets
and namespace, then the cluster stage:

```sh
terraform -chdir=test/terraform/cloud/workers/azure/deployment destroy -input=false -var-file="$private/deployment.tfvars.json"
kubectl delete namespace iw-workers
terraform -chdir=test/terraform/cloud/workers/azure/cluster destroy -input=false -var-file="$private/cluster.tfvars.json"
az resource list --tag io.infraweave.lab.owner="$owner" --query '[].id'
az group list --tag io.infraweave.lab.owner="$owner" --query '[].id'
az aks show --resource-group infraweave-workers-lab-rg --name iw-workers-lab   # ResourceNotFound
az group show --name iw-workers-lab-nodes                                      # ResourceGroupNotFound
```

Absence needs both the empty states and that readback; the coordinator's
`down` performs it. Deleting the cluster removes its node resource group and
the CRDs with it. Existing mode destroys only the release: the borrowed
cluster, network and CRDs survive.

## Cost

While applied, in `uksouth`: the Standard tier control plane at $0.10 an
hour (`"sku_tier": "Free"` drops it, without the uptime SLA), two
`Standard_D2ds_v5` system nodes at about $0.11 each, one to three
`Standard_D4ds_v5` user nodes at about $0.23 each, and the NAT gateway and its
address at about $0.05; roughly $0.60 to $1.10 an hour in all, before disks,
data transfer and NAT processing. Destroy both stages when the run ends.
