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

variable "tester_principal_id" {
  description = "The Azure principal (object) ID of the standing KEK and signer test identity."
  type        = string
}
