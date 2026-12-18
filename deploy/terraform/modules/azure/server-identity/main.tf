# The infraweave server's Azure identity: one user-assigned managed
# identity per process mode, or the identities the operator gives it,
# with a federated identity credential for each Kubernetes service
# account that runs as one through AKS workload identity. The identity
# holds no Microsoft Graph permission: with cloud.azure.identity azure
# it signs in to Entra ID as the installation's operator application,
# whose federated credential trusts the identity's token, so the
# operator application owns every integration application whichever
# cloud hosts the server. The storage, database and key grants are the
# hosting module's, which assigns them to the identities this module
# outputs.
#
# The identity's tokens name the tenant's v2.0 issuer and its object ID,
# which the operator application's federated credential and an AWS
# cross-cloud role trust. The issuer comes from the provider's tenant,
# which is the identities', because it is known when Terraform plans: a
# cross-cloud role groups its identities by issuer, one OIDC provider
# each, when it plans, and an identity's own tenant_id is known only once
# the identity exists.
# ref: decision 0020 § "Installation identities"
# ref: decision 0020 § "Hosting across AWS and Azure"

data "azurerm_client_config" "current" {}

locals {
  create = var.identities == null
  issuer = "https://login.microsoftonline.com/${data.azurerm_client_config.current.tenant_id}/v2.0"
  # A resource ID's fifth and ninth segments are its resource group and
  # its name.
  taken = local.create ? {} : {
    for mode, id in var.identities : mode => { resource_group = split("/", id)[4], name = split("/", id)[8] }
  }
  identity = {
    for mode, i in merge(azurerm_user_assigned_identity.this, data.azurerm_user_assigned_identity.taken) : mode => {
      id           = i.id
      client_id    = i.client_id
      principal_id = i.principal_id
    }
  }
}

resource "azurerm_user_assigned_identity" "this" {
  for_each            = toset(local.create ? var.process_modes : [])
  name                = "${var.name_prefix}${each.key}"
  resource_group_name = var.resource_group
  location            = var.location
}

data "azurerm_user_assigned_identity" "taken" {
  for_each            = local.taken
  name                = each.value.name
  resource_group_name = each.value.resource_group
}

resource "azurerm_federated_identity_credential" "kubernetes" {
  for_each                  = var.kubernetes_subjects
  name                      = "kubernetes-${each.key}"
  user_assigned_identity_id = local.identity[each.key].id
  issuer                    = each.value.issuer
  subject                   = each.value.subject
  audience                  = ["api://AzureADTokenExchange"]
}
