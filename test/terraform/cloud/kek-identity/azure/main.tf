locals {
  provisioner = azurerm_user_assigned_identity.fixture["provisioner"]
  fixture_assignments = [
    {
      role      = "14b46e9e-c2b7-41b4-b07b-48a6ebf60603" # Key Vault Crypto Officer
      principal = local.provisioner.principal_id
    },
    {
      role      = "12338af0-0e69-4776-bea7-57ae8d297424" # Key Vault Crypto User
      principal = azurerm_user_assigned_identity.fixture["tester"].principal_id
    }
  ]
  subscription = "/subscriptions/${var.subscription_id}"
}

resource "azurerm_resource_group" "fixtures" {
  name     = "infraweave-kek-fixtures-rg"
  location = var.location
}

resource "azurerm_user_assigned_identity" "fixture" {
  for_each            = toset(["provisioner", "tester"])
  name                = "infraweave-kek-${each.key}"
  resource_group_name = azurerm_resource_group.fixtures.name
  location            = azurerm_resource_group.fixtures.location
}

resource "azurerm_federated_identity_credential" "fixture" {
  for_each                  = azurerm_user_assigned_identity.fixture
  name                      = "github-kek-cloud"
  user_assigned_identity_id = each.value.id
  issuer                    = "https://token.actions.githubusercontent.com"
  audience                  = ["api://AzureADTokenExchange"]
  subject                   = var.subject
}

resource "azurerm_role_assignment" "vault_provisioner" {
  scope                = azurerm_resource_group.fixtures.id
  role_definition_name = "Key Vault Contributor"
  principal_id         = local.provisioner.principal_id
  principal_type       = "ServicePrincipal"
}

# Deleted vaults are verified at the subscription endpoint. That readback
# can inspect the scheduled purge without granting recovery or purge.
resource "azurerm_role_definition" "readback" {
  name              = "InfraWeave fixture deleted vault readback"
  scope             = local.subscription
  assignable_scopes = [local.subscription]

  permissions {
    actions = ["Microsoft.KeyVault/deletedVaults/read", "Microsoft.KeyVault/locations/deletedVaults/read"]
  }
}

resource "azurerm_role_assignment" "readback" {
  scope              = local.subscription
  role_definition_id = azurerm_role_definition.readback.role_definition_resource_id
  principal_id       = local.provisioner.principal_id
  principal_type     = "ServicePrincipal"
}
