# The launchers run as the launcher role the aws inputs name: a Pod
# Identity association binds the controller's service account to it, and
# every pool declares it as an AWS_IAM_ROLE identity, the subject of the
# web identity tokens the account's outbound identity federation issues
# to the role's own session. EKS deletes the association with its
# cluster.
#
# The pod identity webhook configures a Pod only if the association exists
# when the Pod is created, so the chart values name the role through the
# association, which Terraform therefore creates first.

locals {
  controller_service_account = trimsuffix(substr("${var.installation.release_name}-worker-controller", 0, 63), "-")

  launcher_identity = var.launcher == null ? null : {
    aws = { identity = "default" }
    pool_identity = {
      provider = "AWS_IAM_ROLE"
      issuer   = var.launcher.web_identity_issuer
      subject  = aws_eks_pod_identity_association.launcher[0].role_arn
    }
  }
}

resource "aws_eks_pod_identity_association" "launcher" {
  count           = var.launcher == null ? 0 : 1
  cluster_name    = var.cluster_stage.name
  namespace       = var.namespace.name
  service_account = local.controller_service_account
  role_arn        = var.launcher.role_arn
}
