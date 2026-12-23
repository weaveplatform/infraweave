# azure/server-identity

The infraweave server's Azure identity: one user-assigned managed identity
per process mode (`serve` and `scheduler` by default), or the identities you
give it, with one federated identity credential for each Kubernetes service
account in `kubernetes_subjects`, so an AKS Pod signs in as it through
workload identity.

The identities hold no Microsoft Graph permission. The server signs in to
Entra ID as the installation's operator application, whose federated
credential trusts the identity's token (`cloud.azure.identity: azure`), so
the operator application owns every integration application whichever cloud
hosts the server. `AZURE_CLIENT_ID` then names the managed identity, not the
application. The storage, database and key grants are the hosting module's,
which assigns them to the identities this module outputs.

## Inputs

| Name | Default | Meaning |
|---|---|---|
| `name_prefix` | required | Each created identity is named `<name_prefix><process mode>`. |
| `resource_group` | required | The resource group of the created identities. |
| `location` | required | The region of the created identities. |
| `process_modes` | `["serve", "scheduler"]` | One identity per process mode. |
| `identities` | `null` | Existing identities' resource IDs by process mode. Given, the module creates no identity. |
| `kubernetes_subjects` | `{}` | By process mode, `{issuer, subject}`: the AKS cluster's OIDC issuer and `system:serviceaccount:<namespace>:<name>`. Each entry is one federated identity credential with the audience `api://AzureADTokenExchange`; a user-assigned identity holds at most 20. |

## Outputs

`identities`, by process mode:

| Field | Value | Where it goes |
|---|---|---|
| `id`, `client_id`, `principal_id` | the identity | the hosting module's workload identity annotation (`azure.workload.identity/client-id`, which sets `AZURE_CLIENT_ID`) and its storage, database and key grants; `client_id` also to `aws/cross-cloud-role`'s `identities`, whose IAM OIDC provider lists it |
| `issuer` | `https://login.microsoftonline.com/<tenant>/v2.0` | `azure/operator-application`'s `federated_credentials`; `aws/cross-cloud-role`'s `identities` with `provider = "azure"`, whose role ARN is `cloud.aws.role_arn` with `cloud.aws.identity: azure`; `gcp/integration-project`'s `federated_servers` (`cloud.gcp.identity: azure`) |
| `subject` | the identity's object ID in lower case, the `sub` of its tokens, which Entra matches exactly | the same three, beside `issuer` |
