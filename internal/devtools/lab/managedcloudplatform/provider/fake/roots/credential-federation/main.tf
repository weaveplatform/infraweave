# The fake cloud's credential federation root: the variables a
# run-deploys-into cloud's relying-party root takes, its relying_parties
# and inventory outputs of their shape, and one resource file in the fake
# cloud target_cloud names for every relying party it prints. It declares
# only terraform_data, so it needs no provider download, and its
# committed lock file is empty. The record, its file name, its labels and
# the value hashes match what fake.Terraform writes for the same
# variables.

variable "ownership" {
  type = object({ owner = string, hosting_environment = string, expires_at = string, labels = map(string) })
}
variable "issuer" { type = string }
variable "audience" { type = string }
variable "space_id" { type = string }
variable "target_cloud" { type = string }
# The variables only one cloud's relying-party root takes, typed as that
# root types them; the fixture creates no principal to give them to.
variable "account_slug" {
  type    = string
  default = null
}
variable "server_principal_arn" {
  type    = string
  default = null
}
variable "worker_principal_arns" {
  type    = map(string)
  default = null
}
variable "worker_identities" {
  type    = map(object({ issuer = string, subject = string, audience = string }))
  default = null
}
variable "role_scope" {
  type    = object({ iam_path = string, permissions_boundary = string })
  default = null
}
variable "landing_zone_role_arn" {
  type    = string
  default = null
}
variable "fake_cloud_directories" { type = map(string) }

locals {
  owner = var.ownership.owner
  record = {
    kind  = "relying-parties"
    id    = "relying-parties/${local.owner}"
    scope = "region"
    labels = merge(var.ownership.labels, {
      "io.infraweave.lab.owner"      = local.owner
      "io.infraweave.lab.expires-at" = var.ownership.expires_at
    })
  }
  # <directory>/<kind>/<id with every character outside [A-Za-z0-9._-]
  # replaced by _>-<the first 12 hex digits of the id's SHA-256>.json
  file = "${var.fake_cloud_directories[var.target_cloud]}/${local.record.kind}/${replace(local.record.id, "/[^A-Za-z0-9._-]/", "_")}-${substr(sha256(local.record.id), 0, 12)}.json"

  # Each cloud's token relying parties as its real root names them, aws's
  # for a cloud with no root of its own, then
  # a granting and a refusing relying party of the server-assumed path, a
  # refusing worker one and a granting worker one for each worker pool
  # cloud, as fake.Terraform prints them.
  token_parties = {
    aws = [
      { name = "token", path = "infraweave-issued-oidc-token", pool = null, expect = "granted" },
      { name = "token-other-space", path = "infraweave-issued-oidc-token", pool = null, expect = "refused" },
    ]
    azure = [
      { name = "token", path = "infraweave-issued-oidc-token", pool = null, expect = "granted" },
      { name = "token-other-stack", path = "infraweave-issued-oidc-token", pool = null, expect = "refused" },
    ]
    gcp = [
      { name = "token-impersonated", path = "infraweave-issued-oidc-token", pool = null, expect = "granted" },
      { name = "token-direct", path = "infraweave-issued-oidc-token", pool = null, expect = "granted" },
      { name = "token-other-space", path = "infraweave-issued-oidc-token", pool = null, expect = "refused" },
    ]
  }
  # The refusing relying parties of the assumed-role paths, as each
  # cloud's real root names them.
  refusals = lookup({
    azure = { server = "server-ungranted", worker = "worker-ungranted" }
    gcp   = { server = "server-ungranted", worker = "worker-untrusted" }
  }, var.target_cloud, { server = "server-other-stack", worker = "worker-untrusted" })

  parties = concat(lookup(local.token_parties, var.target_cloud, local.token_parties.aws), [
    { name = "server", path = "server-assumed-cloud-role", pool = null, expect = "granted" },
    { name = local.refusals.server, path = "server-assumed-cloud-role", pool = null, expect = "refused" },
    { name = local.refusals.worker, path = "worker-assumed-cloud-role", pool = null, expect = "refused" },
    { name = "worker-aws", path = "worker-assumed-cloud-role", pool = "aws", expect = "granted" },
    { name = "worker-azure", path = "worker-assumed-cloud-role", pool = "azure", expect = "granted" },
    { name = "worker-gcp", path = "worker-assumed-cloud-role", pool = "gcp", expect = "granted" },
  ])
}

resource "terraform_data" "relying_parties" {
  input = {
    tags   = { "io.infraweave.lab.owner" = local.owner }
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

output "relying_parties" {
  value = [for p in local.parties : {
    cloud                   = var.target_cloud
    credential_issuing_path = p.path
    worker_pool_cloud       = p.pool
    name                    = p.name
    expect                  = p.expect
    grant = (var.target_cloud == "aws" || p.path == "infraweave-issued-oidc-token" ||
      var.target_cloud == "gcp" && p.path == "worker-assumed-cloud-role" ? "direct" :
    p.expect == "granted" ? "granted-at-run-time" : "never")
    stack     = "fed-${var.target_cloud}-${p.name}"
    principal = { role_arn = "fake:${var.target_cloud}:${local.owner}:${p.name}" }
    value = {
      locator = "fake://${var.target_cloud}/${p.name}"
      sha256  = sha256("${local.owner}/${var.target_cloud}/${p.name}")
    }
  }]
  depends_on = [terraform_data.relying_parties]
}

output "inventory" {
  value = [{
    kind      = local.record.kind
    id        = local.record.id
    scope     = local.record.scope
    owned     = true
    owner     = local.owner
    lifecycle = "deployment"
  }]
}
