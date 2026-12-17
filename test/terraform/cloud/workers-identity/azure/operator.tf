# The Entra operator application: what an infraweave server hosted on AWS
# or Google Cloud, and the lab's jobs, sign in to Entra ID as, through the
# federated identity credentials aws.tf, gcp.tf and server.tf add, so none
# holds a client secret. Its service principal creates Azure
# integrations' Entra applications through Microsoft Graph's
# Application.ReadWrite.OwnedBy, which admits only the applications it
# owns, the app role the server identity holds too. Assigning an
# application permission needs a tenant administrator, as whom the
# maintainer applies this root.
#
# Single tenant, and its access tokens are v2.0: the Google Cloud
# provider for the azure server and the AWS role for an Azure-hosted
# process trust the tenant's v2.0 issuer, which a v1.0 token does not
# name.
# ref: decision 0020 § "Hosting across AWS and Azure"

resource "azuread_application" "operator" {
  display_name     = "infraweave lab operator"
  sign_in_audience = "AzureADMyOrg"

  api {
    requested_access_token_version = 2
  }
}

resource "azuread_service_principal" "operator" {
  client_id = azuread_application.operator.client_id
}

resource "azuread_app_role_assignment" "operator_owned_applications" {
  app_role_id         = data.azuread_service_principal.graph.app_role_ids["Application.ReadWrite.OwnedBy"]
  principal_object_id = azuread_service_principal.operator.object_id
  resource_object_id  = data.azuread_service_principal.graph.object_id
}
