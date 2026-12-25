# Optional monthly billing budget alert (emails billing account admins/users by default).
# Set billing_account_id in terraform.tfvars (find via: gcloud billing accounts list).
data "google_project" "current" {
  count = var.billing_account_id != "" ? 1 : 0
}

resource "google_billing_budget" "monthly" {
  count           = var.billing_account_id != "" ? 1 : 0
  billing_account = var.billing_account_id
  display_name    = "${var.instance_name} Monthly Budget"

  budget_filter {
    projects               = ["projects/${data.google_project.current[0].number}"]
    credit_types_treatment = "INCLUDE_ALL_CREDITS"
  }

  amount {
    specified_amount {
      currency_code = "USD"
      units         = tostring(var.monthly_budget_usd)
    }
  }

  threshold_rules {
    threshold_percent = 0.5
    spend_basis       = "CURRENT_SPEND"
  }

  threshold_rules {
    threshold_percent = 1.0
    spend_basis       = "CURRENT_SPEND"
  }

  threshold_rules {
    threshold_percent = 1.0
    spend_basis       = "FORECASTED_SPEND"
  }
}
