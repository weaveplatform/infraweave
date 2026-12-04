# What applying and destroying platform/google takes. Its two runtime
# service accounts are made here and passed to it as service_accounts, so
# the CI account acts as, and changes the IAM of, those two alone; every
# other grant is a project role, since IAM Conditions cannot narrow Cloud
# Run services, Cloud SQL instances, load balancer parts or key rings by
# name. The one project binding it may write is the server's conditioned
# Cloud SQL login.

resource "google_service_account" "platform" {
  account_id   = "infraweave-workers-platform"
  display_name = "infraweave lab platform server"

  depends_on = [google_project_service.apis]
}

resource "google_service_account" "idp" {
  account_id   = "infraweave-workers-idp"
  display_name = "infraweave lab identity provider"

  depends_on = [google_project_service.apis]
}

# serviceAccountUser runs Cloud Run as either; serviceAccountAdmin sets
# the server's Token Creator on itself, for its keyless signed URLs.
locals {
  platform_account_roles = {
    "platform user"  = { account = google_service_account.platform.name, role = "roles/iam.serviceAccountUser" }
    "platform admin" = { account = google_service_account.platform.name, role = "roles/iam.serviceAccountAdmin" }
    "idp user"       = { account = google_service_account.idp.name, role = "roles/iam.serviceAccountUser" }
  }
}

resource "google_service_account_iam_member" "platform" {
  for_each           = local.platform_account_roles
  service_account_id = each.value.account
  role               = each.value.role
  member             = google_service_account.ci.member
}

resource "google_project_iam_member" "platform" {
  for_each = toset([
    "roles/run.admin",
    "roles/cloudsql.admin",
    "roles/cloudkms.admin",
    "roles/storage.admin",
    "roles/secretmanager.admin",
    "roles/artifactregistry.admin",
    "roles/compute.loadBalancerAdmin",
    "roles/servicenetworking.networksAdmin",
    "roles/serviceusage.serviceUsageAdmin",
    "roles/iam.roleAdmin",
  ])
  project = var.project_id
  role    = each.value
  member  = google_service_account.ci.member
}

resource "google_project_iam_member" "grant_platform_login" {
  project = var.project_id
  role    = "roles/resourcemanager.projectIamAdmin"
  member  = google_service_account.ci.member

  condition {
    title      = "platform database login only"
    expression = "api.getAttribute('iam.googleapis.com/modifiedGrantsByRole', []).hasOnly(['roles/cloudsql.instanceUser'])"
  }
}

resource "google_dns_managed_zone_iam_member" "lab_zone" {
  count        = var.lab_dns_managed_zone == null ? 0 : 1
  managed_zone = var.lab_dns_managed_zone
  role         = "roles/dns.admin"
  member       = google_service_account.ci.member
}

# The platform's network outlives every batch. Cloud Run keeps a deleted
# service's Direct VPC egress addresses reserved in its subnet for one to
# two hours, so a subnet made and destroyed per batch fails that batch's
# destroy with resourceInUseByAnotherResource. Each batch's Cloud SQL
# instance takes a private IP from the one peering.
# ref: https://cloud.google.com/run/docs/configuring/vpc-direct-vpc
resource "google_project_service" "platform_network" {
  for_each           = toset(["servicenetworking.googleapis.com"])
  service            = each.value
  disable_on_destroy = false
}

resource "google_compute_network" "platform" {
  name                    = "infraweave-workers-platform"
  auto_create_subnetworks = false

  depends_on = [google_project_service.apis]
}

resource "google_compute_subnetwork" "platform" {
  name                     = "infraweave-workers-platform"
  region                   = var.platform_region
  network                  = google_compute_network.platform.id
  ip_cidr_range            = var.platform_subnet_cidr
  private_ip_google_access = true
}

resource "google_compute_global_address" "platform_services" {
  name          = "infraweave-workers-platform-services"
  network       = google_compute_network.platform.id
  purpose       = "VPC_PEERING"
  address_type  = "INTERNAL"
  prefix_length = 20
}

resource "google_service_networking_connection" "platform" {
  network                 = google_compute_network.platform.id
  service                 = "servicenetworking.googleapis.com"
  reserved_peering_ranges = [google_compute_global_address.platform_services.name]
  deletion_policy         = "REMOVE_PEERING"

  depends_on = [google_project_service.platform_network]
}
