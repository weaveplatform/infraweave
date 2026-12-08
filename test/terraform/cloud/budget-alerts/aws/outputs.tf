output "monthly_budget_name" {
  value = aws_budgets_budget.monthly.name
}

output "daily_budget_name" {
  value = aws_budgets_budget.daily.name
}

output "alert_thresholds_percent" {
  value = var.alert_thresholds_percent
}
