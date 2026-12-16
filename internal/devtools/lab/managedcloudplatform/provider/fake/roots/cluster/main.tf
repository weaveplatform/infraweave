# The fake cloud's worker cluster root: the variables of a cluster
# stage, the cluster output of its shape, and one cluster resource file,
# ready, in the fake cloud's directory. It declares only terraform_data,
# so it needs no provider download, and its committed lock file is
# empty. The record, its file name and its labels match what
# fake.Terraform writes for the same variables.

variable "ownership" {
  type = object({ owner = string, hosting_environment = string, expires_at = string, labels = map(string) })
}
variable "cloud" {
  type = object({ provider = string, identifiers = map(string) })
}
variable "cluster_id" { type = string }
variable "name" { type = string }
variable "endpoint" { type = string }
variable "ca_certificate" { type = string }
variable "fake_cloud_directories" { type = map(string) }
variable "fail" {
  type    = bool
  default = false
}

locals {
  record = {
    kind  = "cluster"
    id    = var.cluster_id
    scope = "region"
    state = "ready"
    labels = merge(var.ownership.labels, {
      "io.infraweave.lab.owner"      = var.ownership.owner
      "io.infraweave.lab.expires-at" = var.ownership.expires_at
    })
  }
  # <directory>/<kind>/<id with every character outside [A-Za-z0-9._-]
  # replaced by _>-<the first 12 hex digits of the id's SHA-256>.json
  file = "${var.fake_cloud_directories[var.cloud.provider]}/${local.record.kind}/${replace(local.record.id, "/[^A-Za-z0-9._-]/", "_")}-${substr(sha256(local.record.id), 0, 12)}.json"
}

resource "terraform_data" "cluster" {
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

resource "terraform_data" "failure" {
  count      = var.fail ? 1 : 0
  depends_on = [terraform_data.cluster]
  provisioner "local-exec" {
    command = "exit 1"
  }
}

output "cluster" {
  value = {
    schema              = 1
    kind                = "worker-cluster"
    owner               = var.ownership.owner
    hosting_environment = var.ownership.hosting_environment
    provider            = var.cloud.provider
    id                  = var.cluster_id
    name                = var.name
    endpoint            = var.endpoint
    ca_certificate      = var.ca_certificate
    owned               = true
    inventory = [{
      kind      = "cluster"
      id        = var.cluster_id
      scope     = "region"
      owned     = true
      owner     = var.ownership.owner
      lifecycle = "cluster"
    }]
  }
}
