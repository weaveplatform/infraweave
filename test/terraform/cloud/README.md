# Cloud test labs

These Terraform roots support the scheduled and pre-release Go lab suites.
GitHub uses short-lived OIDC credentials from the protected environments
listed in [bootstrap.yaml](bootstrap.yaml).

Every cloud test runs in a dedicated account per cloud, which the
`landing-zone` roots create: an AWS account in the Organization, an Azure
subscription and a Google project. A maintainer applies `landing-zone`
first, with the credentials of the AWS account that becomes the
Organization's management account, a billing owner's sign-in or a billing
account and organization; every other root here applies into the account
it creates.

| Root | Job | Creates |
|---|---|---|
| `state/aws` | every root here | the versioned, encrypted state bucket `infraweave-lab-tfstate` in the management account, with access limited to the maintainer principals and the optional CI role scoped to `runs/`; the bucket keeps its own state and Terraform protects it from deletion |
| `landing-zone/aws` | every AWS root | the AWS Organization, with all features and no trusted services, which makes the applying account its management account and payer for the lab account; an organizational unit under the organization's root, or `parent_id`, holding one member account, `infraweave-lab`, whose `OrganizationAccountAccessRole` the management account assumes; a destroy closes the account only with `close_on_destroy` |
| `landing-zone/azure` | every Azure root | a subscription, `infraweave-lab`, created through a subscription alias at `billing_scope_id`; a destroy cancels it only with `cancel_on_destroy` |
| `landing-zone/google` | every Google root | a project linked to `billing_account`, in `org_id` or `folder_id`, with no default network and the APIs the other roots use enabled; a destroy deletes it only with `delete_on_destroy` |
| `aws` | `workers-aws` and `workers-multicloud` | two ECS Fargate tasks behind an API Gateway HTTPS endpoint and private load balancer, RDS for PostgreSQL with IAM authentication, S3 and KMS |
| `azure` | `workers-azure` and `workers-multicloud` | two Azure Container Apps replicas on their generated HTTPS hostname, PostgreSQL Flexible Server with Entra authentication, Azure Storage and Key Vault |
| `google` | `workers-google` and `workers-multicloud` | two Cloud Run instances on their generated HTTPS hostname, Cloud SQL with IAM authentication, Cloud Storage and Cloud KMS |
| `workers-identity/aws` | worker suites | the OIDC role for `workers-cloud` with scoped EKS, IAM, networking, logging and API Gateway permissions, inventory and quota reads, and optional federation for cross-cloud launchers |
| `workers-identity/azure` | worker suites | a managed identity for `workers-cloud` with dedicated worker and server resource groups, scoped AKS and role assignment permissions, subscription quota and inventory reads, and optional federated credentials on an existing Entra application |
| `workers-identity/google` | worker suites | a workload identity pool and provider for `workers-cloud`, and scoped CI, GKE node and server service accounts |
| `objectstore-identity/{aws,azure,google}` | `objectstore-cloud` | OIDC identities that create and remove a storage fixture per run and separate writer and deleter identities for the contract |
| `kek-identity/{aws,azure,google}` | `kek-cloud` | OIDC identities that create and remove per-run keys and authorize the KEK and signing contracts |
| `objectstore/{aws,azure,google}/run` | `objectstore-cloud` | a run-owned object store and its access grants |
| `kek/{aws,azure,google}/run` | `kek-cloud` | run-owned KEK and signing fixtures |

Each one-time root signs in with its provider's own credentials (`gcloud auth
application-default login`, an AWS profile, `az login`) and takes the rest
from a `terraform.tfvars` that stays out of the repository. Its state
lives in the `state/aws` bucket under `<root>/<cloud>/terraform.tfstate`,
locked and versioned, which its backend reaches as the `infraweave-lab`
profile whatever credentials the provider uses; the provider lock files
are committed, so every machine resolves the same provider builds.
`infraweave-lab bootstrap <root>/<cloud>` applies a root and writes the
secrets below from its outputs, as `bootstrap.yaml` maps them; the
[bootstrap runbook](../../../docs/testing/bootstrap.md#runbook) has the
order, the steps that stay manual, the move of local state into the
bucket and how a root is destroyed.

| Root | `terraform.tfvars` |
|---|---|
| `landing-zone/aws` | `email`, the new account's root user email, unique across AWS; optionally `parent_id` |
| `landing-zone/azure` | `subscription_id`, an existing subscription to sign in through; `billing_scope_id`, the invoice section, enrollment account or partner customer to bill |
| `landing-zone/google` | `project_id`, unique across Google Cloud; `billing_account`; one of `org_id` and `folder_id` |
| AWS roots | `landing_zone_role_arn`, `landing-zone/aws`'s `role_arn`, which the provider assumes from the management account's credentials; for the AWS identity roots, the ARN of an existing GitHub OIDC provider, if the account has one, including one the other root created |
| Azure roots | `subscription_id`, `landing-zone/azure`'s `subscription_id` |
| Google roots | `project_id`, `landing-zone/google`'s `project_id` |

Each worker host uses its provider's managed HTTPS endpoint. The legacy
`dns/` roots and the top-level `objectstore/<cloud>` and `kek/<cloud>`
roots retain their original state keys for inventory and retirement.
See the [bootstrap runbook](../../../docs/testing/bootstrap.md#runbook).

```sh
infraweave-lab bootstrap workers-identity/aws
cd test/terraform/cloud/landing-zone/aws
terraform output
```

`landing-zone/aws` creates the Organization, so it runs with a standalone
account's credentials; an account that already manages an Organization
imports it first, with `terraform import aws_organizations_organization.lab
<organization ID>`, and reviews the next plan, which disables every
trusted service and policy type the root does not list. Organizations
refuses to delete an Organization while it holds a member account, so a
destroy that leaves the lab account behind leaves the Organization too.

The other AWS roots reach the lab account by assuming `role_arn`, which
STS refuses to a root user's credentials. The maintainer applies them as
`infraweave-lab-operator`, an IAM user of the management account created
outside Terraform, so neither it nor its access key is in any state. It has
no console password and one inline policy, `assume-lab`, allowing only
`sts:AssumeRole` and `sts:TagSession` on the lab account's
`OrganizationAccountAccessRole`; it can change nothing in the management
account. Its one access key lives only in the maintainer's local CLI
profile, `infraweave-lab`:

```sh
AWS_PROFILE=infraweave-lab terraform plan -out=lab.tfplan   # for example, from workers-identity/aws
```

An AWS root's provider accepts only credentials that resolve to the
landing zone's account. Without `landing_zone_role_arn`, an AWS root
applies into the account of the caller's own credentials.

A root already applied elsewhere moves into its landing zone by being
destroyed with its current `terraform.tfvars` first, then applied with the
landing zone's values. Pointed at a new account with its old state, a root
finds none of its resources there, drops them from its state and creates
them again, and what it made in the old account stays behind.

For each cloud, bootstrap writes the identity root's `config` output to
`LAB_FIXTURE_CONFIG_AWS`, `LAB_FIXTURE_CONFIG_AZURE` or
`LAB_FIXTURE_CONFIG_GOOGLE` in the matching `objectstore-cloud` or
`kek-cloud` environment. Both environments also require
`LAB_FIXTURE_RUN_STATE_ROLE` from `state/aws`. A selected cloud fails
preflight if its required secrets are missing.

The object store suite tests the writer's ability to store and read objects
and the provider's refusal to authorize a writer deletion. The deleter
then removes the objects. The KEK suite exercises wrap and unwrap, the
native signing backends and the federation signing algorithms.

The `workers-identity` roots' outputs are the secrets of
`managed-cloud-workers.yml`'s `workers-cloud` environment, which
`infraweave-lab bootstrap` writes. A batch that selects a cloud with any of
these secrets unset fails preflight; no cloud is skipped.

| Root | Output | Secret |
|---|---|---|
| `workers-identity/aws` | `role_arn`, `region` | `WORKERS_AWS_ROLE`, `WORKERS_AWS_REGION` |
| `workers-identity/azure` | `client_id`, `tenant_id` | `WORKERS_AZURE_CLIENT_ID`, `WORKERS_AZURE_TENANT_ID` |
| | `subscription_id` | `WORKERS_AZURE_SUBSCRIPTION_ID` |
| `workers-identity/google` | `workload_identity_provider`, `service_account` | `WORKERS_GOOGLE_WORKLOAD_IDENTITY_PROVIDER`, `WORKERS_GOOGLE_SERVICE_ACCOUNT` |

Their other outputs are the bounds the worker stages build within, and go
into its `WORKERS_<CLOUD>_INPUTS` JSON secret. On AWS, `stage_scope` names the prefix every EKS cluster, IAM
role and IAM policy, and every log group under `/aws/eks/`, must start
with, the path every role and policy must sit under, and the permissions
boundary every role must carry; the role creates no cluster without the
`io.infraweave.lab.owner` tag and deletes no VPC resource without it. On
Azure, `resource_group_name` and `location` are the stage identifiers; the
identity changes nothing outside that group, and the stages' provider
registers no resource providers, which applying the root does instead. On
Google, `node_service_account` is the account stage clusters run their
nodes as; the service account may act as no other, so a cluster that
names none is refused. Setting `grantable_roles` lets a stage grant those
project roles, and no others, to Kubernetes service accounts through
Workload Identity Federation for GKE.

Each worker host uses the same bounds as its CI identity. The AWS host
receives `stage_scope` as `role_scope`. The Azure host uses
`platform_resource_group_name` with `register_resource_providers` set to
false. The Google host uses `platform_service_accounts` and
`platform_network`. The Google network outlives runs while Cloud Run
releases its subnet's egress addresses after teardown.

The runner opens a run-scoped tunnel for Dex before applying the host.
It registers the callback once Terraform reports the host's public HTTPS
origin.

## Worker hosting acceptance

The [managed Kubernetes worker hosting contract](../../../docs/implementation/worker-hosting-contracts.md)
specifies the `workers/{aws,azure,google}` roots and their shared modules
under `deploy/terraform/modules/workers/{aws,azure,google}`. Each cloud delivery
includes both its module and its real acceptance root, with separate
cluster/deployment state, reference-only Secrets, verified immutable artifacts,
explicit cloud IDs, owner/TTL inventory and ordered destroy plus cloud absence
readback. Existing shared infrastructure retains its external ownership.
[`workers/aws`](workers/aws) builds EKS Auto Mode hosting,
[`workers/azure`](workers/azure) AKS hosting with Entra ID authorization
and [`workers/google`](workers/google) regional GKE Standard hosting.

The general credential-discovery examples above do not apply to worker roots:
worker inputs explicitly name the cloud account/subscription/project, tenant
where applicable, region/location, network and cluster. The caller's short-lived
identity must match those IDs before mutation. Live applies keep the protected
environment and maintainer approval requirement from ADR 0020.

The `workers-*` suites apply the hosting cloud root and each cloud's
`cluster/` and `deployment/` roots under one run owner. Each root receives
a distinct encrypted S3 state key and an S3 lockfile. Credentials, quota and
the selected Terraform roots are required during preflight. The Go
coordinator journals changes before each apply and retains recovery data
until Terraform teardown and provider readback are complete. See the
[managed cloud platform](../../../docs/testing/managed-cloud-platform.md).
