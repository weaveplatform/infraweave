# The launchers' cloud identity on AKS: one user-assigned managed
# identity, with a federated identity credential that trusts the cluster's
# OIDC issuer for the controller's service account. AKS's workload
# identity webhook gives the controller the identity's token through the
# service account's client-id annotation and the Pod's use label, and
# every pool declares the identity as its AZURE_MANAGED_IDENTITY by its
# principal ID, the sub of its tokens.
#
# The identity holds no role assignment and no Microsoft Graph
# permission. Run Pods get no identity.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting across AWS and Azure"

locals {
  # The chart names it <release>-worker-controller, cut to 63 characters.
  controller_service_account = trimsuffix(substr("${var.installation.release_name}-worker-controller", 0, 63), "-")
  # The cloud's tenant, the identity's, which unlike the identity's own
  # tenant_id is known when Terraform plans the AWS role's OIDC provider.
  issuer = "https://login.microsoftonline.com/${var.cloud.identifiers.tenant_id}/v2.0"

  launcher_identity = merge(
    {
      service_account_annotations = { "azure.workload.identity/client-id" = azurerm_user_assigned_identity.launcher.client_id }
      pod_labels                  = { "azure.workload.identity/use" = "true" }
      pool_identity = {
        provider = "AZURE_MANAGED_IDENTITY"
        issuer   = local.issuer
        subject  = azurerm_user_assigned_identity.launcher.principal_id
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
  subject                   = "system:serviceaccount:${var.namespace.name}:${local.controller_service_account}"

  # The data source reports the OIDC issuer and not the workload identity
  # webhook, which the cluster must also run.
  lifecycle {
    precondition {
      condition     = data.azurerm_kubernetes_cluster.workers.oidc_issuer_enabled
      error_message = "The cluster has no OIDC issuer, so no launcher can take the identity."
    }
  }
}
