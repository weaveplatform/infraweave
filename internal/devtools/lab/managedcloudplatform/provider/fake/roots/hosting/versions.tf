# Every root a run applies commits versions.tf and .terraform.lock.hcl,
# which a run's preflight requires; the fixture roots pin the same
# Terraform as the roots they stand in for.
terraform {
  required_version = ">= 1.17.2"
  backend "local" {}
}
