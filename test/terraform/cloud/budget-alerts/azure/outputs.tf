output "budget_name" {
  value = azurerm_consumption_budget_subscription.monthly.name
}

output "alert_thresholds_percent" {
  value = var.alert_thresholds_percent
}
