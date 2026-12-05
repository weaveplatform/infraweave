locals {
  blob  = "Microsoft.Storage/storageAccounts/blobServices/containers/blobs"
  types = toset(["writer", "deleter"])
  data_actions = {
    writer  = ["${local.blob}/read", "${local.blob}/write", "${local.blob}/add/action"]
    deleter = ["${local.blob}/read", "${local.blob}/write", "${local.blob}/add/action", "${local.blob}/delete"]
  }
  provisioner = azurerm_user_assigned_identity.fixture["provisioner"]
  fixture_assignments = [
    for name, role in azurerm_role_definition.tester : {
      role      = role.role_definition_id
      principal = azurerm_user_assigned_identity.fixture[name].principal_id
    }
  ]
}

resource "azurerm_resource_group" "fixtures" {
  name     = "infraweave-objectstore-fixtures-rg"
  location = var.location
}

resource "azurerm_user_assigned_identity" "fixture" {
  for_each            = setunion(local.types, ["provisioner"])
  name                = "infraweave-objectstore-fixture-${each.key}"
  resource_group_name = azurerm_resource_group.fixtures.name
  location            = azurerm_resource_group.fixtures.location
}

resource "azurerm_federated_identity_credential" "fixture" {
  for_each                  = azurerm_user_assigned_identity.fixture
  name                      = "github-objectstore-cloud"
  user_assigned_identity_id = each.value.id
  issuer                    = "https://token.actions.githubusercontent.com"
  audience                  = ["api://AzureADTokenExchange"]
  subject                   = var.subject
}

resource "azurerm_role_definition" "tester" {
  for_each          = local.data_actions
  name              = "InfraWeave fixture object store ${each.key}"
  scope             = azurerm_resource_group.fixtures.id
  assignable_scopes = [azurerm_resource_group.fixtures.id]

  permissions {
    actions      = ["Microsoft.Storage/storageAccounts/blobServices/generateUserDelegationKey/action"]
    data_actions = each.value
  }
}

resource "azurerm_role_assignment" "storage_provisioner" {
  scope                = azurerm_resource_group.fixtures.id
  role_definition_name = "Storage Account Contributor"
  principal_id         = local.provisioner.principal_id
  principal_type       = "ServicePrincipal"
}
