# The example against mock providers: nothing is read from or written to
# a tenant, an account, a cluster or a registry. The worker module runs,
# so it validates the launcher identity the example passes it.

mock_provider "azurerm" {
  mock_resource "azurerm_user_assigned_identity" {
    defaults = {
      id           = "/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/workers/providers/Microsoft.ManagedIdentity/userAssignedIdentities/infraweave-worker-launcher"
      client_id    = "00000000-0000-0000-0000-0000000000d1"
      principal_id = "00000000-0000-0000-0000-0000000000e1"
      tenant_id    = "00000000-0000-0000-0000-000000000003"
    }
  }
  mock_data "azurerm_kubernetes_cluster" {
    defaults = {
      id                                               = "/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/workers/providers/Microsoft.ContainerService/managedClusters/workers"
      oidc_issuer_enabled                              = true
      oidc_issuer_url                                  = "https://oidc.example.com/00000000-0000-0000-0000-000000000003/"
      current_kubernetes_version                       = "1.36.1"
      azure_active_directory_role_based_access_control = [{ azure_rbac_enabled = true, tenant_id = "00000000-0000-0000-0000-000000000003", admin_group_object_ids = [] }]
      agent_pool_profile                               = []
    }
  }
}

mock_provider "aws" {
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::111111111111:role/infraweave-worker-launcher" }
  }
  mock_resource "aws_iam_openid_connect_provider" {
    defaults = { arn = "arn:aws:iam::111111111111:oidc-provider/login.microsoftonline.com/00000000-0000-0000-0000-000000000003/v2.0" }
  }
  mock_data "aws_iam_openid_connect_provider" {
    defaults = { client_id_list = ["00000000-0000-0000-0000-0000000000d1"] }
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
  cloud = {
    provider = "azure"
    identifiers = {
      tenant_id           = "00000000-0000-0000-0000-000000000003"
      subscription_id     = "00000000-0000-0000-0000-00000000000a"
      location            = "uksouth"
      resource_group_name = "workers"
    }
  }
  cluster_stage = {
    schema              = 1
    kind                = "worker-cluster"
    owner               = "example"
    hosting_environment = "example"
    provider            = "azure"
    id                  = "/subscriptions/00000000-0000-0000-0000-00000000000a/resourceGroups/workers/providers/Microsoft.ContainerService/managedClusters/workers"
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
    entra_audience_client_id = "00000000-0000-0000-0000-0000000000c1"
  }

  assert {
    condition = output.launcher_identity == {
      service_account_annotations = {
        "azure.workload.identity/client-id"                        = "00000000-0000-0000-0000-0000000000d1"
        "azure.workload.identity/service-account-token-expiration" = "28800"
      }
      pod_labels = { "azure.workload.identity/use" = "true" }
      aws = {
        identity = "azure"
        role_arn = "arn:aws:iam::111111111111:role/infraweave-worker-launcher"
        audience = "00000000-0000-0000-0000-0000000000c1"
      }
      pool_identity = {
        provider = "KUBERNETES_SERVICE_ACCOUNT"
        issuer   = "https://oidc.example.com/00000000-0000-0000-0000-000000000003/"
        subject  = "system:serviceaccount:iw-workers:workers-worker-controller"
      }
    }
    error_message = "The worker module's launcher_identity binds the controller to the managed identity, assumes the AWS role with its token for the Entra application, and declares the controller's service account, by the cluster's issuer with its trailing slash, as the pools' KUBERNETES_SERVICE_ACCOUNT."
  }
  assert {
    condition     = output.pool_identity == output.launcher_identity.pool_identity && output.aws_role_arn == "arn:aws:iam::111111111111:role/infraweave-worker-launcher"
    error_message = "The example outputs the pool identity to declare and the AWS role's ARN."
  }
  assert {
    condition = (
      azurerm_federated_identity_credential.controller.issuer == "https://oidc.example.com/00000000-0000-0000-0000-000000000003/"
      && azurerm_federated_identity_credential.controller.subject == "system:serviceaccount:iw-workers:workers-worker-controller"
      && tolist(azurerm_federated_identity_credential.controller.audience) == tolist(["api://AzureADTokenExchange"])
      && azurerm_federated_identity_credential.controller.user_assigned_identity_id == azurerm_user_assigned_identity.launcher.id
    )
    error_message = "The identity trusts the cluster's OIDC issuer for the controller's service account alone."
  }
}

run "trusts_the_tenants_existing_oidc_provider" {
  command = apply

  variables {
    aws_role = {
      account_id                   = "111111111111"
      worker_integration_role_arns = ["arn:aws:iam::222222222222:role/infraweave-build"]
      existing_oidc_provider_arn   = "arn:aws:iam::111111111111:oidc-provider/login.microsoftonline.com/00000000-0000-0000-0000-000000000003/v2.0"
    }
    entra_audience_client_id = "00000000-0000-0000-0000-0000000000c1"
  }

  assert {
    condition     = length(module.aws_role[0].oidc_provider_arns) == 1 && values(module.aws_role[0].oidc_provider_arns)[0] == "arn:aws:iam::111111111111:oidc-provider/login.microsoftonline.com/00000000-0000-0000-0000-000000000003/v2.0"
    error_message = "Given the tenant's existing provider, the launchers' role trusts it."
  }
  assert {
    condition     = output.launcher_client_id == "00000000-0000-0000-0000-0000000000d1"
    error_message = "The example outputs the identity's client ID, which the existing provider's owner lists."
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
    entra_audience_client_id = "00000000-0000-0000-0000-0000000000c1"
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
  assert {
    condition     = length(module.aws_role[0].policies) == 1
    error_message = "The example makes one AWS role, the launchers'."
  }
}

run "refuses_an_aws_role_without_an_entra_audience" {
  command = plan

  variables {
    aws_role = {
      account_id                   = "111111111111"
      worker_integration_role_arns = ["arn:aws:iam::222222222222:role/infraweave-build"]
    }
  }

  expect_failures = [var.entra_audience_client_id]
}
