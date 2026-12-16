variable "organization" {
  description = "The test organization, which holds the run's sources repository; TF_VAR_organization sets it from LAB_GITHUB_ORGANIZATION."
  type        = string
}

variable "token" {
  description = "An organization owner's token, which creates and deletes the repository; TF_VAR_token sets it from LAB_GITHUB_ADMIN_TOKEN."
  type        = string
  sensitive   = true
}

variable "ownership" {
  description = "The run that owns the repository, as the cloud run supplies it to every stage: owner, hosting_environment, an RFC 3339 expires_at, and the io.infraweave.lab.* labels."
  type = object({
    owner               = string
    hosting_environment = string
    expires_at          = string
    labels              = map(string)
  })

  # The reaper's GitHub sweeper reads the owner back from the repository's
  # name, which it matches as infraweave-lab-iw-lab-<1 to 60 of a-z, 0-9
  # and hyphens>-sources.
  # ref: internal/devtools/lab/journal/sources.go sourcesPattern
  validation {
    condition     = can(regex("^iw-lab-[a-z0-9-]{1,60}$", var.ownership.owner)) && var.ownership.hosting_environment != ""
    error_message = "ownership.owner must be iw-lab- and 1 to 60 lowercase letters, digits or hyphens, and ownership.hosting_environment must be set."
  }

  validation {
    condition     = can(timeadd(var.ownership.expires_at, "0s"))
    error_message = "ownership.expires_at must be an RFC 3339 timestamp."
  }

  validation {
    condition     = lookup(var.ownership.labels, "io.infraweave.lab.owner", null) == var.ownership.owner
    error_message = "ownership.labels must carry io.infraweave.lab.owner with ownership.owner's value."
  }
}
