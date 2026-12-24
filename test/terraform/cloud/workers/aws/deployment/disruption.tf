# EKS Auto Mode evicts the Pods of an underused node to consolidate it, and
# a run whose Pod is evicted fails. It respects a disruption budget, so this
# one asks for more run Pods than ever exist, which allows no eviction. The
# Pods belong to no scalable controller, for which Kubernetes accepts only an
# integer minimum. Deleting a run Pod, as the controller does, stays allowed.
# ref: https://karpenter.sh/docs/concepts/disruption/#pod-level-controls
# ref: https://kubernetes.io/docs/tasks/run-application/configure-pdb/#arbitrary-controllers-and-selectors
resource "kubernetes_pod_disruption_budget_v1" "runs" {
  metadata {
    name      = "run-pods"
    namespace = var.namespace.name
  }

  spec {
    min_available = 100000

    selector {
      match_expressions {
        key      = "workers.infraweave.io/run"
        operator = "Exists"
      }
    }
  }
}
