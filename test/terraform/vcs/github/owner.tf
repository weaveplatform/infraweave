variable "owner" {
  description = "The owner of a run's isolated Terraform state."
  type        = string
  default     = null

  validation {
    condition     = var.owner == null || can(regex("^iw-lab-[a-z0-9-]{1,60}$", var.owner))
    error_message = "Use the owner from the run's deployment journal."
  }
}

resource "terraform_data" "owner" {
  count = var.owner == null ? 0 : 1
  input = { "io.infraweave.lab.owner" = var.owner }
}
