# azure/operator-application

The installation's operator application: the one Entra application every
infraweave server of the installation signs in to Entra ID as, on every
host, with no client secret. It owns every integration application the
server creates, so the installation can always list and delete what it
created, and moving the installation to another host changes only the
application's federated credentials.

Without `existing` the module creates the application, single tenant
(`AzureADMyOrg`) with `requestedAccessTokenVersion: 2`, its service
principal, and the assignment of Microsoft Graph's
`Application.ReadWrite.OwnedBy` to it, and nothing else. Graph then admits
the application only to the applications it owns. With `existing` it
creates only the federated credentials, on the application you name, which
must already hold that permission.

Two installations never share an operator application: the applications
an operator application owns are then exactly those its installation
created, which `infraweave uninstall` relies on.

## Applying it

Assigning an application permission needs a principal that may grant one
in the tenant, such as a Privileged Role Administrator or a Global
Administrator. Apply the module as one, or create the application and its
assignment once by hand and pass it as `existing`.

## Federated credentials

One credential per server identity, whatever cloud hosts it, each for the
audience `api://AzureADTokenExchange`. Feed it the `issuer` and `subject` of
each process mode from the hosting cloud's `server-identity` module:

| Host | `cloud.azure.identity` | `issuer` and `subject` |
|---|---|---|
| AWS | `aws` | `aws/server-identity`'s `identities[mode]` with `outbound_web_identity = true`: the account's outbound identity federation issuer and the role's ARN |
| AWS | `platform` | the installation's federation issuer and `infraweave.server` |
| Azure | `azure` | `azure/server-identity`'s `identities[mode]`: the tenant's v2.0 issuer and the managed identity's object ID |
| Google Cloud | `gcp` | `gcp/server-identity`'s `identities[mode]`: `https://accounts.google.com` and the service account's unique ID |

For example, for a server on Azure:

```hcl
module "operator_application" {
  source = "../azure/operator-application"

  federated_credentials = {
    for mode, id in module.server_identity.identities :
    "infraweave-${mode}" => { issuer = id.issuer, subject = id.subject }
  }
}
```

An Entra application holds at most 20 federated identity credentials; one
per process mode per host is far below that. Entra matches a credential's
subject exactly.

## Inputs

| Name | Default | Meaning |
|---|---|---|
| `display_name` | `infraweave operator` | The display name of the created application. |
| `existing` | `null` | `{client_id, object_id}` of an application to take; the module then creates only its federated credentials. |
| `federated_credentials` | `{}` | By credential name, `{issuer, subject}`: one per server identity. |

## Outputs

| Name | Where it goes |
|---|---|
| `tenant_id` | `cloud.azure.tenant_id` |
| `client_id` | `cloud.azure.client_id`; and, as `cloud.aws.audience`, the application an Azure-hosted server's managed identity asks tokens of for `aws/cross-cloud-role` |
| `object_id` | the application in Graph |
