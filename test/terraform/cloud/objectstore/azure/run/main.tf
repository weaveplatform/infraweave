resource "azurerm_storage_account" "fixture" {
  name                            = "iwobj${local.name_suffix}"
  resource_group_name             = var.cloud.identifiers.resource_group_name
  location                        = var.cloud.identifiers.location
  account_kind                    = "StorageV2"
  account_tier                    = "Standard"
  account_replication_type        = "LRS"
  min_tls_version                 = "TLS1_2"
  https_traffic_only_enabled      = true
  shared_access_key_enabled       = false
  allow_nested_items_to_be_public = false
  default_to_oauth_authentication = true
  tags                            = local.tags
}

resource "azurerm_storage_container" "fixture" {
  name                  = "objectstore"
  storage_account_id    = azurerm_storage_account.fixture.id
  container_access_type = "private"
}

resource "azurerm_role_assignment" "fixture" {
  for_each           = var.test_principals
  scope              = azurerm_storage_account.fixture.id
  role_definition_id = var.test_role_ids[each.key]
  principal_id       = each.value
  principal_type     = "ServicePrincipal"
}

output "test_environment" {
  value = {
    INFRAWEAVE_TEST_AZUREBLOB_ACCOUNT_URL = azurerm_storage_account.fixture.primary_blob_endpoint
    INFRAWEAVE_TEST_AZUREBLOB_CONTAINER   = azurerm_storage_container.fixture.name
  }
}
