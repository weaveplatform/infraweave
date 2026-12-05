terraform {
  required_version = ">= 1.16.0"

  # infraweave-lab supplies the bucket, profile and run-specific key at init.
  backend "s3" {
    encrypt      = true
    use_lockfile = true
  }

  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = "5.15.0"
    }
    helm = {
      source  = "hashicorp/helm"
      version = "3.3.0"
    }
    http = {
      source  = "hashicorp/http"
      version = "3.6.3"
    }
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "3.6.0"
    }
  }
}

# The caller's own Azure CLI sign-in, which must already resolve to the lab
# tenant and subscription; the provider asks for no other, and the
# workers identity cannot register resource providers, so none is.
provider "azurerm" {
  features {}
  tenant_id                       = var.cloud.identifiers.tenant_id
  subscription_id                 = var.cloud.identifiers.subscription_id
  resource_provider_registrations = "none"
}

# Kubernetes and Helm reach the cluster stage's endpoint, trusting only its
# CA, with an Entra ID token kubelogin mints from the caller's Azure CLI
# sign-in for each connection, so a long install never outlives a token.
# The caller holds Azure Kubernetes Service RBAC Cluster Admin through the
# cluster stage's assignment; the cluster has no local account to fall back
# to.
locals {
  kubernetes_exec = {
    api_version = "client.authentication.k8s.io/v1beta1"
    command     = "kubelogin"
    # The AKS Entra ID server application, the audience of every AKS API
    # server token.
    # ref: https://learn.microsoft.com/en-us/azure/aks/kubelogin-authentication
    args = ["get-token", "--login", "azurecli", "--server-id", "6dae42f8-4368-4678-94ff-3960e28e3630"]
  }
}

provider "kubernetes" {
  host                   = var.cluster_stage.endpoint
  cluster_ca_certificate = var.cluster_stage.ca_certificate

  exec {
    api_version = local.kubernetes_exec.api_version
    command     = local.kubernetes_exec.command
    args        = local.kubernetes_exec.args
  }
}

provider "helm" {
  kubernetes = {
    host                   = var.cluster_stage.endpoint
    cluster_ca_certificate = var.cluster_stage.ca_certificate
    exec                   = local.kubernetes_exec
  }
}
