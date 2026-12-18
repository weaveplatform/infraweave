# The infraweave server's identity on every azure hosting deployment: one
# user-assigned identity from the product's azure/server-identity module
# that outlives every run, so the AWS roles and the Google Cloud provider
# that trust it each name one principal ID. It lives in the identity
# group, which no stage may change; the CI identity may only assign it to
# a hosting deployment's container app and read it. Each run's role
# assignments to it are scoped to the run's own resource group, so a run's
# teardown never removes another run's grants.
#
# It holds no Microsoft Graph permission: with cloud.azure.identity azure
# the server signs in to Entra ID as operator.tf's operator application,
# whose federated credential trusts this identity's token, so the
# operator application owns the applications Azure integrations create on
# every hosting environment.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting across AWS and Azure"

module "server_identity" {
  source = "../../../../../deploy/terraform/modules/azure/server-identity"

  name_prefix    = "infraweave-lab-"
  process_modes  = ["server"]
  resource_group = azurerm_resource_group.identity.name
  location       = azurerm_resource_group.identity.location
}

# The identity outlives the move onto the module: the other clouds' trust
# names its principal ID.
moved {
  from = azurerm_user_assigned_identity.server
  to   = module.server_identity.azurerm_user_assigned_identity.this["server"]
}

locals {
  server_identity = module.server_identity.identities.server
}

resource "azurerm_role_assignment" "server_operator" {
  scope                = local.server_identity.id
  role_definition_name = "Managed Identity Operator"
  principal_id         = azurerm_user_assigned_identity.ci.principal_id
  principal_type       = "ServicePrincipal"
}
