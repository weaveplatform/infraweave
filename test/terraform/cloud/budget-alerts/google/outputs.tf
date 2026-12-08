output "budget_name" {
  value = google_billing_budget.monthly.name
}

output "alert_thresholds_percent" {
  value = var.alert_thresholds_percent
}
