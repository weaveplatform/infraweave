# The launchers' cloud identities on AKS. Every pool declares the
# controller's Kubernetes service account, whose token AKS's workload
# identity webhook projects into a Pod with the use label: Entra
# applications and Google Cloud providers trust it by the cluster's OIDC
# issuer. Entra ID refuses a managed identity's token from AKS as another
# application's client assertion, so no pool declares one.
#
# AWS trusts one user-assigned managed identity, whose token names the
# tenant's issuer whatever cluster the launchers run on. A federated
# identity credential gives it to the service account, whose client-id
# annotation names it.
#
# The identity holds no role assignment and no Microsoft Graph
# permission. Run Pods get no identity.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting across AWS and Azure"

locals {
  # The chart names it <release>-worker-controller, cut to 63 characters.
  controller_service_account = trimsuffix(substr("${var.installation.release_name}-worker-controller", 0, 63), "-")
  controller_subject         = "system:serviceaccount:${var.namespace.name}:${local.controller_service_account}"
  # The cloud's tenant, the identity's, which unlike the identity's own
  # tenant_id is known when Terraform plans the AWS role's OIDC provider.
  issuer = "https://login.microsoftonline.com/${var.cloud.identifiers.tenant_id}/v2.0"

  launcher_identity = merge(
    {
      service_account_annotations = {
        "azure.workload.identity/client-id" = azurerm_user_assigned_identity.launcher.client_id
        # A run presents its phase's token whenever it needs a new Azure
        # token, until the 70 minute run timeout. The kubelet replaces the
        # token once a fifth of its lifetime is left, so eight hours leave
        # at least 96 minutes, where the default hour leaves 12.
        "azure.workload.identity/service-account-token-expiration" = "28800"
      }
      pod_labels = { "azure.workload.identity/use" = "true" }
      # The issuer as the cluster's tokens carry it, trailing slash included.
      pool_identity = {
        provider = "KUBERNETES_SERVICE_ACCOUNT"
        issuer   = data.azurerm_kubernetes_cluster.workers.oidc_issuer_url
        subject  = local.controller_subject
      }
    },
    var.aws_role == null ? {} : {
      aws = {
        identity = "azure"
        role_arn = module.aws_role[0].role_arns.launcher
        audience = var.entra_audience_client_id
      }
    },
  )
}

data "azurerm_kubernetes_cluster" "workers" {
  name                = var.cluster_stage.name
  resource_group_name = var.cloud.identifiers.resource_group_name
}

resource "azurerm_user_assigned_identity" "launcher" {
  name                = var.launcher.name
  resource_group_name = coalesce(var.launcher.resource_group_name, var.cloud.identifiers.resource_group_name)
  location            = coalesce(var.launcher.location, var.cloud.identifiers.location)
}

# An identity holds at most 20 federated credentials, one per cluster and
# service account it is given to.
resource "azurerm_federated_identity_credential" "controller" {
  name                      = "${var.namespace.name}-${local.controller_service_account}"
  user_assigned_identity_id = azurerm_user_assigned_identity.launcher.id
  issuer                    = data.azurerm_kubernetes_cluster.workers.oidc_issuer_url
  audience                  = ["api://AzureADTokenExchange"]
  subject                   = local.controller_subject

  # The data source reports the OIDC issuer and not the workload identity
  # webhook, which the cluster must also run.
  lifecycle {
    precondition {
      condition     = data.azurerm_kubernetes_cluster.workers.oidc_issuer_enabled
      error_message = "The cluster has no OIDC issuer, so no launcher can take the identity."
    }
  }
}
