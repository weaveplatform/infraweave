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

# The group and name of the lab zone, which the reaper deletes record sets
# in and nowhere else; the zone name is lower case, as the identifier
# requires.
locals {
  lab_dns_zone = regex("(?i)^/subscriptions/[^/]+/resourceGroups/([^/]+)/providers/Microsoft\\.Network/dnszones/([^/]+)$", var.lab_dns_zone_id)
}

# The azure identifiers the reaper's cloud adapter requires, as one JSON
# object.
output "identifiers" {
  value = jsonencode({
    tenant_id                   = azurerm_user_assigned_identity.reaper.tenant_id
    subscription_id             = var.subscription_id
    location                    = var.workers_location
    resource_group_name         = var.workers_resource_group_name
    lab_dns_zone_name           = lower(local.lab_dns_zone[1])
    lab_dns_zone_resource_group = local.lab_dns_zone[0]
    # The service principal whose integration applications the reaper
    # deletes.
    operator_principal_id = data.azuread_service_principal.operator.object_id
  })
}
