# The values the reaper's workflow reads as secrets of the cloud-cleanup
# environment.

output "client_id" {
  value = azurerm_user_assigned_identity.reaper.client_id
}

output "tenant_id" {
  value = azurerm_user_assigned_identity.reaper.tenant_id
}

output "subscription_id" {
  value = var.subscription_id
}

# The azure identifiers the reaper's cloud adapter requires, as one JSON
# object.
output "identifiers" {
  value = jsonencode({
    tenant_id           = azurerm_user_assigned_identity.reaper.tenant_id
    subscription_id     = var.subscription_id
    location            = var.workers_location
    resource_group_name = var.workers_resource_group_name
  })
}
