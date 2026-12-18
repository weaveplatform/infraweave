# gcp/server-identity

The infraweave server's Google Cloud identity: one service account per
process mode (`serve` and `scheduler` by default) in the hosting project, or
the accounts you give it, each bound to the GKE Kubernetes service account
in `kubernetes_service_accounts` with `roles/iam.workloadIdentityUser`.
The Kubernetes service account also needs the annotation
`iam.gke.io/gcp-service-account: <email>`: only a Kubernetes service account
bound to an IAM service account gets ID tokens from the metadata server, and
the server needs ID tokens for AWS and Entra ID. Each process reads the
metadata server at `169.254.169.254:80`, which a network policy must admit.

The module grants nothing in any project. The integration grants,
`roles/iam.serviceAccountAdmin` and `roles/iam.serviceAccountTokenCreator`,
are given in the integration project only, by `gcp/integration-project`,
from the `member`s this module outputs; the hosting project must not be the
integration project. The storage, database and key grants are the hosting
module's. With these accounts the server runs with
`cloud.gcp.identity: default`.

## Inputs

| Name | Default | Meaning |
|---|---|---|
| `project` | required | The hosting project. The created accounts live in it, and its GKE workload identity pool, `<project>.svc.id.goog`, names the Kubernetes service accounts. |
| `name_prefix` | required | Each created account's ID is `<name_prefix><process mode>`, 6 to 30 characters. |
| `process_modes` | `["serve", "scheduler"]` | One account per process mode. |
| `service_accounts` | `null` | Existing accounts' emails by process mode. Given, the module creates no account. |
| `kubernetes_service_accounts` | `{}` | By process mode, `<namespace>/<name>` of the Kubernetes service account that runs as its account. |

## Outputs

`identities`, by process mode:

| Field | Value | Where it goes |
|---|---|---|
| `email` | the account's email | the Kubernetes service account's `iam.gke.io/gcp-service-account` annotation |
| `member` | `serviceAccount:<email>` | `gcp/integration-project`'s `server_members` |
| `unique_id` | the account's numeric unique ID | `aws/cross-cloud-role`'s `identities` as both `subject` and `audience`, with `provider = "gcp"`, whose role ARN is `cloud.aws.role_arn` with `cloud.aws.identity: gcp` |
| `issuer` | `https://accounts.google.com` | `aws/cross-cloud-role`'s `identities`; `azure/operator-application`'s `federated_credentials` (`cloud.azure.identity: gcp`) |
| `subject` | the unique ID, never the email, which a new account can reuse once the first is deleted | the same two, beside `issuer` |
