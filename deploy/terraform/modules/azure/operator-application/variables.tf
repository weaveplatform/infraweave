variable "display_name" {
  description = "The display name of the operator application the module creates."
  type        = string
  default     = "infraweave operator"
}

variable "existing" {
  description = "An existing operator application to take, by its client ID and object ID; the module then creates only its federated credentials, and the application must already hold Microsoft Graph's Application.ReadWrite.OwnedBy. Null creates the application."
  type = object({
    client_id = string
    object_id = string
  })
  default = null

  validation {
    condition = var.existing == null || alltrue([
      for id in [try(var.existing.client_id, ""), try(var.existing.object_id, "")] :
      can(regex("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$", id))
    ])
    error_message = "existing.client_id and existing.object_id must be GUIDs."
  }
}

variable "federated_credentials" {
  description = "One federated identity credential per server identity, by name: the issuer and subject a server-identity module outputs for each process mode, on whichever cloud hosts it, or the installation's federation issuer and infraweave.server for cloud.azure.identity platform. Each credential's audience is api://AzureADTokenExchange."
  type = map(object({
    issuer  = string
    subject = string
  }))
  default = {}

  validation {
    condition     = length(var.federated_credentials) <= 20
    error_message = "An Entra application holds at most 20 federated identity credentials."
  }
  validation {
    condition     = alltrue([for name in keys(var.federated_credentials) : can(regex("^[A-Za-z0-9][-_A-Za-z0-9]{2,119}$", name))])
    error_message = "Each credential's name must be 3 to 120 letters, digits, hyphens and underscores, starting with a letter or digit."
  }
  validation {
    condition     = alltrue([for c in values(var.federated_credentials) : startswith(c.issuer, "https://") && c.subject != ""])
    error_message = "Each credential needs an https issuer and a subject."
  }
}
