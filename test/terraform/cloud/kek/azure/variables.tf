variable "subscription_id" {
  description = "The dedicated lab subscription the KEK live tests use: landing-zone/azure's subscription_id output."
  type        = string
}

variable "location" {
  description = "The resource group's and vault's region."
  type        = string
  default     = "uksouth"
}

variable "subject" {
  description = "The token subject that may sign in as the CI identity: the repository's immutable prefix (owner and repository IDs) and the key-encryption-keys environment, whose deployment branch rule admits main and cloud-run/*."
  type        = string
  default     = "repo:weaveplatform@336817058/infraweave@1436683462:environment:key-encryption-keys"
}
