terraform {
  required_version = ">= 1.16.0"

  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = ">= 5.15.0"
    }
    helm = {
      source  = "hashicorp/helm"
      version = ">= 3.3.0"
    }
    http = {
      source  = "hashicorp/http"
      version = ">= 3.6.3"
    }
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = ">= 3.5.0"
    }
  }
}
