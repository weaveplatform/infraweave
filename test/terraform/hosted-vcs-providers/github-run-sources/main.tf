# The private repository a cloud run's scenarios push their source files
# to, which the run's deployment clones through the hosting environment's
# test GitHub App. The App is installed on all the organization's
# repositories, so it reaches this one from the moment it exists.

resource "github_repository" "sources" {
  # The name is the one the run's journal and the reaper's GitHub sweeper
  # derive from the owner.
  # ref: internal/devtools/lab/journal/sources.go SourcesRepository
  name        = "infraweave-lab-${var.ownership.owner}-sources"
  description = "infraweave cloud run sources of ${var.ownership.owner}; expires ${var.ownership.expires_at}"
  visibility  = "private"

  # A main branch exists for the scenarios' orphan branches to sit beside.
  auto_init = true
  # Destroy deletes the repository, so the reaper reads it back as absent.
  archive_on_destroy = false

  has_issues   = false
  has_wiki     = false
  has_projects = false
}
