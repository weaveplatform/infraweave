output "sources" {
  description = "The repository the deployment manifest's sources section names."
  value = {
    provider     = "github"
    organization = var.organization
    name         = github_repository.sources.name
    url          = github_repository.sources.http_clone_url
  }
}

# The repository is outside every cloud, so readback leaves it out and
# teardown reads it back through the GitHub API until it is absent.
output "inventory" {
  value = [{
    kind      = "github:repository"
    id        = "${var.organization}/${github_repository.sources.name}"
    scope     = "global"
    owned     = true
    owner     = var.ownership.owner
    lifecycle = "deployment"
  }]
}
