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
  description = "The AWS account and region reserved for this fixture."
  type = object({
    identifiers = object({
      account_id = string
      region     = string
    })
  })
}

variable "test_roles" {
  description = "The two standing, same-account AWS roles used to exercise the object-store grants."
  type = object({
    writer  = string
    deleter = string
  })
}
