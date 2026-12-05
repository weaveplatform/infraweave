variable "ownership" {
  description = "Supplied by the lab coordinator: owner, batch, RFC 3339 expires_at and the io.infraweave.lab.* labels."
  type = object({
    owner      = string
    batch      = string
    expires_at = string
    labels     = map(string)
  })

  validation {
    condition     = lookup(var.ownership.labels, "io.infraweave.lab.owner", "") == var.ownership.owner
    error_message = "ownership.labels must carry io.infraweave.lab.owner with the owner's value."
  }
}

variable "cloud" {
  description = "The Azure tenant, subscription and location reserved for this fixture."
  type = object({
    identifiers = object({
      tenant_id           = string
      subscription_id     = string
      location            = string
      resource_group_name = string
    })
  })
}


locals {
  name_suffix = substr(sha256("${var.cloud.identifiers.subscription_id}/${var.ownership.owner}"), 0, 18)
  tags        = merge(var.ownership.labels, { "io.infraweave.lab.expires-at" = var.ownership.expires_at })
}

variable "test_principals" {
  description = "The Azure principal (object) IDs of the standing writer and deleter identities."
  type = object({
    writer  = string
    deleter = string
  })

  validation {
    condition = lower(var.test_principals.writer) != lower(var.test_principals.deleter) && alltrue([
      for id in var.test_principals : can(regex("^[[:xdigit:]]{8}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{12}$", id))
    ])
    error_message = "The writer and deleter must have distinct principal IDs."
  }
}

variable "test_role_ids" {
  description = "The ARM IDs of the standing writer and deleter role definitions."
  type = object({
    writer  = string
    deleter = string
  })
}
