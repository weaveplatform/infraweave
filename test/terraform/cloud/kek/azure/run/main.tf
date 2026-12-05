data "azurerm_client_config" "current" {}

locals {
  keys = {
    kek = {
      type = "RSA"
      size = 3072
      opts = ["wrapKey", "unwrapKey"]
    }
    signing = {
      type = "EC"
      size = null
      opts = ["sign", "verify"]
    }
    federation = {
      type = "RSA"
      size = 3072
      opts = ["sign", "verify"]
    }
  }
}

resource "azurerm_key_vault" "fixture" {
  name                       = "iwkek${local.name_suffix}"
  resource_group_name        = var.cloud.identifiers.resource_group_name
  location                   = var.cloud.identifiers.location
  tenant_id                  = var.cloud.identifiers.tenant_id
  sku_name                   = "standard"
  rbac_authorization_enabled = true
  soft_delete_retention_days = 7
  purge_protection_enabled   = false
  tags                       = local.tags

  lifecycle {
    precondition {
      condition     = lower(var.tester_principal_id) != lower(data.azurerm_client_config.current.object_id)
      error_message = "The tester and the provisioner must be different principals."
    }
  }
}

resource "azurerm_role_assignment" "provisioner" {
  scope                = azurerm_key_vault.fixture.id
  role_definition_name = "Key Vault Crypto Officer"
  principal_id         = data.azurerm_client_config.current.object_id
}

resource "azurerm_role_assignment" "tester" {
  scope                = azurerm_key_vault.fixture.id
  role_definition_name = "Key Vault Crypto User"
  principal_id         = var.tester_principal_id
  principal_type       = "ServicePrincipal"
}

resource "azurerm_key_vault_key" "fixture" {
  for_each     = local.keys
  name         = each.key
  key_vault_id = azurerm_key_vault.fixture.id
  key_type     = each.value.type
  key_size     = each.value.size
  curve        = each.value.type == "EC" ? "P-256" : null
  key_opts     = each.value.opts
  tags         = local.tags

  depends_on = [azurerm_role_assignment.provisioner]
}

output "test_environment" {
  value = {
    INFRAWEAVE_TEST_AZUREKV_URL            = azurerm_key_vault_key.fixture["kek"].versionless_id
    INFRAWEAVE_TEST_AZUREKV_SIGNING_KEY    = azurerm_key_vault_key.fixture["signing"].id
    INFRAWEAVE_TEST_AZUREKV_FEDERATION_KEY = azurerm_key_vault_key.fixture["federation"].id
  }
}
