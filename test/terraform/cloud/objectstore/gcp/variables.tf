variable "project_id" {
  description = "The dedicated lab project the object-storage-drivers job uses: landing-zone/gcp's project_id output."
  type        = string
}

variable "location" {
  description = "The bucket's location."
  type        = string
  default     = "us-central1"
}

variable "repository" {
  description = "The GitHub repository whose workflow may federate, as owner/name."
  type        = string
  default     = "weaveplatform/infraweave"
}

variable "repository_id" {
  description = "The repository's numeric ID, which survives a rename or transfer that its name does not."
  type        = string
  default     = "1436683462"
}

variable "workflow" {
  description = "The one workflow file that may federate."
  type        = string
  default     = ".github/workflows/cloud-hosting-environments.yml"
}

variable "environment" {
  description = "The GitHub environment the workflow's job runs in, whose deployment branch rule admits main and cloud-run/*."
  type        = string
  default     = "object-storage-drivers"
}
