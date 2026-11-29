# The lab identity provider: one Dex replica at idp.<domain_name>, in the
# platform's environment, that the organization's OIDC provider signs in
# through. Dex keeps authorization codes in memory, so exactly one replica
# runs: a second would answer half the token requests without the code the
# first issued.

locals {
  idp_domain = "idp.${var.domain_name}"
  idp_port   = 5556
  idp_dir    = "/etc/dex"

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

resource "azurerm_container_app" "idp" {
  name                         = "dex"
  resource_group_name          = azurerm_resource_group.platform.name
  container_app_environment_id = azurerm_container_app_environment.platform.id
  revision_mode                = "Single"
  workload_profile_name        = "Consumption"
  tags                         = local.tags

  # The configuration holds the client secret and the user's hash, so it
  # is a secret, mounted as the file Dex reads.
  secret {
    name  = "config"
    value = local.idp_config
  }

  ingress {
    external_enabled           = true
    target_port                = local.idp_port
    transport                  = "http"
    allow_insecure_connections = false

    traffic_weight {
      latest_revision = true
      percentage      = 100
    }
  }

  template {
    min_replicas = 1
    max_replicas = 1

    volume {
      name         = "config"
      storage_type = "Secret"
    }

    container {
      name    = "dex"
      image   = var.idp_image
      cpu     = 0.25
      memory  = "0.5Gi"
      command = ["dex", "serve", "${local.idp_dir}/config"]

      volume_mounts {
        name = "config"
        path = local.idp_dir
      }

      # A changed secret alone starts no new revision; the digest makes a
      # changed configuration a changed template.
      env {
        name  = "CONFIG_SHA256"
        value = sha256(local.idp_config)
      }

      readiness_probe {
        transport               = "HTTP"
        port                    = local.idp_port
        path                    = "/healthz"
        interval_seconds        = 5
        timeout                 = 3
        failure_count_threshold = 3
        success_count_threshold = 1
      }

      liveness_probe {
        transport               = "HTTP"
        port                    = local.idp_port
        path                    = "/healthz"
        interval_seconds        = 10
        timeout                 = 3
        failure_count_threshold = 3
      }
    }
  }
}
