# The run's owner, which infraweave-lab's vcs platform passes in the
# stage's variables file. Its cleanup destroys the root only once the
# state shows this owner, and this resource is where the state records it.
variable "owner" {
  description = "The run's owner: iw-lab- and a unique suffix."
  type        = string

  validation {
    condition     = can(regex("^iw-lab-[a-z0-9-]{1,60}$", var.owner))
    error_message = "Use the run's iw-lab- prefixed owner."
  }
}

resource "terraform_data" "owner" {
  input = { "io.infraweave.lab.owner" = var.owner }
}
