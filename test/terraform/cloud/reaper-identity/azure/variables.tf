variable "subscription_id" {
  description = "The dedicated lab subscription the reaper reads and cleans: landing-zone/azure's subscription_id output. It has no default so the root never applies into a subscription nobody named."
  type        = string
}

variable "location" {
  description = "The region of the reaper identity's own resource group."
  type        = string
  default     = "uksouth"
}

variable "subject" {
  description = "The token subject that may sign in as the identity: the repository's immutable prefix (owner and repository IDs) and the main branch: the reaper's job waits on no environment, so its token names the ref it ran from."
  type        = string
  default     = "repo:weaveplatform@336817058/infraweave@1436683462:ref:refs/heads/main"
}

variable "run_resource_group_names" {
  description = "The resource groups that hold nothing but cloud runs' resources, where the reaper may delete: workers-identity/azure's resource_group_name and platform_resource_group_name outputs."
  type        = list(string)

  validation {
    condition     = length(var.run_resource_group_names) > 0
    error_message = "run_resource_group_names must name at least one resource group."
  }

  # The one-time roots keep their identities, vaults and accounts in
  # groups named *-ci-rg; a delete right there would let the reaper
  # remove what every later run signs in with.
  validation {
    condition     = !anytrue([for name in var.run_resource_group_names : endswith(lower(name), "-ci-rg")])
    error_message = "run_resource_group_names must not name a one-time root's *-ci-rg group."
  }
}

variable "lab_dns_zone_id" {
  description = "The resource ID of dns/azure's zone, whose A, CNAME and TXT record sets the reaper may delete."
  type        = string

  validation {
    condition     = can(regex("(?i)^/subscriptions/[^/]+/resourceGroups/[^/]+/providers/Microsoft\\.Network/dnszones/[^/]+$", var.lab_dns_zone_id))
    error_message = "lab_dns_zone_id must be the resource ID of a public DNS zone."
  }
}

variable "workers_resource_group_name" {
  description = "The worker stages' resource group, which the reaper's identifiers name: workers-identity/azure's resource_group_name output."
  type        = string
}

variable "workers_location" {
  description = "The worker stages' region, which the reaper's identifiers name: workers-identity/azure's location output."
  type        = string
}

variable "operator_application_client_id" {
  description = "The client ID of the operator application, whose service principal owns the integrations' Entra applications the reaper deletes: workers-identity/azure's operator_application.client_id output."
  type        = string

  validation {
    condition     = can(regex("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", var.operator_application_client_id))
    error_message = "operator_application_client_id must be an application's client ID, a lower-case GUID."
  }
}

variable "launcher_identity_id" {
  description = "The resource ID of workers-identity/azure's launchers' identity, whose federated identity credentials the reaper may read and delete: that root's launcher_identity output's id. Null, before that identity exists, grants nothing."
  type        = string
  default     = null

  validation {
    condition = var.launcher_identity_id == null || can(regex(
      "(?i)^/subscriptions/${var.subscription_id}/resourceGroups/[^/]+/providers/Microsoft\\.ManagedIdentity/userAssignedIdentities/[^/]+$", var.launcher_identity_id,
    ))
    error_message = "launcher_identity_id must be the resource ID of a user-assigned identity in the lab subscription."
  }
}
