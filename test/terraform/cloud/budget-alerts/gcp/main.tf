# The spend backstop behind a run's own cleanup and the reaper: a budget
# that e-mails the maintainer, and deletes nothing. It reports the spend of
# the lab project and the credential federation project in the billing
# account, together, against the monthly limit.

# The Budgets API and the Monitoring API that holds the e-mail channels are
# off until enabled, and neither resource references its service, so the
# depends_on below orders them.
resource "google_project_service" "budgets" {
  project            = var.project_id
  service            = "billingbudgets.googleapis.com"
  disable_on_destroy = false
}

resource "google_project_service" "monitoring" {
  project            = var.project_id
  service            = "monitoring.googleapis.com"
  disable_on_destroy = false
}

resource "google_monitoring_notification_channel" "email" {
  for_each     = toset(var.notification_emails)
  project      = var.project_id
  display_name = "infraweave lab budget"
  type         = "email"

  labels = {
    email_address = each.value
  }

  depends_on = [google_project_service.monitoring]
}

resource "google_billing_budget" "monthly" {
  billing_account = var.billing_account
  display_name    = "infraweave-lab-monthly"

  budget_filter {
    projects        = ["projects/${var.project_number}", "projects/${var.federation_project_number}"]
    calendar_period = "MONTH"
  }

  amount {
    specified_amount {
      currency_code = var.currency_code
      units         = tostring(var.monthly_limit)
    }
  }

  dynamic "threshold_rules" {
    for_each = var.alert_thresholds_percent
    content {
      threshold_percent = threshold_rules.value / 100
      spend_basis       = "CURRENT_SPEND"
    }
  }

  threshold_rules {
    threshold_percent = var.forecast_threshold_percent / 100
    spend_basis       = "FORECASTED_SPEND"
  }

  all_updates_rule {
    monitoring_notification_channels = [for c in google_monitoring_notification_channel.email : c.id]
    disable_default_iam_recipients   = false
  }

  depends_on = [google_project_service.budgets]
}
