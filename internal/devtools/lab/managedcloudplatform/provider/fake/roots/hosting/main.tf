# The fake cloud's hosting root: the variables of a hosting root, the
# platform and inventory outputs of its shape, and one resource file in
# the fake cloud's directory for the resources a real root creates. It
# declares only terraform_data, so it needs no provider download, and
# its committed lock file is empty. The record, its file name and its
# labels match what fake.Terraform writes for the same variables.

variable "ownership" {
  type = object({ owner = string, hosting_environment = string, expires_at = string, labels = map(string) })
}
variable "provider_name" { type = string }
variable "domain_name" { type = string }
variable "operator_keys" { type = list(object({ id = string, secret_sha256 = string })) }
variable "image" { type = string }
# The -cover images run with their coverage collected, as the cloud
# roots' variable of the same name says; the fixture holds no server.
variable "coverage" {
  type    = bool
  default = false
}
# The FIPS 140-3 mode a --fips run sets, as the cloud roots' variable
# of the same name says; the fixture holds no process to give it to.
variable "fips140" {
  type    = string
  default = "off"
}
# The server identity and trust a hosting root takes, typed as the cloud
# roots type them; the fixture holds no server to give them to.
variable "task_role_name" {
  type    = string
  default = null
}
variable "identity_id" {
  type    = string
  default = null
}
variable "cloud_identity" {
  type = object({
    aws   = optional(object({ identity = string, role_arn = optional(string), audience = optional(string) }))
    azure = optional(object({ identity = string, tenant_id = string, client_id = string }))
    gcp = optional(object({
      identity                   = string
      project                    = string
      workload_identity_provider = optional(string)
      service_account            = optional(string)
      audience                   = optional(string)
    }))
  })
  default = {}
}
variable "fake_cloud_directories" { type = map(string) }
variable "identity_provider" {
  type      = object({ image = string, config = string })
  sensitive = true
  default   = null
}
variable "fail" {
  type    = bool
  default = false
}

locals {
  record = {
    kind  = "platform"
    id    = "platform/${var.ownership.owner}"
    scope = "region"
    labels = merge(var.ownership.labels, {
      "io.infraweave.lab.owner"      = var.ownership.owner
      "io.infraweave.lab.expires-at" = var.ownership.expires_at
    })
  }
  # <directory>/<kind>/<id with every character outside [A-Za-z0-9._-]
  # replaced by _>-<the first 12 hex digits of the id's SHA-256>.json
  file = "${var.fake_cloud_directories[var.provider_name]}/${local.record.kind}/${replace(local.record.id, "/[^A-Za-z0-9._-]/", "_")}-${substr(sha256(local.record.id), 0, 12)}.json"
}

resource "terraform_data" "platform" {
  input = {
    tags   = { "io.infraweave.lab.owner" = var.ownership.owner }
    image  = var.image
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
  depends_on = [terraform_data.platform]
  provisioner "local-exec" {
    command = "exit 1"
  }
}

output "platform" {
  value = {
    schema              = 1
    kind                = "platform"
    provider            = var.provider_name
    owner               = var.ownership.owner
    hosting_environment = var.ownership.hosting_environment
    public_url          = "https://${var.domain_name}"
    issuer              = nonsensitive(var.identity_provider != null) ? "https://${var.domain_name}:8443/dex" : null
  }
}

output "inventory" {
  value = [{
    kind      = "platform"
    id        = "platform/${var.ownership.owner}"
    scope     = "region"
    owned     = true
    owner     = var.ownership.owner
    lifecycle = "deployment"
  }]
}
