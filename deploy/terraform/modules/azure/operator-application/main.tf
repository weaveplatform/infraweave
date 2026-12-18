# The installation's operator application: the one Entra application
# every infraweave server of the installation signs in to Entra ID as,
# whichever cloud hosts it, so it owns every integration application the
# server creates and moving the installation to another host changes only
# its federated credentials. Each credential trusts one server identity's
# issuer and subject for api://AzureADTokenExchange, so no server holds a
# client secret. Two installations never share an operator application,
# so the applications it owns are exactly those its installation created.
#
# Created here, it is single tenant, its access tokens are v2.0, which is
# what makes a managed identity's token for it name the tenant's v2.0
# issuer, and its service principal holds Microsoft Graph's
# Application.ReadWrite.OwnedBy and nothing else: Graph then admits only
# the applications it owns. Assigning an application permission needs a
# principal that may grant one, such as a Privileged Role Administrator.
# ref: decision 0020 § "Installation identities"

data "azuread_client_config" "current" {}

# Microsoft Graph's service principal in the tenant, which holds the app
# role the operator application is assigned. Graph's application ID is
# the same in every tenant.
data "azuread_service_principal" "graph" {
  count     = local.create ? 1 : 0
  client_id = "00000003-0000-0000-c000-000000000000"
}

locals {
  create    = var.existing == null
  client_id = local.create ? azuread_application.operator[0].client_id : var.existing.client_id
  object_id = local.create ? azuread_application.operator[0].object_id : var.existing.object_id
}

resource "azuread_application" "operator" {
  count            = local.create ? 1 : 0
  display_name     = var.display_name
  sign_in_audience = "AzureADMyOrg"

  api {
    requested_access_token_version = 2
  }
}

resource "azuread_service_principal" "operator" {
  count     = local.create ? 1 : 0
  client_id = azuread_application.operator[0].client_id
}

resource "azuread_app_role_assignment" "owned_applications" {
  count               = local.create ? 1 : 0
  app_role_id         = data.azuread_service_principal.graph[0].app_role_ids["Application.ReadWrite.OwnedBy"]
  principal_object_id = azuread_service_principal.operator[0].object_id
  resource_object_id  = data.azuread_service_principal.graph[0].object_id
}

resource "azuread_application_federated_identity_credential" "server" {
  for_each       = var.federated_credentials
  application_id = "/applications/${local.object_id}"
  display_name   = each.key
  description    = "An infraweave server identity that signs in as the installation's operator application."
  issuer         = each.value.issuer
  subject        = each.value.subject
  audiences      = ["api://AzureADTokenExchange"]
}
