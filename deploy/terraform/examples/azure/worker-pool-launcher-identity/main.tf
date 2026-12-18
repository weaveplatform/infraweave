# A private worker pool on AKS whose launchers have a cloud identity: the
# product worker module, given the launcher identity launcher.tf builds.
module "workers" {
  source = "../../../modules/workers/azure"

  ownership                  = var.ownership
  cloud                      = var.cloud
  cluster_stage              = var.cluster_stage
  cluster                    = var.cluster
  namespace                  = var.namespace
  installation               = var.installation
  artifacts                  = var.artifacts
  module_revision            = var.module_revision
  server                     = var.server
  management_credentials_ref = var.management_credentials_ref
  pools                      = var.pools
  resources                  = var.resources
  controller_replicas        = var.controller_replicas
  fips140                    = var.fips140
  timeouts                   = var.timeouts
  launcher_identity          = local.launcher_identity

  # The webhook gives a Pod the identity's token only if the credential
  # exists when the Pod is created.
  depends_on = [azurerm_federated_identity_credential.controller]
}
