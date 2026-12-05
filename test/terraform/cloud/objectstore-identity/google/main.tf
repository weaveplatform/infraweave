data "google_project" "lab" {
  project_id = var.project_id
}

locals {
  tester_permissions = {
    writer  = ["storage.objects.get", "storage.objects.create"]
    deleter = ["storage.objects.get", "storage.objects.create", "storage.objects.delete"]
  }
}

resource "google_project_iam_custom_role" "tester" {
  for_each    = local.tester_permissions
  role_id     = "infraweaveFixtureObjectstore${title(each.key)}"
  title       = "InfraWeave fixture object store ${each.key}"
  permissions = each.value
}

resource "google_service_account_iam_member" "self_sign" {
  for_each           = local.tester_permissions
  service_account_id = google_service_account.fixture[each.key].name
  role               = "roles/iam.serviceAccountTokenCreator"
  member             = google_service_account.fixture[each.key].member
}

# Creating a new bucket requires a project grant. Management permissions
# below reach only the buckets named by the run root.
resource "google_project_iam_custom_role" "provisioner" {
  role_id     = "infraweaveObjectstoreFixtureProvisioner"
  title       = "InfraWeave object store fixture creation and readback"
  permissions = ["storage.buckets.create", "cloudasset.assets.searchAllResources", "resourcemanager.projects.get"]
}

resource "google_project_iam_member" "provisioner" {
  project = var.project_id
  role    = google_project_iam_custom_role.provisioner.id
  member  = google_service_account.fixture["provisioner"].member
}

resource "google_project_iam_member" "buckets" {
  project = var.project_id
  role    = "roles/storage.admin"
  member  = google_service_account.fixture["provisioner"].member

  condition {
    title      = "infraweave_objectstore_run_buckets"
    expression = "resource.name.startsWith('projects/_/buckets/iw-obj-')"
  }
}
