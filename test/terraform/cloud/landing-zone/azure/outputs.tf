# The subscription_id the dns, objectstore, kek and workers-identity roots take.
output "subscription_id" {
  value = data.azurerm_subscription.lab.subscription_id
}

output "tenant_id" {
  value = data.azurerm_subscription.lab.tenant_id
}
