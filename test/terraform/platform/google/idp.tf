# The lab identity provider: one Dex instance at idp.<domain_name>, behind
# the platform's load balancer and certificate, that the organization's
# OIDC provider signs in through. Dex keeps authorization codes in memory,
# so exactly one instance runs: a second would answer half the token
# requests without the code the first issued.

locals {
  idp_domain = "idp.${var.domain_name}"
  idp_port   = 5556
  idp_dir    = "/etc/dex"
  idp_file   = "config.yaml"
  # Through the same remote repository as the server, by digest alone.
  idp_image = "${var.region}-docker.pkg.dev/${var.project_id}/${google_artifact_registry_repository.ghcr.repository_id}/${replace(trimprefix(var.idp_image, "ghcr.io/"), "/:[^@/]+@/", "@")}"

  idp_config = yamlencode({
    issuer  = "https://${local.idp_domain}"
    storage = { type = "memory" }
    web     = { http = "0.0.0.0:${local.idp_port}" }
    oauth2 = {
      skipApprovalScreen = true
      passwordConnector  = "local"
    }
    enablePasswordDB = true
    staticPasswords = [{
      email    = var.idp.user_email
      hash     = var.idp.user_password_bcrypt
      username = split("@", var.idp.user_email)[0]
      userID   = "infraweave-lab-user"
    }]
    staticClients = [{
      id           = var.idp.client_id
      secret       = var.idp.client_secret
      name         = "infraweave"
      redirectURIs = ["${local.public_url}/auth/oidc/callback"]
    }]
  })
}

# Dex calls no Google API; its own identity reads only its configuration.
resource "google_service_account" "idp" {
  count        = var.service_accounts == null ? 1 : 0
  account_id   = "iw-idp-${local.suffix}"
  display_name = "infraweave lab identity provider ${local.suffix}"

  depends_on = [google_project_service.apis]
}

data "google_service_account" "idp" {
  count      = var.service_accounts == null ? 0 : 1
  account_id = var.service_accounts.idp
}

locals {
  # The resource and the data source differ in type, so each is read
  # into the same shape.
  idp_account = var.service_accounts == null ? {
    email  = google_service_account.idp[0].email
    member = google_service_account.idp[0].member
    name   = google_service_account.idp[0].name
    id     = google_service_account.idp[0].id
    } : {
    email  = data.google_service_account.idp[0].email
    member = data.google_service_account.idp[0].member
    name   = data.google_service_account.idp[0].name
    id     = data.google_service_account.idp[0].id
  }
}

resource "google_secret_manager_secret" "idp" {
  secret_id = "${local.name}-idp"
  labels    = local.labels

  replication {
    auto {}
  }

  depends_on = [google_project_service.apis]
}

resource "google_secret_manager_secret_version" "idp" {
  secret      = google_secret_manager_secret.idp.id
  secret_data = local.idp_config
}

resource "google_secret_manager_secret_iam_member" "idp" {
  secret_id = google_secret_manager_secret.idp.id
  role      = "roles/secretmanager.secretAccessor"
  member    = local.idp_account.member
}

resource "google_cloud_run_v2_service" "idp" {
  name                 = "${local.name}-idp"
  location             = var.region
  labels               = local.labels
  ingress              = "INGRESS_TRAFFIC_INTERNAL_LOAD_BALANCER"
  default_uri_disabled = true
  # Dex authenticates its own clients and users.
  invoker_iam_disabled = true
  deletion_protection  = false

  template {
    service_account = local.idp_account.email
    labels          = local.labels
    scaling {
      min_instance_count = 1
      max_instance_count = 1
    }

    containers {
      image   = local.idp_image
      command = ["dex"]
      args    = ["serve", "${local.idp_dir}/${local.idp_file}"]

      ports {
        container_port = local.idp_port
      }

      resources {
        limits = {
          cpu    = "1"
          memory = "512Mi"
        }
      }

      volume_mounts {
        name       = "config"
        mount_path = local.idp_dir
      }

      startup_probe {
        period_seconds    = 5
        failure_threshold = 12
        timeout_seconds   = 3
        http_get {
          path = "/healthz"
          port = local.idp_port
        }
      }
    }

    volumes {
      name = "config"
      secret {
        secret = google_secret_manager_secret.idp.secret_id
        items {
          version = google_secret_manager_secret_version.idp.version
          path    = local.idp_file
        }
      }
    }
  }

  depends_on = [
    google_secret_manager_secret_iam_member.idp,
    time_sleep.propagation,
  ]
}

resource "google_compute_region_network_endpoint_group" "idp" {
  name                  = "${local.name}-idp"
  region                = var.region
  network_endpoint_type = "SERVERLESS"

  cloud_run {
    service = google_cloud_run_v2_service.idp.name
  }
}

resource "google_compute_backend_service" "idp" {
  name                  = "${local.name}-idp"
  load_balancing_scheme = "EXTERNAL_MANAGED"

  backend {
    group = google_compute_region_network_endpoint_group.idp.id
  }
}

resource "google_dns_record_set" "idp" {
  count        = var.dns_managed_zone == null ? 0 : 1
  managed_zone = var.dns_managed_zone
  name         = "${local.idp_domain}."
  type         = "A"
  ttl          = 300
  rrdatas      = [google_compute_global_address.platform.address]

  depends_on = [google_project_service.apis]
}
