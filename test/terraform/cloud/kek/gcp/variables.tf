variable "project_id" {
  description = "The dedicated lab project the KEK live tests use: landing-zone/gcp's project_id output."
  type        = string
}

variable "location" {
  description = "The key ring's location."
  type        = string
  default     = "global"
}

variable "repository_id" {
  description = "The numeric ID of the repository whose jobs may federate, which survives a rename or transfer that its name does not."
  type        = string
  default     = "1436683462"
}

variable "environment" {
  description = "The GitHub environment whose jobs may impersonate the CI service account, whose deployment branch rule admits main and cloud-run/*."
  type        = string
  default     = "key-encryption-keys"
}
