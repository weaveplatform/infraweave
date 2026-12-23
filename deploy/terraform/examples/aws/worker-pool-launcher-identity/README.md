# aws/worker-pool-launcher-identity

An example to copy: a private worker pool on EKS whose launchers have a
cloud identity. It creates one IAM role, binds it to the worker
controller's service account with an EKS Pod Identity association, and
calls the product worker module (`deploy/terraform/modules/workers/aws`)
with it as `launcher_identity`. The identity stays yours, as Spacelift
leaves a private worker's identity to its customer.

## What the launchers may do, and never hold

The role may:

- assume, and tag the sessions of, the roles in
  `worker_integration_role_arns`: the AWS integrations whose runs this
  pool serves with `workerAssumeWith: WORKER_CREDENTIALS`;
- ask AWS for a web identity token (`sts:GetWebIdentityToken`) only for
  the audiences the policy names through `sts:IdentityTokenAudience`:
  `api://AzureADTokenExchange`, for the applications of Azure integrations
  with `WORKER_IDENTITY`, and each workload identity pool provider in
  `google_provider_audiences`. A request that names no audience is
  refused.

It holds no Microsoft Graph permission, no Google IAM administration, no
IAM administration, and no grant on the installation's storage, database,
secrets or keys. Run Pods get no cloud identity: only the controller's
service account is bound to the role.

The role trusts `pods.eks.amazonaws.com` for this cluster alone, through
`aws:SourceAccount` and `aws:SourceArn`.

## What your integrations trust

- An AWS integration with `WORKER_CREDENTIALS`: its role's trust names
  `aws_role_arn` as the principal, with the `sts:ExternalId` condition the
  integration shows.
  An EKS Pod Identity session carries transitive tags, so the trust
  also needs a separate statement that allows the same principal
  `sts:TagSession` without that condition:
  `sts:ExternalId` is no condition key of `sts:TagSession`, so one
  statement that holds both actions refuses every launcher.

  ```json
  {
    "Version": "2012-10-17",
    "Statement": [
      {
        "Effect": "Allow",
        "Principal": {"AWS": "<aws_role_arn>"},
        "Action": "sts:AssumeRole",
        "Condition": {"StringEquals": {"sts:ExternalId": "<external ID>"}}
      },
      {
        "Effect": "Allow",
        "Principal": {"AWS": "<aws_role_arn>"},
        "Action": "sts:TagSession"
      }
    ]
  }
  ```

- A `WORKER_IDENTITY` integration, an Entra application or a workload
  identity pool provider you write: `pool_identity`, the account's
  outbound issuer and the role's ARN as `sub`. The EKS Pod Identity
  session is the role's own, so the tokens AWS issues to it name the
  role's ARN.

Every pool of the release declares `pool_identity` as its `identity`
unless its settings declare one of their own.

## Before you apply

- Turn on the account's outbound identity federation once (IAM's
  `EnableOutboundWebIdentityFederation`); the example reads its issuer and
  fails until then.
- The cluster runs the EKS Pod Identity agent.

## Inputs

The worker module's inputs pass through unchanged (`workers_variables.tf`).
The launcher's own:

| Name | Default | Meaning |
|---|---|---|
| `launcher_role` | `{}` | The role's `name` (`infraweave-worker-launcher`), `path` (`/`) and `permissions_boundary`. |
| `worker_integration_role_arns` | required | The AWS integrations' roles the launchers may assume; wildcards are allowed. |
| `google_provider_audiences` | `[]` | The `https://iam.googleapis.com/projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>` names of the Google providers the launchers reach. |

## Outputs

| Name | Value |
|---|---|
| `pool_identity` | `{provider = "AWS_IAM_ROLE", issuer, subject}`, the identity each pool declares |
| `aws_role_arn` | the role the launchers run as |
| `launcher_identity` | what the example passes the worker module |
| `hosting` | the worker module's `hosting` output |

`make terraform-test-deploy-modules` runs `tests/` against mock providers.
