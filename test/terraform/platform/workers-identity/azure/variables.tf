variable "subscription_id" {
  description = "The dedicated lab subscription the managed cloud worker batches use: landing-zone/azure's subscription_id output."
  type        = string
}

variable "location" {
  description = "The resource groups' region, and the region the worker stages create clusters in."
  type        = string
  default     = "uksouth"
}

variable "subject" {
  description = "The token subject that may sign in as the identity: the repository's immutable prefix (owner and repository IDs) and the workers-cloud environment, whose branch rule admits only main."
  type        = string
  default     = "repo:weaveplatform@336817058/infraweave@1436683462:environment:workers-cloud"
}

variable "assignable_roles" {
  description = "The built-in roles the identity may assign, inside the worker resource group and only to service principals: what an AKS cluster's control plane, kubelet and Workload ID identities and the identity's own cluster access need."
  type        = list(string)
  default = [
    "Network Contributor",
    "Managed Identity Operator",
    "AcrPull",
    "Azure Kubernetes Service RBAC Cluster Admin",
    "Azure Kubernetes Service RBAC Admin",
    "Azure Kubernetes Service Cluster User Role",
  ]

  validation {
    condition     = length(var.assignable_roles) > 0 && !anytrue([for r in var.assignable_roles : contains(["Owner", "User Access Administrator", "Role Based Access Control Administrator"], r)])
    error_message = "assignable_roles must name at least one role and no role that can itself assign roles."
  }
}

variable "lab_dns_zone_id" {
  description = "The resource ID of dns/azure's zone, where platform applies create their verification and CNAME records. Null grants no record changes, so the identity cannot apply platform/azure."
  type        = string
  default     = null
}

variable "entra_application_object_id" {
  description = "The object ID of the lab's existing Entra application that an infraweave server creates Azure integrations' applications with, its cloud.azure.client_id's application. Null adds no federated credential."
  type        = string
  default     = null

  validation {
    condition     = var.entra_application_object_id == null || can(regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", var.entra_application_object_id))
    error_message = "entra_application_object_id must be a lowercase GUID."
  }
}

variable "google_service_accounts" {
  description = "The Google service accounts of infraweave servers hosted on Google Cloud that sign in as entra_application_object_id, by name, as unique IDs: platform/google's identity.unique_id."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for name, id in var.google_service_accounts : can(regex("^[a-z][a-z0-9-]{0,40}$", name)) && can(regex("^[0-9]{21}$", id))
    ])
    error_message = "google_service_accounts maps lowercase names to 21-digit service account unique IDs."
  }
}
