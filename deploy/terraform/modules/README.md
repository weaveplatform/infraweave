| `gcp/integration-project` | The integration project, `cloud.gcp.project`, a project of its own holding only the server's `iw-` service accounts, where alone the server holds Service Account Admin and Token Creator; and, for a server hosted on AWS or Azure, the installation service account and its workload identity pool in another project. |
# Terraform modules

The product's Terraform modules. Each holds its own README with its inputs
and outputs.

## Workers

| Module | What it does |
|---|---|
| `workers/aws`, `workers/azure`, `workers/gcp` | Install the `infraweave-workers` chart and its worker pools into an EKS, AKS or GKE cluster; each `cluster/` submodule creates the cluster or reads an existing one. |

## Installation identities

The cloud identities an installation's server process modes run as, and the
trust the other clouds give them. Each `server-identity` creates one
identity per process mode, or takes existing ones, grants the integration
grants, and outputs per process mode the issuer and subject the other
clouds' trust names; the target clouds' modules take those outputs.

| Module | What it does |
|---|---|
| `aws/server-identity` | An IAM role per process mode, assumed by EKS Pod Identity or another AWS service, that may assume the AWS integrations' roles and, with `outbound_web_identity`, ask STS for web identity tokens. |
| `azure/server-identity` | A user-assigned managed identity per process mode with a federated credential per AKS service account, holding no Microsoft Graph permission. |
| `gcp/server-identity` | A service account per process mode in the hosting project, bound to its GKE service account, granted nothing in any project. |
| `aws/cross-cloud-role` | The AWS role of each server or launcher identity hosted on Azure or Google Cloud, trusting exactly its subject, that may only assume the AWS integrations' roles. |
| `azure/operator-application` | The installation's one operator application, which every server signs in to Entra ID as and which owns every integration application, holding Microsoft Graph's `Application.ReadWrite.OwnedBy` alone and one federated credential per server identity. |
| `gcp/integration-project` | The integration project, `cloud.gcp.project`: a project of its own holding only the server's `iw-` service accounts, the one project where the server holds Service Account Admin and Token Creator; and, for a server hosted on AWS or Azure, the installation service account and its workload identity pool in another project. |

## Examples

`../examples/<cloud>/worker-pool-launcher-identity`, for `aws`, `azure` and
`gcp`: a private worker pool whose launchers have a cloud identity, built
around the worker module and, where the launchers reach AWS from Azure or
Google Cloud, `aws/cross-cloud-role`.

`make terraform-test-deploy-modules` validates and runs the `terraform test`
files of every module and example with a `tests/` directory, against mock
providers.
