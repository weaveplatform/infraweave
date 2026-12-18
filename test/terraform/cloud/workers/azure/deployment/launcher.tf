# The launchers run as workers-identity/azure's launcher identity: a
# federated identity credential on it, named for the run's owner, trusts
# the cluster's OIDC issuer for the controller's service account, which
# AKS's workload identity webhook gives the identity's token through the
# client-id annotation and the Pod label. The launchers assume their AWS
# role, workers-identity/aws's azure_role_arns.launcher, with that
# identity's token for the operator application, and every pool
# declares the identity as an AZURE_MANAGED_IDENTITY of the tenant's v2.0
# issuer. The run's teardown deletes the credential; the reaper deletes
# one whose run is gone.

locals {
  controller_service_account = trimsuffix(substr("${var.installation.release_name}-worker-controller", 0, 63), "-")

  launcher_identity = var.launcher == null ? null : {
    service_account_annotations = { "azure.workload.identity/client-id" = var.launcher.client_id }
    pod_labels                  = { "azure.workload.identity/use" = "true" }
    aws = {
      identity = "azure"
      role_arn = var.launcher.aws_role_arn
      audience = var.launcher.aws_audience
    }
    pool_identity = {
      provider = "AZURE_MANAGED_IDENTITY"
      issuer   = "https://login.microsoftonline.com/${var.cloud.identifiers.tenant_id}/v2.0"
      subject  = var.launcher.principal_id
    }
  }
}

data "azurerm_kubernetes_cluster" "launcher" {
  count               = var.launcher == null ? 0 : 1
  name                = var.cluster_stage.name
  resource_group_name = var.cloud.identifiers.resource_group_name
}

resource "azurerm_federated_identity_credential" "launcher" {
  count                     = var.launcher == null ? 0 : 1
  name                      = var.ownership.owner
  user_assigned_identity_id = var.launcher.identity_id
  issuer                    = data.azurerm_kubernetes_cluster.launcher[0].oidc_issuer_url
  audience                  = ["api://AzureADTokenExchange"]
  subject                   = "system:serviceaccount:${var.namespace.name}:${local.controller_service_account}"

  # The data source reports the OIDC issuer and not the workload identity
  # webhook, which the cluster stage turns on with it.
  lifecycle {
    precondition {
      condition     = data.azurerm_kubernetes_cluster.launcher[0].oidc_issuer_enabled
      error_message = "The cluster has no OIDC issuer, so no launcher can take the identity."
    }
  }
}
