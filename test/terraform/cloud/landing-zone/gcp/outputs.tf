# The project_id the objectstore, kek and workers-identity roots take.
output "project_id" {
  value = google_project.lab.project_id
}

output "project_number" {
  value = google_project.lab.number
}

# The project credential-federation/gcp applies into, which
# workers-identity/gcp and reaper-identity/gcp take.
output "federation_project_id" {
  value = google_project.federation.project_id
}

output "federation_project_number" {
  value = google_project.federation.number
}

# The project workers-identity/gcp takes as integration_project_id: the
# servers' cloud.gcp.project.
output "integration_project_id" {
  value = google_project.integration.project_id
}
