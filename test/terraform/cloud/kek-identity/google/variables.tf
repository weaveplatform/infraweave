variable "project_id" {
  description = "The dedicated lab project the KEK live tests use: landing-zone/google's project_id output."
  type        = string
}

variable "location" {
  description = "The key ring's location."
  type        = string
  default     = "global"
}

variable "repository" {
  description = "The GitHub repository whose workflows can assume the test identities."
  type        = string
  default     = "weaveplatform/infraweave"
}

variable "repository_id" {
  description = "The immutable numeric GitHub repository ID."
  type        = string
  default     = "1436683462"
}
