output "config" {
  value = jsonencode({
    identifiers = {
      tenant_id           = local.provisioner.tenant_id
      subscription_id     = var.subscription_id
      location            = azurerm_resource_group.fixtures.location
      resource_group_name = azurerm_resource_group.fixtures.name
    }
    variables = {
      test_principals = { for name in local.types : name => azurerm_user_assigned_identity.fixture[name].principal_id }
      test_role_ids   = { for name, role in azurerm_role_definition.tester : name => role.role_definition_resource_id }
    }
    provisioner = local.provisioner.client_id
    test_clients = {
      first  = azurerm_user_assigned_identity.fixture["writer"].client_id
      second = azurerm_user_assigned_identity.fixture["deleter"].client_id
    }
  })
}
