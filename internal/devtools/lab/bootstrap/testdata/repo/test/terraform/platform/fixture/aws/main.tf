# A one-time root built from terraform_data, so it needs no provider: a
# bucket name and a writer role, the role sensitive, as objectstore/aws
# outputs them.
terraform {
  backend "local" {}
}

variable "bucket" {
  type = string
}

variable "role" {
  type      = string
  sensitive = true
}

variable "region" {
  type    = string
  default = "eu-north-1"
}

resource "terraform_data" "bucket" {
  input = var.bucket
}

output "bucket" {
  value = terraform_data.bucket.output
}

output "roles" {
  value     = { writer = var.role }
  sensitive = true
}

output "region" {
  value = var.region
}
