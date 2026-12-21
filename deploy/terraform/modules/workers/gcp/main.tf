# The deployment half of GKE worker hosting: the infraweave-workers chart,
# installed from its published OCI package into a namespace the lab's setup
# already created, with the WorkerPools of var.pools, on the cluster stage's
# node pool. The caller configures the kubernetes and helm providers against
# the cluster stage's endpoint.
#
# No value here is a secret. Pool keys, tokens, the management API key and
# any CA bundle are Secrets that exist before this module runs and that it
# names only; Terraform never reads their data. The module makes no
# cloud identity: the caller grants the controller's Workload Identity
# Federation for GKE principal roles/iam.workloadIdentityUser on a service
# account and passes it as launcher_identity, which renders it into the
# chart's values, the service account annotation included, and declares
# it as the identity of each pool that declares none. Without it the
# controller talks only to the Kubernetes API and the infraweave server.
# The runs' Terraform is provider-free. The GKE metadata server answers
# the Pods without the node service account's token.

data "google_container_cluster" "target" {
  project  = var.cloud.identifiers.project_id
  name     = var.cluster_stage.name
  location = var.cloud.identifiers.location

  lifecycle {
    postcondition {
      condition     = self.id == var.cluster_stage.id && "https://${self.endpoint}" == var.cluster_stage.endpoint
      error_message = "The cluster stage's cluster is not the cluster of this name, at the endpoint the stage reported."
    }
    postcondition {
      condition     = startswith(self.master_version, "${var.cluster.kubernetes_version}.")
      error_message = "The cluster does not run cluster.kubernetes_version."
    }
    postcondition {
      condition     = !self.enable_autopilot && contains([for pool in self.node_pool : pool.name], var.cluster.node_pool)
      error_message = "The cluster is not GKE Standard with cluster.node_pool."
    }
  }
}

# The run budget is a node property on GKE Standard: every node of the pool
# must hold one run's Pod-local storage beside its system reservations.
locals {
  # Bytes per Kubernetes quantity suffix, for the storage quantities a
  # node's allocatable and run_size use.
  quantity_units = {
    ""   = 1
    "k"  = 1000
    "M"  = 1000000
    "G"  = 1000000000
    "T"  = 1000000000000
    "Ki" = 1024
    "Mi" = 1048576
    "Gi" = 1073741824
    "Ti" = 1099511627776
  }
  run_bytes = tonumber(regex("^[0-9]+", var.resources.storage.run_size)) * local.quantity_units[regex("[A-Za-z]*$", var.resources.storage.run_size)]

  node_selector = merge(var.resources.scheduling.node_selector, { "cloud.google.com/gke-nodepool" = var.cluster.node_pool })
}

data "kubernetes_nodes" "pool" {
  metadata {
    labels = { "cloud.google.com/gke-nodepool" = var.cluster.node_pool }
  }

  lifecycle {
    precondition {
      condition     = can(regex("^[0-9]+([KMGT]i|[kMGT])?$", var.resources.storage.run_size))
      error_message = "resources.storage.run_size must be a whole Kubernetes quantity such as 12Gi."
    }
    postcondition {
      condition = length(self.nodes) > 0 && alltrue([
        for node in self.nodes :
        tonumber(regex("^[0-9]+", node.status[0].allocatable["ephemeral-storage"])) * local.quantity_units[regex("[A-Za-z]*$", node.status[0].allocatable["ephemeral-storage"])] >= local.run_bytes
      ])
      error_message = "A node of cluster.node_pool has less allocatable ephemeral storage than resources.storage.run_size, or the pool has no node."
    }
  }

  depends_on = [data.google_container_cluster.target]
}

data "kubernetes_namespace_v1" "workers" {
  metadata {
    name = var.namespace.name
  }

  lifecycle {
    postcondition {
      condition     = self.metadata[0].uid != ""
      error_message = "namespace.name does not exist; the lab's setup creates it, and its Secrets, before this stage."
    }
  }
}

locals {
  managed = anytrue([for p in var.pools : p.mode == "Managed"])

  # ghcr.io/<owner>/<path> of oci://ghcr.io/<owner>/<path>
  chart_reference = trimprefix(var.artifacts.chart.source, "oci://")
  chart_registry  = split("/", local.chart_reference)[0]
  chart_path      = join("/", slice(split("/", local.chart_reference), 1, length(split("/", local.chart_reference))))
  chart_name      = basename(local.chart_reference)
  chart_sha256    = trimprefix(var.artifacts.chart.sha256, "sha256:")

  controller = split("@", var.artifacts.controller_image)
  bootstrap  = split("@", var.artifacts.bootstrap_image)
}

# A tag can move, so the version Helm pulls is resolved against the
# registry first and must name the published manifest digest. GHCR hands
# an anonymous pull token for a public package; it authorizes nothing else.
data "http" "chart_token" {
  url = "https://${local.chart_registry}/token?scope=repository:${local.chart_path}:pull&service=${local.chart_registry}"

  lifecycle {
    precondition {
      condition     = local.chart_registry == "ghcr.io"
      error_message = "artifacts.chart.source must be a public GHCR package, whose digest this module resolves anonymously."
    }
    postcondition {
      condition     = self.status_code == 200
      error_message = "GHCR refused an anonymous pull token for the chart; the package must be public."
    }
  }
}

data "http" "chart_manifest" {
  url    = "https://${local.chart_registry}/v2/${local.chart_path}/manifests/${var.artifacts.chart.version}"
  method = "HEAD"
  request_headers = {
    Accept        = "application/vnd.oci.image.manifest.v1+json"
    Authorization = "Bearer ${jsondecode(data.http.chart_token.response_body).token}"
  }

  lifecycle {
    postcondition {
      condition     = self.status_code == 200 && lookup(self.response_headers, "Docker-Content-Digest", "") == var.artifacts.chart.digest
      error_message = "The chart version on GHCR does not resolve to artifacts.chart.digest."
    }
  }
}

# A null launcher_identity renders exactly the values the chart is given
# without one, so its defaults give the controller no cloud identity.
# Each conditional yields one attribute, which Terraform unifies with {}
# as a map; one yielding two attributes of different types would not.
locals {
  launcher_values = merge(
    var.launcher_identity == null ? {} : {
      serviceAccount = { annotations = var.launcher_identity.service_account_annotations }
    },
    try(var.launcher_identity.aws, null) == null ? {} : {
      cloud = { aws = {
        identity = var.launcher_identity.aws.identity
        roleArn  = var.launcher_identity.aws.role_arn
        audience = var.launcher_identity.aws.audience
      } }
    },
  )
  launcher_controller    = var.launcher_identity == null ? {} : { podLabels = var.launcher_identity.pod_labels }
  launcher_pool_identity = try(var.launcher_identity.pool_identity, null) == null ? {} : { identity = var.launcher_identity.pool_identity }
}

resource "helm_release" "workers" {
  name             = var.installation.release_name
  namespace        = var.namespace.name
  create_namespace = false
  repository       = "oci://${local.chart_registry}/${dirname(local.chart_path)}"
  chart            = local.chart_name
  version          = var.artifacts.chart.version
  skip_crds        = var.installation.crds == "existing"
  wait             = true
  timeout          = var.timeouts.readiness_seconds

  values = [yamlencode(merge({
    clusterID       = var.cluster.cluster_id
    watchNamespaces = [var.namespace.name]
    controller = merge({
      image          = { repository = local.controller[0], digest = local.controller[1] }
      replicas       = var.controller_replicas
      resources      = var.resources.controller
      cacheSizeLimit = var.resources.storage.controller_cache
      nodeSelector   = local.node_selector
    }, local.launcher_controller, var.fips140 == null ? {} : { fips140 = var.fips140 })
    bootstrapImage = { repository = local.bootstrap[0], digest = local.bootstrap[1] }
    coverage       = { enabled = var.coverage }
    managementCredentialsRef = var.management_credentials_ref == null ? null : {
      name      = var.management_credentials_ref.name
      idKey     = var.management_credentials_ref.id_key
      secretKey = var.management_credentials_ref.secret_key
    }
    trust = { caSecretRef = var.server.tls.system_roots ? null : var.server.tls.ca_secret_ref }
    pools = [for p in var.pools : {
      name      = p.resource_name
      namespace = var.namespace.name
      # The WorkerPool CRD requires a Managed pool's spec.workerPoolName: it
      # defaults to the resource name and settings.workerPoolName replaces it.
      # Every other setting comes first, so it can never replace the fields
      # the hosting contract fixes.
      spec = merge(
        p.mode == "Managed" ? { workerPoolName = p.resource_name } : {},
        p.settings,
        try(p.settings.identity, null) == null ? local.launcher_pool_identity : {},
        p.pool_id == null ? {} : { poolID = p.pool_id },
        p.account == null ? {} : { account = p.account },
        p.space == null ? {} : { space = p.space },
        {
          endpoint       = var.server.endpoint
          mode           = p.mode
          capacity       = p.capacity
          credentialsRef = { name = p.credentials_ref }
          pod = merge(
            {
              resources    = var.resources.runner
              storageSize  = var.resources.storage.run_size
              nodeSelector = local.node_selector
            },
            var.resources.policy_helper == null ? {} : { helperResources = var.resources.policy_helper },
          )
        },
      )
    }]
  }, local.launcher_values))]

  lifecycle {
    precondition {
      condition     = local.managed == (var.management_credentials_ref != null)
      error_message = "management_credentials_ref is required when a pool is Managed and forbidden otherwise."
    }
    precondition {
      condition     = var.cluster_stage.owner == var.ownership.owner && var.cluster_stage.hosting_environment == var.ownership.hosting_environment
      error_message = "The cluster stage belongs to another owner or hosting environment."
    }
  }

  depends_on = [data.http.chart_manifest, data.kubernetes_nodes.pool]
}

# The WorkerPools as the API server holds them, for their UIDs.
data "kubernetes_resource" "pool" {
  for_each    = { for p in var.pools : p.resource_name => p }
  api_version = "workers.infraweave.io/v1alpha1"
  kind        = "WorkerPool"

  metadata {
    name      = each.key
    namespace = var.namespace.name
  }

  depends_on = [helm_release.workers]
}
