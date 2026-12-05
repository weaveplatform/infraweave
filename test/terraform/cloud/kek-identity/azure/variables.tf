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
  description = "The immutable GitHub repository subject for the protected kek-cloud environment."
  type        = string
  default     = "repo:weaveplatform@336817058/infraweave@1436683462:environment:kek-cloud"
}
