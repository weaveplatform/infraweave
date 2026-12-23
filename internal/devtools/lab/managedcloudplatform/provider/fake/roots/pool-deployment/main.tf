# The fake cloud's worker pool deployment root: the variables of a
# deployment stage, the hosting output of its shape, and one namespace
# resource file in the fake cloud's directory, scoped to the cluster
# stage it deploys into. It declares only terraform_data, so it needs no
# provider download, and its committed lock file is empty. The record,
# its file name and its labels match what fake.Terraform writes for the
# same variables.

variable "ownership" {
  type = object({ owner = string, hosting_environment = string, expires_at = string, labels = map(string) })
}
variable "cloud" {
  type = object({ provider = string, identifiers = map(string) })
}
variable "cluster_stage" { type = any }
variable "cluster" { type = any }
variable "server" {
  type = object({ endpoint = string, tls = object({ system_roots = bool }) })
}
variable "pools" { type = any }
variable "module_revision" { type = string }
variable "artifacts" { type = any }
# A hosting output that reports another owner than the one applied, for a
# run's check of what a stage reports.
variable "reported_owner" {
  type    = string
  default = ""
}
# The -cover images run with their coverage collected, as the cloud
# roots' variable of the same name says; the fixture holds no server.
variable "coverage" {
  type    = bool
  default = false
}
# The launchers' identity the coordinator passes, of the worker pool
# cloud's shape: aws's role_arn and web_identity_issuer, azure's
# identity_id, client_id, principal_id, aws_role_arn and aws_audience, or
# gcp's service_account, unique_id and aws_role_arn. Null holds none.
variable "launcher" {
  type    = any
  default = null
}
# The FIPS 140-3 mode a --fips run sets, as the cloud roots' variable
# of the same name says; the fixture holds no process to give it to.
variable "fips140" {
  type    = string
  default = "off"
}
variable "fake_cloud_directories" { type = map(string) }
variable "fail" {
  type    = bool
  default = false
}

locals {
  record = {
    kind  = "namespace"
    id    = "${var.cluster_stage.id}/namespace/iw-workers"
    scope = var.cluster_stage.id
    labels = merge(var.ownership.labels, {
      "io.infraweave.lab.owner"      = var.ownership.owner
      "io.infraweave.lab.expires-at" = var.ownership.expires_at
    })
  }
  # <directory>/<kind>/<id with every character outside [A-Za-z0-9._-]
  # replaced by _>-<the first 12 hex digits of the id's SHA-256>.json
  file = "${var.fake_cloud_directories[var.cloud.provider]}/${local.record.kind}/${replace(local.record.id, "/[^A-Za-z0-9._-]/", "_")}-${substr(sha256(local.record.id), 0, 12)}.json"
}

resource "terraform_data" "installation" {
  input = {
    labels = { "io.infraweave.lab.owner" = var.ownership.owner }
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
  depends_on = [terraform_data.installation]
  provisioner "local-exec" {
    command = "exit 1"
  }
}

output "hosting" {
  value = {
    schema              = 1
    kind                = "worker-hosting"
    hosting_environment = var.ownership.hosting_environment
    expires_at          = var.ownership.expires_at
    owner               = var.reported_owner != "" ? var.reported_owner : var.ownership.owner
    cloud               = var.cloud
    cluster = {
      id                 = var.cluster_stage.id
      name               = var.cluster_stage.name
      cluster_id         = "lab-${var.cloud.provider}"
      kubernetes_version = "1.34"
      managed_profile    = "fixture"
      owned              = var.cluster_stage.owned
      network_ids        = ["network-1"]
    }
    namespace = {
      name  = "iw-workers"
      uid   = terraform_data.installation.id
      owned = true
    }
    installation = {
      release_name               = "infraweave-workers"
      chart_version              = "0.1.0"
      chart_sha256               = sha256("chart")
      controller_service_account = "controller"
      run_service_account        = "run"
      crds_owned                 = true
    }
    artifacts = {
      module_revision  = var.module_revision
      controller_image = var.artifacts.controller_image
      bootstrap_image  = var.artifacts.bootstrap_image
      runner_images    = var.artifacts.runner_images
    }
    pools = [for pool in var.pools : {
      resource_name     = pool.resource_name
      resource_uid      = "uid-${pool.resource_name}"
      mode              = "Managed"
      requested_pool_id = null
      capacity          = pool.capacity
      credentials_ref   = "pool-credentials"
    }]
    resources = { controller = {} }
    inventory = [{
      kind      = "namespace"
      id        = local.record.id
      scope     = local.record.scope
      owned     = true
      owner     = var.ownership.owner
      lifecycle = "setup"
    }]
  }
}

# The identity the real deployment roots print for the launcher variable,
# told apart by a key only its cloud's shape has; the azure pool declares
# its controller's service account under a fake cluster's issuer.
output "launcher_identity" {
  value = var.launcher == null ? null : (
    can(var.launcher.web_identity_issuer) ? {
      provider          = "AWS_IAM_ROLE"
      issuer            = var.launcher.web_identity_issuer
      subject           = var.launcher.role_arn
      aws_principal_arn = var.launcher.role_arn
      } : can(var.launcher.identity_id) ? {
      provider          = "KUBERNETES_SERVICE_ACCOUNT"
      issuer            = "https://oidc.example.test/fake/"
      subject           = "system:serviceaccount:iw-workers:workers-worker-controller"
      aws_principal_arn = var.launcher.aws_role_arn
      } : {
      provider          = "GCP_SERVICE_ACCOUNT"
      issuer            = "https://accounts.google.com"
      subject           = var.launcher.unique_id
      aws_principal_arn = var.launcher.aws_role_arn
    }
  )
}
