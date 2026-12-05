terraform {
  required_version = ">= 1.16.0"

  # infraweave-lab supplies the bucket, profile and run-specific key at init.
  backend "s3" {
    encrypt      = true
    use_lockfile = true
  }

  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "8.12.0"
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

provider "google" {
  project = var.cloud.identifiers.project_id
  region  = var.cloud.identifiers.location
}

# Kubernetes and Helm reach the cluster stage's endpoint, trusting only its
# CA, with a token gke-gcloud-auth-plugin mints from the caller's gcloud
# credentials for each connection, so a long install never outlives a
# token and none is written to state. The caller's identity holds
# cluster-admin through its roles/container.admin.
locals {
  kubernetes_exec = {
    api_version = "client.authentication.k8s.io/v1beta1"
    command     = "gke-gcloud-auth-plugin"
    args        = []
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
