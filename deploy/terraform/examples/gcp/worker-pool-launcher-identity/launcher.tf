# The launchers' cloud identity on GKE: one Google service account, which
# the controller's Kubernetes service account acts as through the
# cluster project's workload pool. Only a Kubernetes service account
# bound to a service account this way can ask the GKE metadata server
# for an ID token, so the binding is roles/iam.workloadIdentityUser on
# the account and the iam.gke.io/gcp-service-account annotation, not the
# direct principal form of Workload Identity Federation. Every pool
# declares the account as its GCP_SERVICE_ACCOUNT by its unique ID, the
# sub of its ID tokens.
#
# The workload pool names a Kubernetes service account by namespace and
# name alone, in any cluster of the project.
#
# The account holds no project role and no grant on another account.
# Run Pods get no identity.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting on Google Cloud"

locals {
  # The chart names it <release>-worker-controller, cut to 63 characters.
  controller_service_account = trimsuffix(substr("${var.installation.release_name}-worker-controller", 0, 63), "-")

  launcher_identity = merge(
    {
      service_account_annotations = { "iam.gke.io/gcp-service-account" = google_service_account.launcher.email }
      pool_identity = {
        provider = "GCP_SERVICE_ACCOUNT"
        issuer   = "https://accounts.google.com"
        subject  = google_service_account.launcher.unique_id
      }
    },
    var.aws_role == null ? {} : {
      aws = {
        identity = "gcp"
        role_arn = module.aws_role[0].role_arns.launcher
      }
    },
  )
}

resource "google_service_account" "launcher" {
  project      = coalesce(var.launcher.project, var.cloud.identifiers.project_id)
  account_id   = var.launcher.account_id
  display_name = "infraweave worker launchers"
  description  = "The infraweave worker launchers of ${var.cluster_stage.name}, through GKE Workload Identity."
}

resource "google_service_account_iam_member" "controller" {
  service_account_id = google_service_account.launcher.name
  role               = "roles/iam.workloadIdentityUser"
  member             = "serviceAccount:${var.cloud.identifiers.project_id}.svc.id.goog[${var.namespace.name}/${local.controller_service_account}]"
}
