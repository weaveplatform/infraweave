# A root with no secrets, built from terraform_data so it needs no provider.
terraform {
  backend "local" {}
}

resource "terraform_data" "base" {
  input = "base"
}

output "id" {
  value = terraform_data.base.id
}
