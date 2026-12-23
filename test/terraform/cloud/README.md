# Cloud test labs

The infrastructure that decision 0016's scheduled cloud jobs run against, as
Terraform roots, one per job and cloud. Nothing here is part of infraweave or
its reference deployments (`deploy/`); it exists only so a scheduled
workflow on `main` can reach a real cloud through GitHub's OIDC token, with
no stored key.

Every cloud test runs in a dedicated account per cloud, which the
`landing-zone` roots create: an AWS account in the Organization, an Azure
subscription and a Google project. A maintainer applies `landing-zone`
first, with the credentials of the AWS account that becomes the
Organization's management account, a billing owner's sign-in or a billing
account and organization; every other root here applies into the account
it creates.

| Root | Job | Creates |
|---|---|---|
| `state/aws` | every root here | the state bucket in the management account, named by `state.bucket` in `bootstrap.yaml` unless its `bucket` input names another: versioned, encrypted, public access blocked, and a policy admitting only the `infraweave-lab-operator` user and the `admin_principal_arns`, over TLS, and, with `run_state_role_arn`, `workers-identity/aws`'s run-state role to the objects and listings under `runs/` alone, with no change to the bucket; under `runs/`, where each cloud run keeps its state and journal, noncurrent versions expire after 14 days and incomplete uploads after one; it keeps its own state too, is applied first by hand and later by `infraweave-lab bootstrap state/aws`, and is never destroyed |
| `landing-zone/aws` | every AWS root | the AWS Organization, with all features and no trusted services, which makes the applying account its management account and payer for the lab account; an organizational unit under the organization's root, or `parent_id`, holding one member account, `infraweave-lab`, whose `OrganizationAccountAccessRole` the management account assumes; a destroy closes the account only with `close_on_destroy` |
| `landing-zone/azure` | every Azure root | nothing: it adopts the existing lab subscription by `subscription_id` and records it and its tenant for the other Azure roots; the subscription holds the cloud tests' resources alone, and a destroy leaves it |
| `landing-zone/gcp` | every Google root | a project linked to `billing_account`, in `org_id` or `folder_id`, with no default network and the APIs the other roots use enabled; beside it, with the same billing account and parent, the federation project `federation_project_id`, where only `credential-federation/gcp` applies, with only the IAM, IAM Credentials, Security Token Service, Cloud Storage and Resource Manager APIs, and Data Access audit logs of the Security Token Service, IAM Credentials and Cloud Storage; Google IAM cannot hold pool and service account grants to names, so no CI, reaper or key-encryption identity lives there; the integration project `integration_project_id`, with the same parent, no billing account and only the IAM and IAM Credentials APIs, which holds nothing but the service accounts the servers create; a destroy deletes the projects only with `delete_on_destroy` |
| `dns/aws` | every platform root | the public Route 53 zone `infraweave-lab.weaveplatform.run` in the lab account, which the organization's registrar delegates to once, and an NS delegation for each zone in `child_zones` (`azure.` and `gcp.`); platforms borrow it through `route53_zone_id` |
| `dns/azure` | `azure` | the public zone `azure.infraweave-lab.weaveplatform.run`, in a resource group of its own; `dns/aws` delegates it through `child_zones`, and `azure` borrows it through `dns_zone` |
| `dns/gcp` | `gcp` | the Cloud DNS managed zone `gcp.infraweave-lab.weaveplatform.run`; `dns/aws` delegates it through `child_zones`, and `gcp` borrows it through `dns_managed_zone` |
| `aws` | `cross-cloud-workers`, the platform the AWS workers attach to | `infraweave all` as two ECS Fargate tasks behind an HTTPS load balancer on `domain_name`, RDS for PostgreSQL with IAM authentication, an S3 bucket and KMS keys for the KEK and signing, in a VPC with one NAT gateway |
| `azure` | `cross-cloud-workers`, the platform the Azure workers attach to | `infraweave all` as two Container Apps replicas with managed HTTPS ingress on `domain_name`, PostgreSQL Flexible Server with Entra authentication, a storage account and Key Vault keys for the KEK and signing, in a VNet |
| `gcp` | `cross-cloud-workers`, the platform the Google workers attach to | `infraweave all` as a Cloud Run service with two always-allocated instances behind an external HTTPS load balancer on `domain_name`, Cloud SQL with IAM authentication, a bucket and Cloud KMS keys for the KEK and signing, pulling GHCR through an Artifact Registry remote repository; with `cloud_identity`, the server's `cloud` section, so it signs in to every cloud as its service account, whose unique ID `platform.identity` outputs |
| `objectstore/gcp` | `object-storage-drivers` | a bucket that deletes objects after a day; a workload identity pool and provider admitting only this repository's `cloud-hosting-environments.yml` on `main` or a `cloud-run/` branch, in the `object-storage-drivers` environment; writer and deleter service accounts with decision 0020's custom roles |
| `objectstore/aws` | `object-storage-drivers` | a bucket that deletes objects (and incomplete multipart uploads) after a day; writer and deleter roles with decision 0020's grants, assumable only from the repository's `object-storage-drivers` environment through `workers-identity/aws`'s GitHub OIDC provider |
| `objectstore/azure` | `object-storage-drivers` | a resource group with a storage account that allows no shared keys and deletes blobs after a day; writer and deleter user-assigned identities with decision 0020's custom roles on the account, whose federated credentials admit only the repository's `object-storage-drivers` environment; nothing is registered in the tenant's directory |
| `workers-identity/aws` | `cross-cloud-workers` | the account's GitHub OIDC provider, which it alone owns and whose ARN `github_oidc_provider_arn` outputs; a role assumable only from the repository's `managed-cloud-platform` environment, for four-hour sessions, that builds EKS clusters, their VPC networking and log groups, and IAM roles under one path and name prefix that must carry the root's permissions boundary, which admits no IAM beyond instance profiles, service-linked roles and passing stage roles, and `sts:AssumeRole` and `sts:TagSession` on the integration roles alone, `credential-federation/aws`'s `iw-lab-*-fed-*` roles under its path (`AssumeIntegrationRoles`), in one region, and reads the quotas and owner tags preflight and cleanup check; a managed policy lets it apply `aws`'s `iwlab-*` resources, owner-tagged where the service authorizes on tags, and change records in the lab zone; another lets it apply `credential-federation/aws`: IAM OIDC providers carrying the owner tag, roles named `iw-lab-*-fed-*` under its path with its boundary, and SSM parameters under `/iw-lab-*/federation/`; with `gcp_service_accounts`, from `aws/cross-cloud-role`, an `infraweave-gcp-<name>` role per Google service account of a Google-hosted server or launcher, trusting `accounts.google.com` with that account's unique ID and allowed only to assume `gcp_assumable_roles`, by default the same `iw-lab-*-fed-*` roles; with `azure_tenant_id`, `azure_application_client_id` and `azure_managed_identities`, from `aws/cross-cloud-role`, an IAM OIDC provider of the tenant's v2.0 issuer listing that application, which the server's module call creates and every other process's trusts, and an `infraweave-azure-<name>` role per managed identity of an Azure-hosted server or launcher, trusting its object ID and allowed only to assume `azure_assumable_roles`, by default the same roles; with `entra_web_identity_roles`, the account's outbound identity federation, whose issuer `web_identity_issuer` outputs, and `sts:GetWebIdentityToken` for Entra's audience alone on those roles; and `infraweave-lab-run-state`, the one role that reads, writes and deletes objects under the state bucket's `runs/` prefix and nothing else there, for one-hour sessions, assumable only by the CI role and `infraweave-lab-reaper`; and `iw-workers-server`, the aws server's stable role from `aws/server-identity`, trusting ECS tasks of the account, which every run's task borrows and grants itself one inline policy named for its owner, and which is always allowed `sts:GetWebIdentityToken` for Entra's audience and, with `gcp_server_provider`, for that provider's audience alone, and `sts:AssumeRole` and `sts:TagSession` on the `iw-lab-*-fed-*` roles; and `iw-workers-launcher`, the stable role of every EKS worker pool's launchers, built as `deploy/terraform/examples/aws/worker-pool-launcher-identity` builds one, trusting EKS Pod Identity for the account's worker clusters, which may assume `launcher_assumable_roles`, by default the `iw-lab-*-fed-*` roles, and ask for web identity tokens for Entra's audience and, with `federation_project_number`, for the `worker-aws` providers of the federation project's `iwfed-*` pools alone; its policy is this root's alone, so it sits outside the stage path with no boundary, and the CI role may only pass it to EKS Pod Identity and read it |
| `workers-identity/azure` | `cross-cloud-workers` | a resource group for the worker stages; a user-assigned identity, in a resource group of its own, whose federated credential admits only the repository's `managed-cloud-platform` environment, with Contributor on the worker group, the right to assign AKS's roles there to managed identities, and quota, inventory and cluster reads on the subscription; a second group `azure` builds in, where it is Contributor, defines roles and assigns any but the privileged ones, and DNS Zone Contributor on the lab zone; the Entra operator application `infraweave lab operator` from `azure/operator-application`, single tenant and issuing v2.0 access tokens, whose service principal holds `Application.ReadWrite.OwnedBy` on Microsoft Graph, so it owns the applications integrations register on every hosting environment, and whose object ID and client ID `operator_application` outputs; a federated credential on that application for the azure server identity, per Google-hosted server in `gcp_service_accounts`, per AWS-hosted server role in `aws_roles` under `aws_web_identity_issuer`, and, with `platform_federation_issuer`, one for a server's own `infraweave.server` assertions, so every server signs in as it with no secret, and none for a GitHub job; and `infraweave-lab-server`, the azure server's stable user-assigned identity from `azure/server-identity`, which the CI identity may assign to the platform and which holds no Microsoft Graph permission; and `infraweave-lab-launcher`, the stable user-assigned identity of every AKS worker pool's launchers, with no role assignment and no Microsoft Graph permission, on which the CI identity may read and write federated credentials, one per worker deployment, and nothing else; and the grant principal `infraweave lab grant principal`, an Entra application whose one federated credential admits the same environment, which owns no application, holds no Microsoft Graph permission, may only create service principals through the custom directory role `infraweave lab consent`, and may only assign and remove Storage Blob Data Reader to service principals on the worker group, through which a `cloud-credential-federation` run's grant steps consent to an integration's application and grant it its relying party; `grant_inputs` is its `grantPrincipal` key |
| `workers-identity/gcp` | `cross-cloud-workers` | a workload identity pool and provider admitting only the one workflow file its `workflow` variable names, on `main` or a `cloud-run/` branch in the `managed-cloud-platform` environment; a service account with GKE, network, asset inventory and `gcp` roles on the project that may act only as the node service account and the platform service account the root also creates, and DNS admin on the lab zone; on `landing-zone/gcp`'s federation project alone, Workload Identity Pool Admin, Service Account Admin, Storage Admin, Cloud Asset Viewer and Service Usage Consumer, which apply and destroy `credential-federation/gcp` there; from `gcp/integration-project`, Service Account Admin and Token Creator in `landing-zone/gcp`'s integration project alone, where the servers create the `iw-` service accounts of Google Cloud integrations, for the platform service account and the installation service account `infraweave-lab-installation`, which lives in the lab project, and none in the lab project; and a second pool, `infraweave-lab-servers`, in the lab project, with a provider per other cloud's server, `aws-server` trusting `aws_web_identity_issuer` for `aws_server_role_arn` alone and `azure-server` trusting the tenant's v2.0 issuer for `azure_server_principal_id` alone, each allowed to act as the installation service account; and `infraweave-lab-launcher`, the stable service account of every GKE worker pool's launchers, with no project role, which Workload Identity Federation for GKE grants to the controller's service account `iw-workers/workers-worker-controller` alone |
| `credential-federation/aws` | `cloud-credential-federation`, the relying parties on aws | an IAM OIDC provider for the deployment's issuer and a role per relying party, `<owner>-fed-<key>`, each allowed only `ssm:GetParameter` on its own String parameter `/<owner>/federation/<key>` of 32 random bytes: a granting and a refusing role for each credential issuing path; see [its README](credential-federation/aws/README.md) |
| `credential-federation/azure` | `cloud-credential-federation`, the relying parties on azure | in the worker stages' resource group of `workers-identity/azure`, which it only reads, a storage account named for the owner that allows no shared keys and a private container per relying party, each holding one blob of 32 random bytes; two user-assigned identities whose federated credentials trust the deployment's issuer for the exact subjects of one stack's runs, each Storage Blob Data Reader on its own container; the server-assumed and worker-assumed containers are granted to the integrations' applications at run time or never; see [its README](credential-federation/azure/README.md) |
| `credential-federation/gcp` | `cloud-credential-federation`, the relying parties on gcp | in `landing-zone/gcp`'s federation project, a workload identity pool, `iwfed-<short ID>`, with a provider admitting the deployment's issuer in the run space, a refusing twin for another space, a provider per attached worker pool admitting only its launcher's identity and a refusing one; two service accounts the token stack's runs and the launchers may impersonate; a bucket per relying party, each holding one object of 32 random bytes, read by its service account or, for `token-direct`, by the runs' federated principal; the server-assumed bucket is granted to the stack's service account at run time or never; see [its README](credential-federation/gcp/README.md) |
| `reaper-identity/aws` | the reaper, from `main` in no environment | `infraweave-lab-reaper`, a role assumable only by a job of the repository on `main`, by the token subject `repo:…:ref:refs/heads/main`, through `workers-identity/aws`'s GitHub OIDC provider, for two-hour sessions, that reads the account's inventory, deletes only resources carrying `io.infraweave.lab.owner` in one region (and the few kinds AWS cannot condition on a tag, each scoped by region, `iwlab-*` name or the lab zone instead: [the statements](reaper-identity/aws/README.md)), and assumes the run-state role to read and delete run state under `runs/`; it creates nothing; with `server_role_arn`, it may list and delete the inline policies on `workers-identity/aws`'s server role, which the reaper deletes only when the policy is named for a dead run, and never the role |
| `kek/gcp` | the `gcpkms` KEK and signing live tests, run by a maintainer | a key ring, `infraweave-ci`, with a symmetric CryptoKey, `kek`, an `EC_SIGN_P256_SHA256` CryptoKey, `signing`, and `RSA_SIGN_PKCS1_3072_SHA256` and `RSA_SIGN_PSS_3072_SHA256` CryptoKeys, `federation-pkcs1` and `federation-pss`, whose versions are destroyed a day after the key is; Cloud KMS never deletes a key ring, so a later apply adopts it; a workload identity pool and provider admitting only this repository's `key-encryption-keys` environment, whatever its workflow, and a service account, `infraweave-kek-ci`, with Encrypter/Decrypter on `kek` and Signer/Verifier and Public Key Viewer on the three signing keys, and nothing on the key ring or the project |
| `kek/azure` | the `azurekv` KEK and signing live tests, run by a maintainer | a resource group with a vault that authorizes through Azure RBAC and is purged when destroyed, an RSA key, `kek`, an EC key on P-256, `signing`, an RSA 3072 signing key, `federation`, and Key Vault Crypto Officer on the vault for whoever applies the root; a user-assigned identity, `infraweave-kek-ci`, whose federated credential admits only the repository's `key-encryption-keys` environment, with Key Vault Crypto User on the vault alone |
| `kek/aws` | `key-encryption-keys` on `aws`: the `awskms` key-encryption-key provider and signing backend live tests | three KMS keys, each deleted seven days after it is destroyed: a `SYMMETRIC_DEFAULT` key for `ENCRYPT_DECRYPT`, rotated yearly, which the key-encryption-key provider wraps data keys with, and an `ECC_NIST_P256` and an `RSA_3072` key for `SIGN_VERIFY`; a role, `infraweave-kek-ci`, assumable only from the repository's `key-encryption-keys` environment through `workers-identity/aws`'s GitHub OIDC provider, which may encrypt, decrypt and describe the first key and sign, verify, read the public key of and describe the other two, and no other key |
| `reaper-identity/azure` | the cloud resource reaper, from `main` in no environment | a user-assigned identity, `infraweave-lab-reaper`, in a resource group of its own, whose federated credential admits only a job of the repository on `main`; Reader on the subscription, a custom role that reads and deletes only in `run_resource_group_names` (`workers-identity/azure`'s worker and platform groups, never a `-ci-rg` group) and never deletes a lock, and a second that deletes only the A, CNAME and TXT record sets of the lab zone; and a custom directory role at the tenant scope that only reads Entra applications and their owners and deletes applications, through which `infraweave-lab reap` deletes only the integrations' Entra applications the operator application owns that are older than the longest run, listing them through Microsoft Graph's read-only `Application.Read.All`; and, with `launcher_identity_id`, a role that reads and deletes only the federated credentials on `workers-identity/azure`'s launchers' identity, assigned on that identity alone; see [its README](reaper-identity/azure/README.md) for why the scope, not the owner tag, is the limit, and why the directory role reaches the whole tenant |
| `reaper-identity/gcp` | the cloud resource reaper, from `main` in no environment | a workload identity pool and provider admitting only this repository's `cloud-resource-reaper.yml` on `main`, and no `cloud-run/` branch; a service account, `infraweave-lab-reaper`, with asset inventory and project reads, get, list and delete of the resource types a run creates, bucket and key version deletes that exclude `protected_bucket_names` and `kek/gcp`'s key ring by name, and record set deletes in the lab zone; in the federation project, a role of its own that lists and deletes workload identity pools, service accounts and buckets, and asset inventory reads; in the integration project, a role of its own that lists, reads and deletes service accounts alone; no create, update or policy-setting permission but `dns.changes.create`; see [its README](reaper-identity/gcp/README.md) for the one-time resources it could still delete |

Each one-time root signs in with its provider's own credentials (`gcloud
auth application-default login`, an AWS profile, `az login`) and takes
the rest from a `terraform.tfvars` that stays out of the repository. Its state
lives in the `state/aws` bucket under `<root>/<cloud>/terraform.tfstate`,
locked and versioned, which its backend reaches as the `infraweave-lab`
profile whatever credentials the provider uses. No backend block names
the bucket, so a lab can name its own: `init` takes it as
`-backend-config=bucket=<bucket>`, which `bootstrap` passes from its
`--state-bucket` setting, by default `state.bucket` in `bootstrap.yaml`,
and which a root run by hand passes too (`terraform init
-backend-config=bucket=infraweave-lab-tfstate` for this lab). The provider
lock files are committed, so every machine resolves the same provider
builds.

The twelve run roots, `aws`, `azure`, `gcp`, `workers/<cloud>/cluster`,
`workers/<cloud>/deployment` and `credential-federation/<cloud>`, declare `backend "s3" {}` too, and only a
cloud run applies them. `infraweave-lab run` hands each stage, as
`-backend-config` at `init`, the bucket its `--run-state` names, the key
`terraform.tfstate` below the stage's `runs/<owner>/hosting/` or
`runs/<owner>/<cloud>/cluster/` and `pool-deployment/` prefix, the
region, a lock file beside the state and the role `--run-state-role`
names, `infraweave-lab-run-state`, the one role that reaches `runs/`; no
stage applies a `credential-federation/<cloud>` root yet, so their
prefixes are not set. It
refuses a run root that declares another backend. With a `file:///`
run-state directory, as the fake cloud's fixture roots use, a root
declares the local backend.

`infraweave-lab bootstrap <root>/<cloud>` applies a root and writes the
secrets below from its outputs, as `bootstrap.yaml` maps them; the
[bootstrap runbook](../../../docs/testing/bootstrap.md#runbook) has the
order, the steps that stay manual, the move of local state into the
bucket and how a root is destroyed.

| Root | `terraform.tfvars` |
|---|---|
| `state/aws` | `admin_principal_arns`; optionally `bucket`, a second lab's state bucket name; for its later applies, `run_state_role_arn`, `workers-identity/aws`'s output of that name |
| `landing-zone/aws` | `email`, the new account's root user email, unique across AWS; optionally `parent_id` |
| `landing-zone/azure` | `subscription_id`, the dedicated lab subscription |
| `landing-zone/gcp` | `project_id`, unique across Google Cloud; `federation_project_id`, likewise and not `project_id`; `integration_project_id`, likewise and neither; `billing_account`; one of `org_id` and `folder_id` |
| AWS roots | `landing_zone_role_arn`, `landing-zone/aws`'s `role_arn`, which the provider assumes from the management account's credentials; for `objectstore/aws`, `github_oidc_provider_arn`, `workers-identity/aws`'s output of that name |
| Azure roots | `subscription_id`, `landing-zone/azure`'s `subscription_id` |
| Google roots | `project_id`, `landing-zone/gcp`'s `project_id` |
| `budget-alerts/azure` | `subscription_id`, `landing-zone/azure`'s `subscription_id`; `notification_emails`; optionally `monthly_limit`, in the subscription's billing currency |
| `budget-alerts/gcp` | also `project_number` and `federation_project_number`, `landing-zone/gcp`'s outputs of those names; `billing_account`; `notification_emails` |
| `dns/aws` | also `child_zones`: `{ azure = <dns/azure's name_servers>, gcp = <dns/gcp's name_servers> }` |
| `reaper-identity/aws` | also `lab_zone_id`, `dns/aws`'s `zone_id`, and `run_state_role_arn`, `workers-identity/aws`'s output of that name; `server_role_arn`, `workers-identity/aws`'s `server_role.arn` |
| `workers-identity/aws` | for the servers' trust, `azure_tenant_id`, `azure_application_client_id`, `workers-identity/azure`'s `operator_application.client_id`, and `azure_managed_identities = { server = <workers-identity/azure's server_identity.principal_id>, launcher = <workers-identity/azure's launcher_identity.principal_id> }`, with the same names' `client_id` in `azure_managed_identity_client_ids`; `gcp_service_accounts = { server = <workers-identity/gcp's server_service_account.unique_id>, launcher = <workers-identity/gcp's launcher_service_account.unique_id> }`; `gcp_server_provider`, `workers-identity/gcp`'s `server_providers.aws`; and `federation_project_number`, `landing-zone/gcp`'s output of that name |
| `workers-identity/azure` | for the servers' trust, `aws_web_identity_issuer` and `aws_roles = { server = <workers-identity/aws's server_role.arn> }`; `gcp_service_accounts = { server = <workers-identity/gcp's server_service_account.unique_id> }` |
| `workers-identity/gcp` | for the servers' trust, `aws_web_identity_issuer` and `aws_server_role_arn`, `workers-identity/aws`'s `web_identity_issuer` and `server_role.arn`; `azure_tenant_id`, `azure_operator_application_client_id` and `azure_server_principal_id`, `workers-identity/azure`'s `tenant_id`, `operator_application.client_id` and `server_identity.principal_id` |
| `reaper-identity/azure` | also `run_resource_group_names`, `lab_dns_zone_id`, `workers_resource_group_name`, `workers_location` and `operator_application_client_id`, from `workers-identity/azure`'s and `dns/azure`'s outputs, and `launcher_identity_id`, `workers-identity/azure`'s `launcher_identity.id`, as [its README](reaper-identity/azure/README.md) lists |
| `reaper-identity/gcp` | also `project_number`, `landing-zone/gcp`'s output of that name; `federation_project_id` and `federation_project_number` and `integration_project_id`, its outputs of those names; `lab_dns_managed_zone`, `dns/gcp`'s `dns_managed_zone`; `protected_bucket_names`, `[<objectstore/gcp's bucket>]` |
| `workers-identity/gcp` | also `federation_project_id`, `landing-zone/gcp`'s output of that name, and `integration_project_id`, likewise |

`budget-alerts/aws` is the spend backstop behind a run's own cleanup: a monthly budget (50 USD) and a daily budget (15 USD) on the lab account that e-mail the addresses in its `terraform.tfvars` at 50, 80 and 100 percent of actual spend and at 100 percent of forecast spend. The daily budget is the one that reports a cluster or NAT gateway left running. Budgets only notify; nothing is stopped or deleted.

`budget-alerts/azure` is the same backstop for the Azure lab subscription: a monthly budget (50 in the subscription's billing currency) that e-mails the same addresses at 50, 80 and 100 percent of actual spend and at 100 percent of forecast spend. Azure has no daily budget grain, so the monthly budget and the reaper are its backstop.
`budget-alerts/gcp` is the same backstop for the lab project and the credential federation project: a monthly budget (`monthly_limit`, 50 USD) on the billing account, filtered to `project_number` and `federation_project_number` together, that e-mails the addresses in its `terraform.tfvars` at 50, 80 and 100 percent of actual spend and at 100 percent of forecast spend. Its budget lives in the billing account rather than the project, so destroying the root needs billing permissions as well as the project's.

The lab zones are applied once and outlive every run. `dns/azure` and
`dns/gcp` go first, then `dns/aws` with their name servers in
`child_zones`. The organization's registrar then delegates
`infraweave-lab.weaveplatform.run` to `dns/aws`'s `name_servers`: one NS
delegation, through which the Azure and Google zones resolve too. A
platform creates and deletes only its own records in its zone.

`bootstrap` applies `landing-zone/aws` first, then the rest in
`bootstrap.yaml`'s order. It initializes each root in a private
directory, so `terraform output` in the root's own directory needs an
`init` there first; its outputs are the next roots' variables:

```sh
infraweave-lab bootstrap landing-zone/aws
cd test/terraform/cloud/landing-zone/aws
terraform init -lockfile=readonly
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
profile, `infraweave-lab`, which `objectstore/aws`, `kek/aws`,
`workers-identity/aws`, `budget-alerts/aws`, `dns/aws`,
`reaper-identity/aws` and `aws` run as:

```sh
AWS_PROFILE=infraweave-lab terraform plan -out=lab.tfplan
```

An AWS root's provider accepts only credentials that resolve to the
landing zone's account. Without `landing_zone_role_arn`, an AWS root
applies into the account of the caller's own credentials.

A root already applied elsewhere moves into its landing zone by being
destroyed with its current `terraform.tfvars` first, then applied with the
landing zone's values. Pointed at a new account with its old state, a root
finds none of its resources there, drops them from its state and creates
them again, and what it made in the old account stays behind.

The `objectstore` roots' outputs are the secrets of the
`object-storage-drivers` environment, which `infraweave-lab bootstrap`
writes and the `object-storage-drivers` capability profile files of
`cloud-hosting-environments.yml` read. None is a credential, but they
name the lab's accounts, and the public repository's logs mask secrets
and print variables. A missing secret fails the run in preflight, naming
it.

| Root | Output | Secret |
|---|---|---|
| `objectstore/aws` | `bucket`, `region` | `OBJECTSTORE_AWS_BUCKET`, `OBJECTSTORE_AWS_REGION` |
| | `roles.writer`, `roles.deleter` | `OBJECTSTORE_AWS_WRITER_ROLE`, `OBJECTSTORE_AWS_DELETER_ROLE` |
| `objectstore/gcp` | `bucket`, `workload_identity_provider` | `OBJECTSTORE_GCP_BUCKET`, `OBJECTSTORE_GCP_WORKLOAD_IDENTITY_PROVIDER` |
| | `service_accounts.writer`, `service_accounts.deleter` | `OBJECTSTORE_GCP_WRITER`, `OBJECTSTORE_GCP_DELETER` |
| `objectstore/azure` | `account_url`, `container` | `OBJECTSTORE_AZURE_ACCOUNT_URL`, `OBJECTSTORE_AZURE_CONTAINER` |
| | `tenant_id`, `subscription_id` | `OBJECTSTORE_AZURE_TENANT_ID`, `OBJECTSTORE_AZURE_SUBSCRIPTION_ID` |
| | `client_ids.writer`, `client_ids.deleter` | `OBJECTSTORE_AZURE_WRITER_CLIENT_ID`, `OBJECTSTORE_AZURE_DELETER_CLIENT_ID` |

The workflow's jobs run in the `object-storage-drivers` environment, whose
token subject the AWS and Azure trust admits; give the environment a
deployment branch rule that admits `main` and `cloud-run/*`. Each cloud runs the
contract as the writer, with the delete case replaced by one that asserts
the cloud refuses it, then as the deleter, which removes what it wrote;
the lifecycle rule clears the writer's objects.

The `workers-identity` roots' outputs are the secrets of
the `managed-cloud-platform` environment, which
`infraweave-lab bootstrap` writes. A run that selects a cloud with any of
these secrets unset fails preflight; no cloud is skipped. The hosted VCS
providers' test accounts are manual secrets of the same environment,
which `workers-identity/aws` lists. The `reaper-identity` roots' outputs
are repository secrets, beside the reaper's own hosted VCS credentials
under `repository.manual`: the reaper's job waits on no environment.

| Root | Output | Secret |
|---|---|---|
| `workers-identity/aws` | `role_arn`, `region` | `WORKERS_AWS_ROLE`, `WORKERS_AWS_REGION` |
| | `run_state_role_arn` | `WORKERS_AWS_RUN_STATE_ROLE` |
| `workers-identity/azure` | `client_id`, `tenant_id` | `WORKERS_AZURE_CLIENT_ID`, `WORKERS_AZURE_TENANT_ID` |
| | `subscription_id` | `WORKERS_AZURE_SUBSCRIPTION_ID` |
| `workers-identity/gcp` | `workload_identity_provider`, `service_account` | `WORKERS_GCP_WORKLOAD_IDENTITY_PROVIDER`, `WORKERS_GCP_SERVICE_ACCOUNT` |

Their other outputs are the bounds the worker stages build within, and go
into each cloud's `WORKERS_<CLOUD>_INPUTS` file rather than a secret of
their own. On AWS, `stage_scope` names the prefix every EKS cluster, IAM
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

The platform roots take the same bounds when the CI identity applies
them: `aws` takes `stage_scope` as its `role_scope`;
`azure` takes `platform_resource_group_name` as its
`resource_group_name`, with `register_resource_providers` false;
`gcp` takes `platform_service_accounts` as its
`service_accounts` and `platform_network` as its `network`, a network
that outlives every run because Cloud Run keeps a deleted service's
egress addresses reserved in its subnet for one to two hours. Each identity changes records only in the zone its
`lab_zone_id`, `lab_dns_zone_id` or `lab_dns_managed_zone` names, so those
are set once the `dns/` roots exist. A shared group or service account
holds one run's platform at a time.

The `kek` roots' outputs are the live tests' variables, which
`infraweave-lab bootstrap` writes as secrets of the `key-encryption-keys`
environment:

| Root | Output | Variable | Test |
|---|---|---|---|
| `kek/gcp` | `key_name` | `INFRAWEAVE_TEST_GCPKMS_KEY` | `TestE2EGCPKMSLive` in `crypt/kek/gcpkms` |
| | `signing_key` | `INFRAWEAVE_TEST_GCPKMS_SIGNING_KEY` | `TestE2EGCPKMSLive` in `crypt/signer/gcpkms` |
| | `federation_pkcs1_key` | `INFRAWEAVE_TEST_GCPKMS_FEDERATION_PKCS1_KEY` | `TestE2EGCPKMSLive` in `crypt/signer/gcpkms`, RS256 |
| | `federation_pss_key` | `INFRAWEAVE_TEST_GCPKMS_FEDERATION_PSS_KEY` | `TestE2EGCPKMSLive` in `crypt/signer/gcpkms`, PS256 |
| `kek/azure` | `key_url` | `INFRAWEAVE_TEST_AZUREKV_URL` | `TestE2EAzureKVLive` in `crypt/kek/azurekv` |
| | `signing_key_id` | `INFRAWEAVE_TEST_AZUREKV_SIGNING_KEY` | `TestE2EAzureKVLive` in `crypt/signer/azurekv` |
| | `federation_key_id` | `INFRAWEAVE_TEST_AZUREKV_FEDERATION_KEY` | `TestE2EAzureKVLiveRSA` in `crypt/signer/azurekv` |
| `kek/aws` | `key_arn` | `INFRAWEAVE_TEST_AWSKMS_KEY` | `TestE2EAWSKMSLive` in `crypt/kek/awskms` |
| | `signing_key_arn` | `INFRAWEAVE_TEST_AWSKMS_SIGNING_KEY` | `TestE2EAWSKMSLive` in `crypt/signer/awskms`, ES256 |
| | `federation_key_arn` | `INFRAWEAVE_TEST_AWSKMS_FEDERATION_KEY` | `TestE2EAWSKMSLive` in `crypt/signer/awskms`, RS256 and PS256 |

Each `kek` root also creates the environment's CI identity, which only a
job in `key-encryption-keys` can sign in as and which reaches that root's
own keys and nothing else: on AWS and Azure through a token subject that
names the environment, on Google Cloud through a provider condition that
names the repository ID and the environment and no workflow file. The
environment's deployment branch rule, `main` and `cloud-run/*`, decides
the refs. What a workflow signs in with is written as secrets of the
same environment:

| Root | Output | Secret |
|---|---|---|
| `kek/aws` | `role_arn`, `region` | `KEK_AWS_ROLE`, `KEK_AWS_REGION` |
| `kek/azure` | `client_id`, `tenant_id`, `subscription_id` | `KEK_AZURE_CLIENT_ID`, `KEK_AZURE_TENANT_ID`, `KEK_AZURE_SUBSCRIPTION_ID` |
| `kek/gcp` | `workload_identity_provider`, `service_account` | `KEK_GCP_WORKLOAD_IDENTITY_PROVIDER`, `KEK_GCP_SERVICE_ACCOUNT` |

`kek/aws` reads the account's GitHub OIDC provider, which
`workers-identity/aws` owns, so it applies after that root.

With `INFRAWEAVE_TEST_RECORD=1` as well, each Google and Azure live test
rewrites the recorded fixture its unit test replays, with the project and
vault names redacted and every UUID zeroed. The signing backends' replay
tests skip until their fixture is recorded.

The writer identity has no delete permission, so a case that asserts its
delete is refused proves `serve` needs none (decision 0005).

## Server identities

Each hosting environment's server runs as one identity that outlives every
run, so the other two clouds trust it by a name that never changes: on aws
the role `iw-workers-server` from `aws/server-identity`, on azure the
user-assigned identity `infraweave-lab-server` from
`azure/server-identity`, on gcp the platform service account. The
product's identity modules build every part of that trust, as a
customer's installation builds it: `aws/cross-cloud-role` the AWS roles of
the azure and gcp servers, `azure/operator-application` the operator
application every server signs in to Entra ID as, and
`gcp/integration-project` the Google grants, in `landing-zone/gcp`'s
integration project alone, which the aws and azure servers reach as the
installation service account. A run borrows the identity: `aws` takes it
as `task_role_name` and adds one inline policy named for the run's owner,
which the reaper deletes when that run is dead; `azure` takes it as
`identity_id`; `gcp` already runs as the platform service account.
`infraweave-lab` writes each server's `cloud` section from the three
clouds' `serverIdentity` and `serverTrust` inputs, and the
`server-cloud-trust` prerequisite fails preflight, naming the missing
input, when a hosting environment's row is incomplete.

The trust is circular, so the roots apply in this order: `landing-zone/gcp`
(the integration project), `workers-identity/aws` (the role and its
issuer), `workers-identity/azure` as a tenant administrator (the
identity, the operator application, its Graph app role and the
credentials for the azure identity and the aws role), `workers-identity/gcp`
(the integration project's grants and the server pool, from both
issuers), `workers-identity/aws` again (the azure and gcp roles, and the
gcp audience), then `reaper-identity/aws` with `server_role_arn`. After
each, `terraform output -json server_inputs` is that cloud's
`serverIdentity` and `serverTrust`, which go into its
`WORKERS_<CLOUD>_INPUTS` file.

## Launcher identities

Each worker pool cloud's launchers, the worker controller's Pods, run as
one identity that outlives every run, so a relying party trusts them by a
name that never changes. Each is built as the product's
`deploy/terraform/examples/<cloud>/worker-pool-launcher-identity` builds a
customer's: on aws the role `iw-workers-launcher`, bound to the
controller's service account by an EKS Pod Identity association; on azure
the user-assigned identity `infraweave-lab-launcher`, which reaches AWS,
through a federated credential named for the run's owner for the cluster's
OIDC issuer, while the pools declare the controller's Kubernetes service
account, which that run's Azure and Google Cloud relying parties trust; on gcp
the service account `infraweave-lab-launcher`, through Workload Identity
Federation for GKE. The `workers/<cloud>/deployment` stage makes the
binding, passes it to the worker module as `launcher_identity`, which
declares it as each WorkerPool's identity, and outputs it as
`launcher_identity`, which `infraweave-lab` records in the manifest's
workers entry. The azure and gcp launchers reach AWS through
`workers-identity/aws`'s `infraweave-azure-launcher` and
`infraweave-gcp-launcher` roles from `aws/cross-cloud-role`, and the aws
launcher reaches Entra ID and the federation project's `worker-aws`
providers with web identity tokens of its own. `infraweave-lab` writes
each deployment's `launcher` from the three clouds' `launcherIdentity`
inputs, and the `launcher-cloud-identity` prerequisite fails preflight,
naming the missing input, when a worker pool cloud's are incomplete. The
reaper deletes a dead run's credential on the azure identity.

An identity whose policy CI writes carries the stage boundary; one whose
policy only a maintainer root writes gets no IAM write from CI. The
server role takes each run's inline policy, so it is a stage role. The
launcher role's policy is `workers-identity/aws`'s alone, so it sits
outside the stage path with no boundary, and the CI role may only pass it
to EKS Pod Identity and read it.

The roots apply in the server identities' order, which already makes each
launcher identity before the roots that trust it: `workers-identity/aws`
(the launcher role), `workers-identity/azure` and `workers-identity/gcp`
(the launcher identity and service account), `workers-identity/aws` again
with `launcher` in `azure_managed_identities`,
`azure_managed_identity_client_ids` and `gcp_service_accounts` (the roles they federate to), then `reaper-identity/azure` with
`launcher_identity_id`. After each `workers-identity` root,
`terraform output -json launcher_inputs` is that cloud's
`launcherIdentity`, which goes into its `WORKERS_<CLOUD>_INPUTS` file.
`workers-identity/azure`'s `terraform output -json grant_inputs` is the
`grantPrincipal` key of `WORKERS_AZURE_INPUTS`.

## Worker hosting acceptance

The [managed Kubernetes worker hosting contract](../../../docs/implementation/worker-hosting-contracts.md)
specifies the `workers/{aws,azure,gcp}` roots and their shared modules
under `deploy/terraform/modules/workers/{aws,azure,gcp}`. Each cloud delivery
includes both its module and its real acceptance root, with separate
cluster/deployment state, reference-only Secrets, verified immutable artifacts,
explicit cloud IDs, owner/TTL inventory and ordered destroy plus cloud absence
readback. Existing shared infrastructure retains its external ownership.
[`workers/aws`](workers/aws) builds EKS Auto Mode hosting,
[`workers/azure`](workers/azure) AKS hosting with Entra ID authorization
and [`workers/gcp`](workers/gcp) regional GKE Standard hosting.

The general credential-discovery examples above do not apply to worker roots:
worker inputs explicitly name the cloud account/subscription/project, tenant
where applicable, region/location, network and cluster. The caller's short-lived
identity must match those IDs before mutation. Live applies keep the protected
environment and maintainer approval requirement from ADR 0020.

A cloud run applies these roots: each cloud's `cluster/` then `deployment/`
stage under one owner, with each stage's state in the S3 backend,
preflight of credentials and quota before any apply, and per-cloud cleanup
with cloud readback. A run
selecting a cloud whose root is not committed here fails preflight rather than
skipping. The roots have no runnable entry point until
`infraweave-lab run --hosting-environment <cloud>` exists.
