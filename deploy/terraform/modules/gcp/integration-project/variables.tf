variable "project" {
  description = "The integration project, cloud.gcp.project: either create = {project_id, folder_id or org_id}, a new project in the folder or organization you name, or existing = <project ID>, an existing empty project. It must hold nothing but the service accounts the server creates."
  type = object({
    create = optional(object({
      project_id = string
      folder_id  = optional(string)
      org_id     = optional(string)
    }))
    existing = optional(string)
  })

  validation {
    condition     = (var.project.create == null) != (var.project.existing == null)
    error_message = "project needs exactly one of create and existing."
  }
  validation {
    condition     = var.project.create == null || (try(var.project.create.folder_id, null) == null) != (try(var.project.create.org_id, null) == null)
    error_message = "project.create needs exactly one of folder_id and org_id."
  }
  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,28}[a-z0-9]$", coalesce(try(var.project.create.project_id, null), var.project.existing, "-")))
    error_message = "The integration project's ID must be a Google Cloud project ID."
  }
}

variable "server_members" {
  description = "The IAM members of the server's own identities on Google Cloud, such as gcp/server-identity's member outputs, granted Service Account Admin and Token Creator in the integration project."
  type        = list(string)
  default     = []

  validation {
    condition     = alltrue([for m in var.server_members : can(regex("^(serviceAccount|principal|principalSet):", m))])
    error_message = "Each server member must be a service account or a workload identity principal."
  }
}

variable "federated_servers" {
  description = "For a server hosted on AWS or Azure: the identity project, outside the integration project, that holds the installation service account (account_id) and one workload identity pool (pool_id) with one provider per server identity, keyed by the provider's ID. Each server is {provider = \"aws\" | \"azure\", issuer, subject, audience}, the issuer and subject the hosting cloud's server-identity outputs; audience is the Entra application an Azure server's managed identity asks tokens of, which the provider allows, and is ignored for aws, whose tokens name the provider itself."
  type = object({
    identity_project = string
    account_id       = string
    pool_id          = optional(string, "infraweave-servers")
    servers = map(object({
      provider = string
      issuer   = string
      subject  = string
      audience = optional(string)
    }))
  })
  default = null

  validation {
    condition     = var.federated_servers == null || alltrue([for s in values(try(var.federated_servers.servers, {})) : contains(["aws", "azure"], s.provider)])
    error_message = "Every federated server's provider must be aws or azure."
  }
  validation {
    condition     = var.federated_servers == null || alltrue([for s in values(try(var.federated_servers.servers, {})) : startswith(s.issuer, "https://") && s.subject != ""])
    error_message = "Every federated server needs an https issuer and a subject."
  }
  validation {
    condition     = var.federated_servers == null || alltrue([for s in values(try(var.federated_servers.servers, {})) : s.provider != "azure" || try(s.audience, null) != null])
    error_message = "An azure server needs the audience its managed identity's tokens are issued for."
  }
  validation {
    condition     = var.federated_servers == null || alltrue([for id in keys(try(var.federated_servers.servers, {})) : can(regex("^[a-z0-9][-a-z0-9]{2,31}$", id))])
    error_message = "Each federated server's key is its provider's ID: 4 to 32 lower-case letters, digits and hyphens."
  }
  validation {
    condition     = var.federated_servers == null || can(regex("^[a-z][-a-z0-9]{4,28}[a-z0-9]$", try(var.federated_servers.account_id, "")))
    error_message = "federated_servers.account_id must be a service account ID: 6 to 30 lower-case letters, digits and hyphens."
  }
}
