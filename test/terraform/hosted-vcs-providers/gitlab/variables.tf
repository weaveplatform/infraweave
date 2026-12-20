variable "host" {
  description = "GitLab's https URL: the container's, or https://gitlab.com."
  type        = string
  default     = "https://localhost:8443"
}

variable "ca_file" {
  description = "A PEM file of the certificate the container serves; empty trusts the system's roots alone, as gitlab.com's certificate needs."
  type        = string
}

variable "group" {
  description = "The path of the group that holds the projects, in the container. Under parent_group the run's group is named as a run repository is, so a sweep reads its age from its name."
  type        = string
  default     = "lab"
}

variable "parent_group" {
  description = "The full path of an existing group the run's group is made under, on gitlab.com: a free user may make subgroups of a group they own, never a top-level group. Null makes the group at the top of the container."
  type        = string
  default     = null
}

variable "token" {
  description = "An existing personal access token, scope api, of the parent group's owner, which the outputs hand on in place of a token the root mints: minting another user's token, as making a user, is an administrator's call gitlab.com refuses."
  type        = string
  sensitive   = true
  default     = null

  validation {
    condition     = (var.token == null) == (var.parent_group == null)
    error_message = "Set token exactly when parent_group is set."
  }
}

variable "suffix" {
  description = "What makes the run's project names unique: the Unix time the run starts, then its ID, so the vcs platform's sweep reads a leftover's age from its name."
  type        = string

  validation {
    condition     = can(regex("^[0-9]+-[0-9A-Za-z-]+$", var.suffix))
    error_message = "The suffix is the run's start as Unix time, a hyphen, then its ID."
  }
}

variable "lab_executable" {
  description = "The infraweave-lab executable, which pushes each repository's history."
  type        = string
}
