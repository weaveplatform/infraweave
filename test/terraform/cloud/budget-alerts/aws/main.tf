# The spend backstop behind a run's own cleanup and the reaper: budgets that
# e-mail the maintainer, and delete nothing. The monthly budget reports
# the trend. The daily budget is what reports a cluster or NAT gateway left
# running within a day: a day with one whole-environment run in it can pass
# half the daily limit, so only its 100 percent alert means something was
# left running.

resource "aws_budgets_budget" "monthly" {
  name         = "infraweave-lab-monthly"
  budget_type  = "COST"
  limit_amount = tostring(var.monthly_limit_usd)
  limit_unit   = "USD"
  time_unit    = "MONTHLY"

  dynamic "notification" {
    for_each = var.alert_thresholds_percent
    content {
      comparison_operator        = "GREATER_THAN"
      threshold                  = notification.value
      threshold_type             = "PERCENTAGE"
      notification_type          = "ACTUAL"
      subscriber_email_addresses = var.notification_emails
    }
  }

  notification {
    comparison_operator        = "GREATER_THAN"
    threshold                  = var.forecast_threshold_percent
    threshold_type             = "PERCENTAGE"
    notification_type          = "FORECASTED"
    subscriber_email_addresses = var.notification_emails
  }
}

# A daily budget takes no forecast notification.
resource "aws_budgets_budget" "daily" {
  name         = "infraweave-lab-daily"
  budget_type  = "COST"
  limit_amount = tostring(var.daily_limit_usd)
  limit_unit   = "USD"
  time_unit    = "DAILY"

  notification {
    comparison_operator        = "GREATER_THAN"
    threshold                  = 100
    threshold_type             = "PERCENTAGE"
    notification_type          = "ACTUAL"
    subscriber_email_addresses = var.notification_emails
  }
}
