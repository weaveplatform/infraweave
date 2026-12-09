variable "workspace" {
  description = "The lab workspace, which holds the repositories."
  type        = string
}

variable "project_key" {
  description = "The workspace's project the repositories belong to."
  type        = string
}

variable "adopt" {
  description = "The keys of local.names whose repository the workspace holds and the state lacks, which the vcs platform finds before each apply."
  type        = set(string)
  default     = []

  validation {
    condition     = alltrue([for k in var.adopt : contains(["lab", "other"], k)])
    error_message = "Adopt only the root's repositories: lab and other."
  }
}

variable "suffix" {
  description = "What makes the run's repository names unique: the Unix time the run starts, then its ID, so the vcs platform's sweep reads a leftover's age from its name."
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
