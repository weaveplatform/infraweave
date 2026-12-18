# gcp/integration-project

The installation's integration project, `cloud.gcp.project`: where the
server creates each stack's Google Cloud integration's service account,
`iw-<stack ULID>`. The module creates the project in a folder or
organization you name, or takes an existing empty one, enables the IAM and
IAM Credentials APIs on it, and grants the server's identities
`roles/iam.serviceAccountAdmin` and `roles/iam.serviceAccountTokenCreator`
there, with no condition, and in no other project.

## The integration project is a project of its own

`cloud.gcp.project` must be a project of its own, holding only the `iw-`
service accounts the server creates. Service Account Admin authorizes
`iam.serviceAccounts.create` on the project, which no IAM condition on an
account's name can narrow, and together with Token Creator it reaches every
service account in the project. In a project of its own that reach is the
installation's own accounts, and nothing else.

So the server's own service accounts (`gcp/server-identity`), the
installation service account and the workload identity pool below all live
in other projects. `infraweave uninstall` deletes the `iw-` accounts the
project still holds, and the grants here would otherwise reach the server's
own identity.

A created project needs no billing account: IAM alone is free. Destroying
the module deletes the project, once `infraweave uninstall --delete` has
removed what the server created in it.

## A server hosted on AWS or Azure

With `federated_servers`, the module creates, in the identity project you
name, which must not be the integration project:

- the installation service account, `account_id`, which holds the two roles
  in the integration project for the federated servers;
- one workload identity pool, `pool_id`, with one OIDC provider per server
  identity, keyed by the provider's ID, whose `attribute_condition` admits
  exactly that identity's `sub`;
- `roles/iam.workloadIdentityUser` on the installation service account for
  each provider's subject.

Feed each server the `issuer` and `subject` of the hosting cloud's
`server-identity`:

| `provider` | `issuer` and `subject` | `audience` | The server's `cloud.gcp.identity` |
|---|---|---|---|
| `aws` | `aws/server-identity`'s, with `outbound_web_identity = true`: the account's outbound issuer and the role's ARN | none: the role asks STS for a token whose audience is the provider's own name, which a provider with no allowed audience takes | `aws` |
| `azure` | `azure/server-identity`'s: the tenant's v2.0 issuer and the managed identity's object ID | the Entra application the managed identity asks tokens of, the provider's one allowed audience; also `cloud.gcp.audience` | `azure` |

## Inputs

| Name | Default | Meaning |
|---|---|---|
| `project` | required | `{create = {project_id, folder_id or org_id}}` or `{existing = <project ID>}`. |
| `server_members` | `[]` | The server's Google members, such as a GKE-hosted server's `gcp/server-identity` `member`s. |
| `federated_servers` | `null` | `{identity_project, account_id, pool_id = "infraweave-servers", servers = {<provider ID> = {provider, issuer, subject, audience}}}` for a server hosted on AWS or Azure. |

## Outputs

| Name | Where it goes |
|---|---|
| `project` | `cloud.gcp.project` |
| `federated_servers` | by provider ID, `workload_identity_provider` and `service_account`: `cloud.gcp.workload_identity_provider` and `cloud.gcp.service_account` of that server |
| `installation_service_account` | the installation service account's e-mail address, null without `federated_servers`: `cloud.gcp.service_account` of every server hosted on AWS or Azure, as the same value in `federated_servers` gives it per provider |
