variable "name_prefix" {
  description = "The prefix of each created identity's name, which ends with its process mode."
  type        = string
}

variable "resource_group" {
  description = "The resource group the created identities live in."
  type        = string
}

variable "location" {
  description = "The Azure region of the created identities."
  type        = string
}

variable "process_modes" {
  description = "The server's process modes, one identity each."
  type        = list(string)
  default     = ["serve", "scheduler"]

  validation {
    condition     = length(var.process_modes) > 0 && length(distinct(var.process_modes)) == length(var.process_modes)
    error_message = "process_modes must name at least one process mode, each once."
  }
}

variable "identities" {
  description = "Existing user-assigned managed identities to take, by process mode, as resource IDs; the module then creates none. Null creates one per process mode."
  type        = map(string)
  default     = null

  validation {
    condition = var.identities == null || alltrue([
      for id in values(var.identities) : can(regex("^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.ManagedIdentity/userAssignedIdentities/[^/]+$", id))
    ])
    error_message = "Every entry of identities must be a user-assigned managed identity's resource ID."
  }
  validation {
    condition     = var.identities == null || toset(keys(var.identities)) == toset(var.process_modes)
    error_message = "identities must name exactly the process modes."
  }
}

variable "kubernetes_subjects" {
  description = "By process mode, the Kubernetes service account that signs in as its identity through AKS workload identity: the cluster's OIDC issuer and system:serviceaccount:<namespace>:<name>. Each entry is one federated identity credential."
  type = map(object({
    issuer  = string
    subject = string
  }))
  default = {}

  validation {
    condition     = alltrue([for mode in keys(var.kubernetes_subjects) : contains(var.process_modes, mode)])
    error_message = "kubernetes_subjects may name only process modes."
  }
  validation {
    condition     = alltrue([for s in values(var.kubernetes_subjects) : startswith(s.issuer, "https://") && startswith(s.subject, "system:serviceaccount:")])
    error_message = "Each Kubernetes subject needs an https issuer and a system:serviceaccount:<namespace>:<name> subject."
  }
}
