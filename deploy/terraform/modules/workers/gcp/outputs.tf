# The hosting contract's common output, which the lab coordinator's
# validate_hosting checks field by field before any scenario.
output "hosting" {
  value = {
    schema              = 1
    kind                = "worker-hosting"
    owner               = var.ownership.owner
    hosting_environment = var.ownership.hosting_environment
    expires_at          = var.ownership.expires_at
    cloud               = var.cloud
    cluster = {
      id                 = var.cluster_stage.id
      name               = var.cluster_stage.name
      cluster_id         = var.cluster.cluster_id
      kubernetes_version = data.google_container_cluster.target.master_version
      managed_profile    = "gke-standard"
      owned              = var.cluster_stage.owned
      network_ids        = [data.google_container_cluster.target.network, data.google_container_cluster.target.subnetwork]
    }
    namespace = {
      name  = var.namespace.name
      uid   = data.kubernetes_namespace_v1.workers.metadata[0].uid
      owned = var.namespace.setup_owned
    }
    installation = {
      release_name  = helm_release.workers.name
      chart_version = helm_release.workers.metadata.version
      chart_sha256  = local.chart_sha256
      # The chart names it <release>-worker-controller, cut to 63 characters.
      controller_service_account = trimsuffix(substr("${var.installation.release_name}-worker-controller", 0, 63), "-")
      # Run Pods use the namespace's default service account with no
      # token mounted, so they hold no Kubernetes API right.
      run_service_account = "default"
      crds_owned          = var.installation.crds == "owned"
    }
    artifacts = {
      module_revision  = var.module_revision
      controller_image = var.artifacts.controller_image
      bootstrap_image  = var.artifacts.bootstrap_image
      runner_images    = var.artifacts.runner_images
    }
    pools = [for p in var.pools : {
      resource_name     = p.resource_name
      resource_uid      = data.kubernetes_resource.pool[p.resource_name].object.metadata.uid
      mode              = p.mode
      requested_pool_id = p.pool_id
      capacity          = p.capacity
      credentials_ref   = p.credentials_ref
    }]
    resources = var.resources
    inventory = local.inventory
  }
}

# What the node pool offers each run at install time, the evidence the
# hosting contract asks for beside the configured budget: every node's
# zone, machine type and allocatable CPU, memory and ephemeral storage.
output "node_capacity" {
  value = [for node in data.kubernetes_nodes.pool.nodes : {
    name         = node.metadata[0].name
    zone         = lookup(node.metadata[0].labels, "topology.kubernetes.io/zone", "")
    machine_type = lookup(node.metadata[0].labels, "node.kubernetes.io/instance-type", "")
    allocatable  = { for key in ["cpu", "memory", "ephemeral-storage", "pods"] : key => lookup(node.status[0].allocatable, key, "") }
  }]
}

# Kubernetes objects are scoped to the cluster's resource ID. Helm never deletes
# CRDs, so owned ones go with the cluster in create mode and otherwise
# need the installation's cleanup owner.
locals {
  inventory = [for e in concat(
    [
      { kind = "helm:release", id = "${var.namespace.name}/${helm_release.workers.name}", lifecycle = "deployment", owned = true },
      { kind = "kubernetes:namespace", id = data.kubernetes_namespace_v1.workers.metadata[0].uid, lifecycle = var.namespace.setup_owned ? "setup" : "external", owned = var.namespace.setup_owned },
    ],
    [for p in var.pools : {
      kind      = "kubernetes:workerpool"
      id        = data.kubernetes_resource.pool[p.resource_name].object.metadata.uid
      lifecycle = "deployment"
      owned     = true
    }],
    [for crd in ["workerpools", "workers"] : {
      kind      = "kubernetes:customresourcedefinition"
      id        = "${crd}.workers.infraweave.io"
      lifecycle = var.installation.crds == "owned" ? "deployment" : "external"
      owned     = var.installation.crds == "owned"
    }],
  ) : merge(e, { scope = var.cluster_stage.id, owner = var.ownership.owner })]
}
