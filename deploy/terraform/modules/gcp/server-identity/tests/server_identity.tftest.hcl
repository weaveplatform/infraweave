# The module against a mock Google provider: nothing is read from or
# written to a project.

mock_provider "google" {
  mock_resource "google_service_account" {
    defaults = {
      unique_id = "100000000000000000001"
      name      = "projects/hosting/serviceAccounts/infraweave-mode@hosting.iam.gserviceaccount.com"
    }
  }
  mock_data "google_service_account" {
    defaults = {
      unique_id = "100000000000000000009"
      email     = "existing@hosting.iam.gserviceaccount.com"
      member    = "serviceAccount:existing@hosting.iam.gserviceaccount.com"
      name      = "projects/hosting/serviceAccounts/existing@hosting.iam.gserviceaccount.com"
    }
  }
}

variables {
  project     = "hosting"
  name_prefix = "infraweave-"
}

run "creates_one_identity_per_process_mode" {
  command = apply

  assert {
    condition     = toset(keys(google_service_account.this)) == toset(["serve", "scheduler"])
    error_message = "The module creates a service account for each default process mode and no other."
  }
  assert {
    condition     = google_service_account.this["scheduler"].account_id == "infraweave-scheduler" && google_service_account.this["scheduler"].project == "hosting"
    error_message = "Each account's ID is name_prefix followed by its process mode, in the hosting project."
  }
}

run "takes_existing_identities_and_creates_none" {
  command = apply

  variables {
    service_accounts = {
      serve     = "existing-serve@hosting.iam.gserviceaccount.com"
      scheduler = "existing-scheduler@hosting.iam.gserviceaccount.com"
    }
  }

  assert {
    condition     = length(google_service_account.this) == 0
    error_message = "Given service accounts, the module creates none."
  }
  assert {
    condition     = data.google_service_account.taken["serve"].account_id == "existing-serve@hosting.iam.gserviceaccount.com"
    error_message = "A given account is read by its email."
  }
  assert {
    condition     = output.identities.serve.unique_id == "100000000000000000009"
    error_message = "The output names the given account."
  }
}

run "grants_only_the_integration_grants" {
  command = apply

  variables {
    kubernetes_service_accounts = { serve = "infraweave/infraweave-serve" }
  }

  assert {
    condition     = keys(google_service_account_iam_member.workload_identity) == ["serve"]
    error_message = "Each Kubernetes service account is one binding, and nothing else is granted."
  }
  assert {
    condition = (
      google_service_account_iam_member.workload_identity["serve"].service_account_id == google_service_account.this["serve"].name
      && google_service_account_iam_member.workload_identity["serve"].role == "roles/iam.workloadIdentityUser"
      && google_service_account_iam_member.workload_identity["serve"].member == "serviceAccount:hosting.svc.id.goog[infraweave/infraweave-serve]"
    )
    error_message = "The binding lets exactly its Kubernetes service account act as its process mode's account, on that account alone."
  }
}

run "refuses_an_account_id_google_refuses" {
  command = plan

  variables {
    name_prefix   = "x"
    process_modes = ["a"]
  }

  expect_failures = [google_service_account.this]
}

run "outputs_issuer_and_subject" {
  command = apply

  assert {
    condition     = alltrue([for id in output.identities : id.issuer == "https://accounts.google.com"])
    error_message = "The issuer is Google's."
  }
  assert {
    condition     = alltrue([for id in output.identities : id.subject == "100000000000000000001" && id.subject == id.unique_id])
    error_message = "The subject is the account's unique ID, never its email."
  }
}
