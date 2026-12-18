# The infraweave server's Google Cloud identity: one service account per
# process mode in the hosting project, or the accounts the operator gives
# it, bound to the GKE Kubernetes service accounts that run as them. The
# module grants nothing in any project: the integration grants, Service
# Account Admin and Token Creator, are given in the integration project
# only, by integration-project, because there they reach only the
# integrations' own service accounts; and the storage, database and key
# grants are the hosting module's.
#
# Only a Kubernetes service account bound to an IAM service account gets
# ID tokens from the metadata server; a principal identifier alone gets
# access tokens but no ID token, which AWS and Entra ID need. Every
# trust names the account's numeric unique ID, never its email, which a
# new account can reuse once the first is deleted.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting on Google Cloud"

locals {
  create = var.service_accounts == null
  account = {
    for mode, a in merge(google_service_account.this, data.google_service_account.taken) : mode => {
      email     = a.email
      member    = a.member
      name      = a.name
      unique_id = a.unique_id
    }
  }
}

resource "google_service_account" "this" {
  for_each     = toset(local.create ? var.process_modes : [])
  project      = var.project
  account_id   = "${var.name_prefix}${each.key}"
  display_name = "infraweave server ${each.key}"
  description  = "The infraweave server's ${each.key} process mode."

  lifecycle {
    precondition {
      condition     = can(regex("^[a-z][-a-z0-9]{4,28}[a-z0-9]$", "${var.name_prefix}${each.key}"))
      error_message = "Each account ID, name_prefix followed by the process mode, must be 6 to 30 lower-case letters, digits and hyphens."
    }
  }
}

data "google_service_account" "taken" {
  for_each   = local.create ? {} : var.service_accounts
  account_id = each.value
}

resource "google_service_account_iam_member" "workload_identity" {
  for_each           = var.kubernetes_service_accounts
  service_account_id = local.account[each.key].name
  role               = "roles/iam.workloadIdentityUser"
  member             = "serviceAccount:${var.project}.svc.id.goog[${each.value}]"
}
