# The launchers' identity on every GKE worker pool: one service account
# that outlives every run, built as the product's gcp worker pool launcher
# identity example builds a customer's, so the AWS role and the relying
# parties that trust it each name one unique ID. A GKE launcher asks the
# metadata server for the account's ID token, which only a Kubernetes
# service account bound to an IAM service account may do, so the
# controller's service account of every lab worker deployment holds
# roles/iam.workloadIdentityUser on it through the project's workload
# pool, and workers/gcp/deployment annotates it with the account's
# e-mail. The account holds no project role and no grant on another
# account.
#
# The workload pool names a Kubernetes service account by namespace and
# name alone, in any cluster of the project; the lab project holds only
# the lab's clusters. workers/gcp/deployment refuses a launcher identity
# unless it deploys into these names.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting on Google Cloud"

locals {
  launcher_namespace       = "iw-workers"
  launcher_service_account = "workers-worker-controller"
}

resource "google_service_account" "launcher" {
  account_id   = "infraweave-lab-launcher"
  display_name = "infraweave lab worker launchers"
  description  = "The infraweave worker launchers of every lab GKE worker pool, through GKE Workload Identity."

  depends_on = [google_project_service.apis]
}

resource "google_service_account_iam_member" "launcher" {
  service_account_id = google_service_account.launcher.name
  role               = "roles/iam.workloadIdentityUser"
  member             = "serviceAccount:${var.project_id}.svc.id.goog[${local.launcher_namespace}/${local.launcher_service_account}]"
}
