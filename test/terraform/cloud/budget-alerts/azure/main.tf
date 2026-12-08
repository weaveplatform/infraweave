# The spend backstop for the Azure lab subscription: a monthly budget that
# e-mails the maintainer and deletes nothing. Azure has no daily budget
# grain, so the monthly budget and the reaper are the Azure backstop.
# The budget covers the whole subscription, including the AKS node
# resource groups, which is why no resource-group budget is declared.

resource "azurerm_consumption_budget_subscription" "monthly" {
  name            = "infraweave-lab-monthly"
  subscription_id = "/subscriptions/${var.subscription_id}"
  amount          = var.monthly_limit
  time_grain      = "Monthly"

  time_period {
    start_date = var.start_date
  }

  dynamic "notification" {
    for_each = var.alert_thresholds_percent
    content {
      enabled        = true
      operator       = "GreaterThanOrEqualTo"
      threshold      = notification.value
      threshold_type = "Actual"
      contact_emails = var.notification_emails
    }
  }

  notification {
    enabled        = true
    operator       = "GreaterThanOrEqualTo"
    threshold      = var.forecast_threshold_percent
    threshold_type = "Forecasted"
    contact_emails = var.notification_emails
  }

  # A later apply must not move the budget's period: Azure would restart
  # the month's spend from the new start date.
  lifecycle {
    ignore_changes = [time_period]
  }
}
