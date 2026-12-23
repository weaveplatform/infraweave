# Every pool declares the controller's Kubernetes service account, whose
# token AKS's workload identity webhook projects into the labelled Pod,
# and the run's Azure and Google Cloud relying parties trust it by the
# cluster's OIDC issuer. The launchers assume their AWS role,
# workers-identity/aws's azure_role_arns.launcher, with the token of
# workers-identity/azure's launcher identity for the operator application:
# a federated identity credential on it, named for the run's owner, trusts
# the same service account, whose client-id annotation names it. The run's teardown deletes the credential; the reaper deletes
# one whose run is gone.

locals {
  controller_service_account = trimsuffix(substr("${var.installation.release_name}-worker-controller", 0, 63), "-")
  controller_subject         = "system:serviceaccount:${var.namespace.name}:${local.controller_service_account}"

  launcher_identity = var.launcher == null ? null : {
    service_account_annotations = {
      "azure.workload.identity/client-id"                        = var.launcher.client_id
      "azure.workload.identity/service-account-token-expiration" = "28800"
    }
    pod_labels = { "azure.workload.identity/use" = "true" }
    aws = {
      identity = "azure"
      role_arn = var.launcher.aws_role_arn
      audience = var.launcher.aws_audience
    }
    pool_identity = {
      provider = "KUBERNETES_SERVICE_ACCOUNT"
      issuer   = data.azurerm_kubernetes_cluster.launcher[0].oidc_issuer_url
      subject  = local.controller_subject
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
  subject                   = local.controller_subject

  # The data source reports the OIDC issuer and not the workload identity
  # webhook, which the cluster stage turns on with it.
  lifecycle {
    precondition {
      condition     = data.azurerm_kubernetes_cluster.launcher[0].oidc_issuer_enabled
      error_message = "The cluster has no OIDC issuer, so no launcher can take the identity."
    }
  }
}
