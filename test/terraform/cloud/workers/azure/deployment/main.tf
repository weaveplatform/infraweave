# The deployment stage of the AKS worker hosting acceptance: the shared
# module from this checkout installs the worker chart and its pools into the
# cluster the cluster stage built or verified.
module "workers" {
  source = "../../../../../../deploy/terraform/modules/workers/azure"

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
  timeouts                   = var.timeouts
  coverage                   = var.coverage
  launcher_identity          = local.launcher_identity
  fips140                    = var.fips140 == "off" ? null : var.fips140
}
