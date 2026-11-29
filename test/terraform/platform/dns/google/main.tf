resource "google_project_service" "dns" {
  service            = "dns.googleapis.com"
  disable_on_destroy = false
}

resource "google_dns_managed_zone" "lab" {
  name        = "infraweave-lab"
  dns_name    = "${var.domain}."
  description = "infraweave cloud lab; platforms create and remove their own records"

  depends_on = [google_project_service.dns]
}
