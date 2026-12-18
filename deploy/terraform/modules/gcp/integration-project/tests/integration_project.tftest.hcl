# The module against a mock Google provider: nothing is read from or
# written to a project.

mock_provider "google" {
  mock_resource "google_service_account" {
    defaults = {
      email  = "infraweave-installation@identity-project.iam.gserviceaccount.com"
      member = "serviceAccount:infraweave-installation@identity-project.iam.gserviceaccount.com"
      name   = "projects/identity-project/serviceAccounts/infraweave-installation@identity-project.iam.gserviceaccount.com"
    }
  }
  mock_resource "google_iam_workload_identity_pool" {
    defaults = {
      name = "projects/123456789012/locations/global/workloadIdentityPools/infraweave-servers"
    }
  }
  mock_resource "google_iam_workload_identity_pool_provider" {
    defaults = {
      name = "projects/123456789012/locations/global/workloadIdentityPools/infraweave-servers/providers/server"
    }
  }
}

variables {
  project        = { create = { project_id = "integration-project", folder_id = "folders/123" } }
  server_members = ["serviceAccount:infraweave-serve@hosting-project.iam.gserviceaccount.com"]
}

run "grants_the_two_roles_in_the_integration_project_only" {
  command = apply

  variables {
    federated_servers = {
      identity_project = "identity-project"
      account_id       = "infraweave-installation"
      servers          = {}
    }
  }

  assert {
    condition     = google_project.integration[0].project_id == "integration-project" && google_project.integration[0].folder_id == "folders/123"
    error_message = "The module creates the integration project in the folder it names."
  }
  assert {
    condition     = alltrue([for g in google_project_iam_member.server : g.project == "integration-project" && length(g.condition) == 0])
    error_message = "Every grant is in the integration project, with no condition."
  }
  assert {
    condition = toset([for g in google_project_iam_member.server : "${g.member} ${g.role}"]) == toset([
      "serviceAccount:infraweave-serve@hosting-project.iam.gserviceaccount.com roles/iam.serviceAccountAdmin",
      "serviceAccount:infraweave-serve@hosting-project.iam.gserviceaccount.com roles/iam.serviceAccountTokenCreator",
      "serviceAccount:infraweave-installation@identity-project.iam.gserviceaccount.com roles/iam.serviceAccountAdmin",
      "serviceAccount:infraweave-installation@identity-project.iam.gserviceaccount.com roles/iam.serviceAccountTokenCreator",
    ])
    error_message = "Each server member and the installation service account hold exactly Service Account Admin and Token Creator."
  }
  assert {
    condition     = toset([for s in google_project_service.integration : "${s.project} ${s.service}"]) == toset(["integration-project iam.googleapis.com", "integration-project iamcredentials.googleapis.com"])
    error_message = "The integration project serves IAM and IAM Credentials."
  }
  assert {
    condition     = output.project == "integration-project"
    error_message = "The module outputs cloud.gcp.project."
  }
}

run "creates_the_federated_account_outside_the_integration_project" {
  command = apply

  variables {
    federated_servers = {
      identity_project = "identity-project"
      account_id       = "infraweave-installation"
      servers = {
        "aws-server" = {
          provider = "aws"
          issuer   = "https://00000000-0000-0000-0000-000000000000.tokens.sts.global.api.aws"
          subject  = "arn:aws:iam::111111111111:role/infraweave-serve"
        }
      }
    }
  }

  assert {
    condition     = google_service_account.installation[0].project == "identity-project" && google_service_account.installation[0].account_id == "infraweave-installation"
    error_message = "The installation service account lives in the identity project."
  }
  assert {
    condition     = google_iam_workload_identity_pool.servers[0].project == "identity-project" && google_iam_workload_identity_pool.servers[0].workload_identity_pool_id == "infraweave-servers"
    error_message = "The workload identity pool lives in the identity project."
  }
  assert {
    condition     = alltrue([for p in google_iam_workload_identity_pool_provider.servers : p.project == "identity-project"])
    error_message = "The pool's providers live in the identity project."
  }
  assert {
    condition = output.federated_servers == {
      "aws-server" = {
        workload_identity_provider = "projects/123456789012/locations/global/workloadIdentityPools/infraweave-servers/providers/server"
        service_account            = "infraweave-installation@identity-project.iam.gserviceaccount.com"
      }
    }
    error_message = "The module outputs each federated server's cloud.gcp.workload_identity_provider and service_account."
  }
  assert {
    condition     = output.installation_service_account == "infraweave-installation@identity-project.iam.gserviceaccount.com"
    error_message = "The module outputs the installation service account the federated servers impersonate."
  }
}

run "refuses_an_identity_project_that_is_the_integration_project" {
  command = plan

  variables {
    federated_servers = {
      identity_project = "integration-project"
      account_id       = "infraweave-installation"
      servers          = {}
    }
  }

  expect_failures = [google_service_account.installation]
}

run "pins_each_provider_to_its_subject" {
  command = apply

  variables {
    federated_servers = {
      identity_project = "identity-project"
      account_id       = "infraweave-installation"
      servers = {
        "aws-server" = {
          provider = "aws"
          issuer   = "https://00000000-0000-0000-0000-000000000000.tokens.sts.global.api.aws"
          subject  = "arn:aws:iam::111111111111:role/infraweave-serve"
        }
        "azure-server" = {
          provider = "azure"
          issuer   = "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
          subject  = "00000000-0000-0000-0000-0000000000b1"
          audience = "00000000-0000-0000-0000-0000000000c1"
        }
      }
    }
  }

  assert {
    condition = (
      google_iam_workload_identity_pool_provider.servers["aws-server"].attribute_condition == "assertion.sub == 'arn:aws:iam::111111111111:role/infraweave-serve'"
      && google_iam_workload_identity_pool_provider.servers["aws-server"].oidc[0].issuer_uri == "https://00000000-0000-0000-0000-000000000000.tokens.sts.global.api.aws"
      && length(google_iam_workload_identity_pool_provider.servers["aws-server"].oidc[0].allowed_audiences) == 0
    )
    error_message = "The aws server's provider admits exactly its role's tokens, for the provider's own name."
  }
  assert {
    condition = (
      google_iam_workload_identity_pool_provider.servers["azure-server"].attribute_condition == "assertion.sub == '00000000-0000-0000-0000-0000000000b1'"
      && google_iam_workload_identity_pool_provider.servers["azure-server"].oidc[0].issuer_uri == "https://login.microsoftonline.com/00000000-0000-0000-0000-00000000000a/v2.0"
      && tolist(google_iam_workload_identity_pool_provider.servers["azure-server"].oidc[0].allowed_audiences) == tolist(["00000000-0000-0000-0000-0000000000c1"])
    )
    error_message = "The azure server's provider admits exactly its managed identity's tokens for the Entra application."
  }
  assert {
    condition = toset([for b in google_service_account_iam_member.servers : "${b.service_account_id} ${b.role} ${b.member}"]) == toset([
      "projects/identity-project/serviceAccounts/infraweave-installation@identity-project.iam.gserviceaccount.com roles/iam.workloadIdentityUser principal://iam.googleapis.com/projects/123456789012/locations/global/workloadIdentityPools/infraweave-servers/subject/arn:aws:iam::111111111111:role/infraweave-serve",
      "projects/identity-project/serviceAccounts/infraweave-installation@identity-project.iam.gserviceaccount.com roles/iam.workloadIdentityUser principal://iam.googleapis.com/projects/123456789012/locations/global/workloadIdentityPools/infraweave-servers/subject/00000000-0000-0000-0000-0000000000b1",
    ])
    error_message = "Each server's subject alone may act as the installation service account."
  }
}

run "refuses_an_unknown_provider" {
  command = plan

  variables {
    federated_servers = {
      identity_project = "identity-project"
      account_id       = "infraweave-installation"
      servers = {
        "gcp-server" = { provider = "gcp", issuer = "https://accounts.google.com", subject = "1" }
      }
    }
  }

  expect_failures = [var.federated_servers]
}

run "takes_an_existing_project" {
  command = apply

  variables {
    project = { existing = "existing-project" }
  }

  assert {
    condition     = length(google_project.integration) == 0
    error_message = "Given an existing project, the module creates none."
  }
  assert {
    condition     = alltrue([for g in google_project_iam_member.server : g.project == "existing-project"]) && length(google_project_iam_member.server) == 2
    error_message = "The server members' two roles are granted in the existing project."
  }
  assert {
    condition     = alltrue([for s in google_project_service.integration : s.project == "existing-project"])
    error_message = "The existing project serves IAM and IAM Credentials."
  }
  assert {
    condition     = output.project == "existing-project" && output.federated_servers == {}
    error_message = "The module outputs the existing project, and no federated server."
  }
  assert {
    condition     = output.installation_service_account == null
    error_message = "Without federated_servers the module creates and outputs no installation service account."
  }
}

run "refuses_a_project_both_created_and_taken" {
  command = plan

  variables {
    project = { create = { project_id = "integration-project", org_id = "123" }, existing = "existing-project" }
  }

  expect_failures = [var.project]
}
