# Dex, the OpenID Connect provider the run signs its test user in through:
# a Container App of its own in the platform's environment, at the name and
# certificate the environment gives it, so its issuer answers without a DNS
# record. The server and the acceptance runner both reach it there. Dex
# keeps its state in memory, so there is one replica.

locals {
  # Whether a provider is deployed is no secret; its configuration is.
  identity_provider = toset(nonsensitive(var.identity_provider != null) ? ["dex"] : [])
  dex_port          = 5556
  # Pinned by the digest alone, as the server's image is.
  dex_image = nonsensitive(try(replace(var.identity_provider.image, "/:[^:@/]+@/", "@"), ""))
  # An app with external ingress is <app>.<the environment's domain>.
  issuer = "https://dex.${azurerm_container_app_environment.platform.default_domain}/dex"
}

resource "azurerm_container_app" "dex" {
  for_each = local.identity_provider

  name                         = each.key
  resource_group_name          = local.resource_group.name
  container_app_environment_id = azurerm_container_app_environment.platform.id
  revision_mode                = "Single"
  workload_profile_name        = "Consumption"
  tags                         = local.tags

  secret {
    name  = "config"
    value = jsonencode(merge(jsondecode(var.identity_provider.config), { issuer = local.issuer }))
  }

  ingress {
    external_enabled           = true
    target_port                = local.dex_port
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
      name   = each.key
      image  = local.dex_image
      cpu    = 0.25
      memory = "0.5Gi"
      # Each secret is a file named for it in the volume.
      args = ["dex", "serve", "${local.config_dir}/config"]

      volume_mounts {
        name = "config"
        path = local.config_dir
      }

      readiness_probe {
        transport               = "HTTP"
        port                    = local.dex_port
        path                    = "/dex/healthz"
        interval_seconds        = 5
        timeout                 = 3
        failure_count_threshold = 3
        success_count_threshold = 1
      }
    }
  }

  lifecycle {
    postcondition {
      condition     = "https://${self.ingress[0].fqdn}/dex" == local.issuer
      error_message = "Container Apps gave Dex another name than its issuer's."
    }
  }
}
