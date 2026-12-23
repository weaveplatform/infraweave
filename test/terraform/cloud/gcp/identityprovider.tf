# Dex, the OpenID Connect provider the run signs its test user in through:
# a Cloud Run service of its own, at the run.app name and certificate Cloud
# Run gives it, so its issuer answers without a DNS record or the platform's
# managed certificate. The server and the acceptance runner both reach it
# there. Dex keeps its state in memory, so there is one instance.

data "google_project" "current" {
  project_id = var.project_id
}

locals {
  # Whether a provider is deployed is no secret; its configuration is.
  identity_provider = toset(nonsensitive(var.identity_provider != null) ? ["dex"] : [])
  dex_port          = 5556
  # Pinned by the digest alone, as the server's image is.
  dex_image  = nonsensitive(try(replace(var.identity_provider.image, "/:[^:@/]+@/", "@"), ""))
  dex_origin = "https://${local.name}-dex-${data.google_project.current.number}.${var.region}.run.app"
  issuer     = "${local.dex_origin}/dex"
}

resource "google_secret_manager_secret" "dex" {
  for_each  = local.identity_provider
  secret_id = "${local.name}-${each.key}"
  labels    = local.labels

  replication {
    auto {}
  }

  depends_on = [google_project_service.apis]
}

resource "google_secret_manager_secret_version" "dex" {
  for_each    = local.identity_provider
  secret      = google_secret_manager_secret.dex[each.key].id
  secret_data = jsonencode(merge(jsondecode(var.identity_provider.config), { issuer = local.issuer }))
}

resource "google_secret_manager_secret_iam_member" "dex" {
  for_each  = local.identity_provider
  secret_id = google_secret_manager_secret.dex[each.key].id
  role      = "roles/secretmanager.secretAccessor"
  member    = local.platform_account.member
}

resource "google_cloud_run_v2_service" "dex" {
  for_each = local.identity_provider

  name     = "${local.name}-${each.key}"
  location = var.region
  labels   = local.labels
  ingress  = "INGRESS_TRAFFIC_ALL"
  # Dex signs its callers in itself.
  invoker_iam_disabled = true
  deletion_protection  = false

  template {
    service_account = local.platform_account.email
    labels          = local.labels

    scaling {
      min_instance_count = 1
      max_instance_count = 1
    }

    containers {
      image = "${var.region}-docker.pkg.dev/${var.project_id}/${google_artifact_registry_repository.ghcr.repository_id}/${trimprefix(local.dex_image, "ghcr.io/")}"
      args  = ["dex", "serve", "${local.config_dir}/dex.json"]

      ports {
        container_port = local.dex_port
      }

      resources {
        limits = {
          cpu    = "1"
          memory = "512Mi"
        }
      }

      volume_mounts {
        name       = "config"
        mount_path = local.config_dir
      }

      startup_probe {
        period_seconds    = 5
        failure_threshold = 12
        timeout_seconds   = 5
        http_get {
          path = "/dex/healthz"
          port = local.dex_port
        }
      }
    }

    volumes {
      name = "config"
      secret {
        secret = google_secret_manager_secret.dex[each.key].secret_id
        items {
          version = google_secret_manager_secret_version.dex[each.key].version
          path    = "dex.json"
        }
      }
    }
  }

  lifecycle {
    postcondition {
      condition     = contains(self.urls, local.dex_origin)
      error_message = "Cloud Run gave Dex another name than its issuer's."
    }
  }

  depends_on = [google_secret_manager_secret_iam_member.dex]
}
