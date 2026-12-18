# The example against mock providers: nothing is read from or written to
# a project, an account, a cluster or a registry. The worker module runs,
# so it validates the launcher identity the example passes it.

mock_provider "google" {
  mock_resource "google_service_account" {
    defaults = {
      email     = "infraweave-worker-launcher@example-project.iam.gserviceaccount.com"
      unique_id = "100000000000000000001"
      name      = "projects/example-project/serviceAccounts/infraweave-worker-launcher@example-project.iam.gserviceaccount.com"
      member    = "serviceAccount:infraweave-worker-launcher@example-project.iam.gserviceaccount.com"
    }
  }
}

mock_provider "aws" {
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::111111111111:role/infraweave-worker-launcher" }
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
  target = module.workers.data.google_container_cluster.target
  values = {
    id               = "projects/example-project/locations/europe-north1/clusters/workers"
    endpoint         = "cluster.example.com"
    master_version   = "1.36.1-gke.1"
    enable_autopilot = false
    node_pool        = [{ name = "workers" }]
    network          = "projects/example-project/global/networks/workers"
    subnetwork       = "projects/example-project/regions/europe-north1/subnetworks/workers"
  }
}

override_data {
  target = module.workers.data.kubernetes_nodes.pool
  values = {
    nodes = [{ metadata = [{ name = "node-1", labels = { "cloud.google.com/gke-nodepool" = "workers" } }], status = [{ allocatable = { "ephemeral-storage" = "100Gi" } }] }]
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
    node_pool          = "workers"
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
  cloud = { provider = "gcp", identifiers = { project_id = "example-project", project_number = "123456789012", location = "europe-north1" } }
  cluster_stage = {
    schema              = 1
    kind                = "worker-cluster"
    owner               = "example"
    hosting_environment = "example"
    provider            = "gcp"
    id                  = "projects/example-project/locations/europe-north1/clusters/workers"
    name                = "workers"
    endpoint            = "https://cluster.example.com"
    ca_certificate      = ""
    owned               = false
    inventory           = []
  }
}

run "renders_the_launcher_identity_into_the_worker_module" {
  command = apply

  variables {
    aws_role = {
      account_id                   = "111111111111"
      worker_integration_role_arns = ["arn:aws:iam::222222222222:role/infraweave-build"]
    }
  }

  assert {
    condition = output.launcher_identity == {
      service_account_annotations = { "iam.gke.io/gcp-service-account" = "infraweave-worker-launcher@example-project.iam.gserviceaccount.com" }
      aws = {
        identity = "gcp"
        role_arn = "arn:aws:iam::111111111111:role/infraweave-worker-launcher"
      }
      pool_identity = {
        provider = "GCP_SERVICE_ACCOUNT"
        issuer   = "https://accounts.google.com"
        subject  = "100000000000000000001"
      }
    }
    error_message = "The worker module's launcher_identity binds the controller to the service account, assumes the AWS role with its ID token, and declares it as the pools' GCP_SERVICE_ACCOUNT."
  }
  assert {
    condition     = output.pool_identity == output.launcher_identity.pool_identity && output.aws_role_arn == "arn:aws:iam::111111111111:role/infraweave-worker-launcher"
    error_message = "The example outputs the pool identity to declare and the AWS role's ARN."
  }
}

run "renders_no_aws_identity_without_an_aws_role" {
  command = apply

  assert {
    condition     = !contains(keys(output.launcher_identity), "aws") && output.aws_role_arn == null
    error_message = "Without aws_role the launchers present no AWS identity and no AWS role is made."
  }
}

run "grants_only_the_worker_integration_roles" {
  command = apply

  variables {
    aws_role = {
      account_id                   = "111111111111"
      worker_integration_role_arns = ["arn:aws:iam::222222222222:role/infraweave-build", "arn:aws:iam::333333333333:role/infraweave-*"]
    }
  }

  assert {
    condition = (
      google_service_account_iam_member.controller.service_account_id == google_service_account.launcher.name
      && google_service_account_iam_member.controller.role == "roles/iam.workloadIdentityUser"
      && google_service_account_iam_member.controller.member == "serviceAccount:example-project.svc.id.goog[iw-workers/workers-worker-controller]"
    )
    error_message = "The controller's Kubernetes service account alone may act as the launchers' service account."
  }
  assert {
    condition = jsondecode(module.aws_role[0].policies.launcher).Statement == [{
      Sid      = "AssumeIntegrationRoles"
      Effect   = "Allow"
      Action   = ["sts:AssumeRole", "sts:TagSession"]
      Resource = ["arn:aws:iam::222222222222:role/infraweave-build", "arn:aws:iam::333333333333:role/infraweave-*"]
    }]
    error_message = "The launchers' AWS role may only assume and tag sessions of the worker integrations' roles."
  }
}
