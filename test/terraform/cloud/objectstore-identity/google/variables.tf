variable "project_id" {
  description = "The dedicated lab project the objectstore-cloud job uses: landing-zone/google's project_id output."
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
  description = "The immutable numeric GitHub repository ID."
  type        = string
  default     = "1436683462"
}
