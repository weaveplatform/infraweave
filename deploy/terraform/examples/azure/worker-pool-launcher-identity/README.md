# azure/worker-pool-launcher-identity

An example to copy: a private worker pool on AKS whose launchers have a
cloud identity. It creates one user-assigned managed identity with a
federated identity credential for the cluster's OIDC issuer and the
worker controller's service account, sets the service account's
`azure.workload.identity/client-id` annotation and the controller Pod's
`azure.workload.identity/use` label, and calls the product worker module
(`deploy/terraform/modules/workers/azure`) with it as `launcher_identity`.
With `aws_role`, it also creates the identity's AWS role with
`aws/cross-cloud-role`. The identity stays yours, as Spacelift leaves a
private worker's identity to its customer.

## What the launchers may do, and never hold

The identity may present its own token to the applications of Azure
integrations with `WORKER_IDENTITY` and to workload identity providers you
write. With `aws_role`, its AWS role trusts exactly the identity's
principal ID, through an IAM OIDC provider of the tenant's v2.0 issuer
(its own, or the account's existing one with `aws_role.existing_oidc_provider_arn`)
listing the identity's client ID, with a token issued for
`entra_audience_client_id`, and may only assume, and tag the
sessions of, `aws_role.worker_integration_role_arns`.

The identity holds no role assignment and no Microsoft Graph permission,
no Google IAM administration, and no grant on the installation's storage,
database, secrets or keys. Run Pods get no cloud identity: only the
controller's service account is bound to the identity.

## What your integrations trust

- An AWS integration with `WORKER_CREDENTIALS`: its role's trust names
  `aws_role_arn`, with the `sts:ExternalId` condition the integration
  shows.
  An integration that tags its sessions also needs a separate statement
  that allows the same principal `sts:TagSession` without that condition,
  which is no condition key of `sts:TagSession`.
- A `WORKER_IDENTITY` integration, an Entra application or a workload
  identity pool provider you write: `pool_identity`, the tenant's v2.0
  issuer and the identity's principal ID as `sub`.

Every pool of the release declares `pool_identity` as its `identity`
unless its settings declare one of their own.

## Before you apply

- The cluster runs its OIDC issuer and the workload identity webhook.
- An identity holds at most 20 federated credentials: one per cluster and
  service account it is given to.
- Terraform configures the AWS provider even with `aws_role` null; a pool
  that never reaches AWS can drop `aws.tf` and the provider block.

## Inputs

The worker module's inputs pass through unchanged (`workers_variables.tf`).
The launcher's own:

| Name | Default | Meaning |
|---|---|---|
| `launcher` | `{}` | The identity's `name` (`infraweave-worker-launcher`), `resource_group_name` and `location`, by default the cluster's. |
| `aws_role` | `null` | `{account_id, region, name_prefix, role_scope, worker_integration_role_arns, existing_oidc_provider_arn}` for a pool that serves AWS integrations. `existing_oidc_provider_arn` names the tenant's IAM OIDC provider when the account already holds one, such as an Azure-hosted server's `oidc_provider_arns` from `aws/cross-cloud-role`, and must list the launcher identity's own client ID: the first apply creates the identity and stops at the provider, whose owner then adds `launcher_client_id`. |
| `entra_audience_client_id` | `null` | The client ID of the Entra application the identity's tokens for AWS are issued for. Required with `aws_role`. |

## Outputs

| Name | Value |
|---|---|
| `pool_identity` | `{provider = "AZURE_MANAGED_IDENTITY", issuer, subject}`, the identity each pool declares |
| `aws_role_arn` | the launchers' AWS role, or null |
| `launcher_identity` | what the example passes the worker module |
| `launcher_client_id` | the identity's client ID, which the tenant's IAM OIDC provider lists |
| `hosting` | the worker module's `hosting` output |

`make terraform-test-deploy-modules` runs `tests/` against mock providers.
