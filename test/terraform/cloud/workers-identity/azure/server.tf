# The infraweave server's identity on every azure hosting deployment: one
# user-assigned identity that outlives every run, so the AWS roles and the
# Google Cloud provider that trust it each name one principal ID. It lives
# in the identity group, which no stage may change; the CI identity may
# only assign it to a hosting deployment's container app and read it.
# Each run's role assignments to it are scoped to the run's own resource
# group, so a run's teardown never removes another run's grants.
#
# It creates Azure integrations' Entra applications as itself, through
# Microsoft Graph's Application.ReadWrite.OwnedBy, which admits only the
# applications it owns. Assigning an application permission needs a
# tenant administrator, as whom the maintainer applies this root.
# ref: decision 0020 § "Hosting across AWS and Azure"

resource "azurerm_user_assigned_identity" "server" {
  name                = "infraweave-lab-server"
  resource_group_name = azurerm_resource_group.identity.name
  location            = azurerm_resource_group.identity.location
}

resource "azurerm_role_assignment" "server_operator" {
  scope                = azurerm_user_assigned_identity.server.id
  role_definition_name = "Managed Identity Operator"
  principal_id         = azurerm_user_assigned_identity.ci.principal_id
  principal_type       = "ServicePrincipal"
}

data "azuread_application_published_app_ids" "well_known" {}

data "azuread_service_principal" "graph" {
  client_id = data.azuread_application_published_app_ids.well_known.result["MicrosoftGraph"]
}

resource "azuread_app_role_assignment" "server_owned_applications" {
  app_role_id         = data.azuread_service_principal.graph.app_role_ids["Application.ReadWrite.OwnedBy"]
  principal_object_id = azurerm_user_assigned_identity.server.principal_id
  resource_object_id  = data.azuread_service_principal.graph.object_id
}

# The lab's jobs sign in as the principal that owns an integration's
# application: the server identity on azure, the operator application
# elsewhere. Entra matches a credential's subject exactly, so both take
# the root's one subject.
resource "azurerm_federated_identity_credential" "server_github" {
  name                      = "github-managed-cloud-platform"
  user_assigned_identity_id = azurerm_user_assigned_identity.server.id
  issuer                    = "https://token.actions.githubusercontent.com"
  audience                  = ["api://AzureADTokenExchange"]
  subject                   = var.subject
}

resource "azuread_application_federated_identity_credential" "github" {
  count          = var.entra_application_object_id == null ? 0 : 1
  application_id = "/applications/${var.entra_application_object_id}"
  display_name   = "github-managed-cloud-platform"
  description    = "The repository's managed-cloud-platform jobs, which sign in as the application that owns an integration's application."
  issuer         = "https://token.actions.githubusercontent.com"
  subject        = var.subject
  audiences      = ["api://AzureADTokenExchange"]
}

data "azuread_application" "operator" {
  count     = var.entra_application_object_id == null ? 0 : 1
  object_id = var.entra_application_object_id
}
