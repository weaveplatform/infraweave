output "config" {
  value = jsonencode({
    identifiers = {
      tenant_id           = local.provisioner.tenant_id
      subscription_id     = var.subscription_id
      location            = azurerm_resource_group.fixtures.location
      resource_group_name = azurerm_resource_group.fixtures.name
    }
    variables = {
      tester_principal_id = azurerm_user_assigned_identity.fixture["tester"].principal_id
    }
    provisioner = local.provisioner.client_id
    test_clients = {
      first = azurerm_user_assigned_identity.fixture["tester"].client_id
    }
  })
}
