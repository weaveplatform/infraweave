variable "project" {
  description = "The hosting project: the created service accounts live in it, and its GKE workload identity pool, <project>.svc.id.goog, names the Kubernetes service accounts. It must not be cloud.gcp.project, the integration project."
  type        = string
}

variable "name_prefix" {
  description = "The prefix of each created service account's ID, which ends with its process mode."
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
  validation {
    condition     = alltrue([for mode in var.process_modes : can(regex("^[a-z][-a-z0-9]*$", mode))])
    error_message = "Each process mode must be lower-case letters, digits and hyphens, as a service account ID needs."
  }
}

variable "service_accounts" {
  description = "Existing service accounts to take, by process mode, as emails; the module then creates none. Null creates one per process mode."
  type        = map(string)
  default     = null

  validation {
    condition     = var.service_accounts == null || alltrue([for email in values(var.service_accounts) : can(regex("^[^@\\s]+@[^@\\s]+\\.iam\\.gserviceaccount\\.com$", email))])
    error_message = "Every entry of service_accounts must be a service account's email."
  }
  validation {
    condition     = var.service_accounts == null || toset(keys(var.service_accounts)) == toset(var.process_modes)
    error_message = "service_accounts must name exactly the process modes."
  }
}

variable "kubernetes_service_accounts" {
  description = "By process mode, the GKE Kubernetes service account, <namespace>/<name>, that runs as its service account through Workload Identity Federation for GKE. Each is granted roles/iam.workloadIdentityUser on its service account, the binding the metadata server needs to answer ID tokens."
  type        = map(string)
  default     = {}

  validation {
    condition     = alltrue([for mode in keys(var.kubernetes_service_accounts) : contains(var.process_modes, mode)])
    error_message = "kubernetes_service_accounts may name only process modes."
  }
  validation {
    condition     = alltrue([for ksa in values(var.kubernetes_service_accounts) : can(regex("^[a-z0-9][-a-z0-9]*/[a-z0-9][-.a-z0-9]*$", ksa))])
    error_message = "Each Kubernetes service account must be <namespace>/<name>."
  }
}
