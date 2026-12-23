# gcp/worker-pool-launcher-identity

An example to copy: a private worker pool on GKE whose launchers have a
cloud identity. It creates one Google service account, grants the worker
controller's Kubernetes service account `roles/iam.workloadIdentityUser`
on it through the cluster project's workload pool, sets the
`iam.gke.io/gcp-service-account` annotation, and calls the product worker
module (`deploy/terraform/modules/workers/gcp`) with it as
`launcher_identity`. With `aws_role`, it also creates the account's AWS
role with `aws/cross-cloud-role`. The identity stays yours, as Spacelift
leaves a private worker's identity to its customer.

Only a Kubernetes service account bound to a Google service account this
way can ask the GKE metadata server for an ID token; the direct principal
form of Workload Identity Federation cannot.

## What the launchers may do, and never hold

The account may present its own ID token to workload identity providers
you write. With `aws_role`, its AWS role trusts `accounts.google.com` for
exactly the account's unique ID and may only assume, and tag the sessions
of, `aws_role.worker_integration_role_arns`.

The account holds no project role, no Google IAM administration, no
Microsoft Graph permission, and no grant on the installation's storage,
database, secrets or keys. Run Pods get no cloud identity: only the
controller's service account may act as the account.

The workload pool names a Kubernetes service account by namespace and
name alone, in any cluster of the project, so a project whose other
clusters run untrusted workloads under the same names shares the grant.

## What your integrations trust

- An AWS integration with `WORKER_CREDENTIALS`: its role's trust names
  `aws_role_arn`, with the `sts:ExternalId` condition the integration
  shows.
  An integration that tags its sessions also needs a separate statement
  that allows the same principal `sts:TagSession` without that condition,
  which is no condition key of `sts:TagSession`.
- A `WORKER_IDENTITY` relying party you write: `pool_identity`,
  `https://accounts.google.com` and the account's unique ID as `sub`.

Every pool of the release declares `pool_identity` as its `identity`
unless its settings declare one of their own.

## Before you apply

- The cluster and its node pool run GKE Workload Identity.
- Terraform configures the AWS provider even with `aws_role` null; a pool
  that never reaches AWS can drop `aws.tf` and the provider block.

## Inputs

The worker module's inputs pass through unchanged (`workers_variables.tf`).
The launcher's own:

| Name | Default | Meaning |
|---|---|---|
| `launcher` | `{}` | The account's `account_id` (`infraweave-worker-launcher`) and `project`, by default the cluster's. |
| `aws_role` | `null` | `{account_id, region, name_prefix, role_scope, worker_integration_role_arns}` for a pool that serves AWS integrations. |

## Outputs

| Name | Value |
|---|---|
| `pool_identity` | `{provider = "GCP_SERVICE_ACCOUNT", issuer, subject}`, the identity each pool declares |
| `aws_role_arn` | the launchers' AWS role, or null |
| `launcher_identity` | what the example passes the worker module |
| `hosting` | the worker module's `hosting` output |

`make terraform-test-deploy-modules` runs `tests/` against mock providers.
