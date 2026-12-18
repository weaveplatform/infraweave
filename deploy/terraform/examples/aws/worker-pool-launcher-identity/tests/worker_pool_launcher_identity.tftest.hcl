# The example against mock providers: nothing is read from or written to
# an account, a cluster or a registry. The worker module runs, so it
# validates the launcher identity the example passes it.

mock_provider "aws" {
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::111111111111:role/infraweave-worker-launcher" }
  }
  mock_resource "aws_eks_pod_identity_association" {
    defaults = { role_arn = "arn:aws:iam::111111111111:role/infraweave-worker-launcher" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "111111111111" }
  }
  mock_data "aws_iam_outbound_web_identity_federation" {
    defaults = { issuer_identifier = "https://00000000-0000-0000-0000-000000000000.tokens.sts.global.api.aws" }
  }
}

mock_provider "http" {
  mock_data "http" {
    defaults = {
      status_code      = 200
      response_body    = "{\"token\":\"anonymous\"}"
      response_headers = { "Docker-Content-Digest" = "sha256:0000000000000000000000000000000000000000000000000000000000000000" }
    }
  }
}

mock_provider "kubernetes" {}

mock_provider "helm" {}

override_data {
  target = module.workers.data.aws_eks_cluster.target
  values = {
    arn              = "arn:aws:eks:eu-north-1:111111111111:cluster/workers"
    status           = "ACTIVE"
    version          = "1.36"
    platform_version = "eks.1"
    compute_config   = [{ enabled = true }]
    vpc_config       = [{ vpc_id = "vpc-0", subnet_ids = [] }]
  }
}

override_data {
  target = module.workers.data.kubernetes_resource.pool
  values = { object = { metadata = { uid = "00000000-0000-0000-0000-0000000000f1" } } }
}

variables {
  ownership = {
    owner               = "example"
    hosting_environment = "example"
    expires_at          = "2030-01-01T00:00:00Z"
    labels              = {}
  }
  cluster = {
    mode               = "existing"
    name               = "workers"
    cluster_id         = "workers"
    kubernetes_version = "1.36"
    existing_id        = "existing"
  }
  namespace    = { name = "iw-workers", setup_owned = false }
  installation = { release_name = "workers", crds = "owned" }
  artifacts = {
    revision         = "v0.1.0"
    controller_image = "ghcr.io/example/infraweave-worker@sha256:0000000000000000000000000000000000000000000000000000000000000000"
    bootstrap_image  = "ghcr.io/example/infraweave-worker@sha256:0000000000000000000000000000000000000000000000000000000000000000"
    runner_images    = {}
    chart = {
      source  = "oci://ghcr.io/example/charts/infraweave-workers"
      version = "0.1.0"
      digest  = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
      sha256  = "0000000000000000000000000000000000000000000000000000000000000000"
    }
  }
  module_revision = "0000000000000000000000000000000000000000"
  server          = { endpoint = "https://infraweave.example.com", tls = { system_roots = true } }
  pools = [{
    resource_name   = "build"
    mode            = "Existing"
    pool_id         = "01JEXAMPLE0000000000000000"
    capacity        = 2
    credentials_ref = "build-credentials"
  }]
  resources = {
    controller = { requests = { cpu = "100m" }, limits = { cpu = "1" } }
    runner     = { requests = { cpu = "500m" }, limits = { cpu = "2" } }
    storage    = { run_size = "12Gi", controller_cache = "12Gi" }
  }
  cloud = { provider = "aws", identifiers = { account_id = "111111111111", region = "eu-north-1" } }
  cluster_stage = {
    schema              = 1
    kind                = "worker-cluster"
    owner               = "example"
    hosting_environment = "example"
    provider            = "aws"
    id                  = "arn:aws:eks:eu-north-1:111111111111:cluster/workers"
    name                = "workers"
    endpoint            = "https://cluster.example.com"
    ca_certificate      = ""
    owned               = false
    inventory           = []
  }
  worker_integration_role_arns = ["arn:aws:iam::222222222222:role/infraweave-build"]
}

run "renders_the_launcher_identity_into_the_worker_module" {
  command = apply

  assert {
    condition = output.launcher_identity == {
      aws = { identity = "default" }
      pool_identity = {
        provider = "AWS_IAM_ROLE"
        issuer   = "https://00000000-0000-0000-0000-000000000000.tokens.sts.global.api.aws"
        subject  = "arn:aws:iam::111111111111:role/infraweave-worker-launcher"
      }
    }
    error_message = "The worker module's launcher_identity presents the role's own session to AWS and declares it as the pools' AWS_IAM_ROLE identity."
  }
  assert {
    condition     = output.pool_identity == output.launcher_identity.pool_identity && output.aws_role_arn == "arn:aws:iam::111111111111:role/infraweave-worker-launcher"
    error_message = "The example outputs the pool identity to declare and the role's ARN."
  }
  assert {
    condition = (
      aws_eks_pod_identity_association.controller.cluster_name == "workers"
      && aws_eks_pod_identity_association.controller.namespace == "iw-workers"
      && aws_eks_pod_identity_association.controller.service_account == "workers-worker-controller"
    )
    error_message = "The association binds the role to the controller's service account in the release's namespace."
  }
  assert {
    condition = jsondecode(aws_iam_role.launcher.assume_role_policy).Statement == [{
      Effect    = "Allow"
      Action    = ["sts:AssumeRole", "sts:TagSession"]
      Principal = { Service = "pods.eks.amazonaws.com" }
      Condition = {
        StringEquals = { "aws:SourceAccount" = "111111111111" }
        ArnEquals    = { "aws:SourceArn" = "arn:aws:eks:eu-north-1:111111111111:cluster/workers" }
      }
    }]
    error_message = "The role trusts EKS Pod Identity for this cluster alone."
  }
}

run "grants_only_the_worker_integration_roles" {
  command = apply

  variables {
    worker_integration_role_arns = ["arn:aws:iam::222222222222:role/infraweave-build", "arn:aws:iam::333333333333:role/infraweave-*"]
  }

  assert {
    condition = [for s in jsondecode(aws_iam_role_policy.launcher.policy).Statement : s if s.Action != "sts:GetWebIdentityToken"] == [{
      Sid      = "AssumeWorkerIntegrationRoles"
      Effect   = "Allow"
      Action   = ["sts:AssumeRole", "sts:TagSession"]
      Resource = ["arn:aws:iam::222222222222:role/infraweave-build", "arn:aws:iam::333333333333:role/infraweave-*"]
    }]
    error_message = "Beyond its web identity tokens, the role may only assume and tag sessions of the worker integrations' roles."
  }
  assert {
    condition     = aws_iam_role_policy.launcher.role == aws_iam_role.launcher.name
    error_message = "The policy is the launcher role's own."
  }
}

run "limits_web_identity_tokens_to_the_named_audiences" {
  command = apply

  variables {
    google_provider_audiences = ["https://iam.googleapis.com/projects/123456789012/locations/global/workloadIdentityPools/integrations/providers/build"]
  }

  assert {
    condition = [for s in jsondecode(aws_iam_role_policy.launcher.policy).Statement : s if s.Action == "sts:GetWebIdentityToken"] == [{
      Sid      = "GetWebIdentityTokensForNamedAudiences"
      Effect   = "Allow"
      Action   = "sts:GetWebIdentityToken"
      Resource = "*"
      Condition = {
        "ForAllValues:StringEquals" = {
          "sts:IdentityTokenAudience" = [
            "api://AzureADTokenExchange",
            "https://iam.googleapis.com/projects/123456789012/locations/global/workloadIdentityPools/integrations/providers/build",
          ]
        }
        Null = { "sts:IdentityTokenAudience" = "false" }
      }
    }]
    error_message = "The role may ask for web identity tokens for Entra ID and the named Google providers alone, and must name an audience."
  }
}

run "names_only_entra_id_without_google_providers" {
  command = apply

  assert {
    condition     = [for s in jsondecode(aws_iam_role_policy.launcher.policy).Statement : s.Condition["ForAllValues:StringEquals"]["sts:IdentityTokenAudience"] if s.Action == "sts:GetWebIdentityToken"] == [["api://AzureADTokenExchange"]]
    error_message = "With no Google provider named, the role's web identity tokens are for Entra ID alone."
  }
}

run "refuses_no_worker_integration_role" {
  command = plan

  variables {
    worker_integration_role_arns = []
  }

  expect_failures = [var.worker_integration_role_arns]
}
