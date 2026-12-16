# The fake cloud's run-sources root: the variables of the run-sources
# root, the sources and inventory outputs of its shape, and one record in
# the hosting cloud's directory for the repository a real root creates in
# the test GitHub organization. The record carries no labels, so no
# owner search of the cloud lists it; the controls' GitHub stand-in
# answers the repository present while it exists. It declares only
# terraform_data, so it needs no provider download, and its committed
# lock file is empty. The record and its file name match what
# fake.Terraform writes for the same variables.

variable "organization" { type = string }
variable "token" {
  type      = string
  sensitive = true
}
variable "ownership" {
  type = object({ owner = string, hosting_environment = string, expires_at = string, labels = map(string) })
}
variable "fake_cloud_directories" { type = map(string) }

locals {
  name = "infraweave-lab-${var.ownership.owner}-sources"
  record = {
    kind   = "github-repository"
    id     = "${var.organization}/${local.name}"
    scope  = "global"
    labels = {}
  }
  # <directory>/<kind>/<id with every character outside [A-Za-z0-9._-]
  # replaced by _>-<the first 12 hex digits of the id's SHA-256>.json
  file = "${var.fake_cloud_directories[var.ownership.hosting_environment]}/${local.record.kind}/${replace(local.record.id, "/[^A-Za-z0-9._-]/", "_")}-${substr(sha256(local.record.id), 0, 12)}.json"
}

resource "terraform_data" "sources" {
  input = {
    tags   = { "io.infraweave.lab.owner" = var.ownership.owner }
    file   = local.file
    record = jsonencode(local.record)
  }
  provisioner "local-exec" {
    command     = "mkdir -p \"$(dirname \"$FILE\")\" && printf '%s\\n' \"$RECORD\" > \"$FILE\""
    environment = { FILE = self.input.file, RECORD = self.input.record }
  }
  provisioner "local-exec" {
    when        = destroy
    command     = "rm -f \"$FILE\""
    environment = { FILE = self.input.file }
  }
}

output "sources" {
  value = {
    provider     = "github"
    organization = var.organization
    name         = local.name
    url          = "https://github.com/${var.organization}/${local.name}.git"
  }
}

output "inventory" {
  value = [{
    kind      = "github:repository"
    id        = local.record.id
    scope     = "global"
    owned     = true
    owner     = var.ownership.owner
    lifecycle = "deployment"
  }]
}
