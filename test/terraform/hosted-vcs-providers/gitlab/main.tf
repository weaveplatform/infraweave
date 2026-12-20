# vcs-provider-integration's GitLab repositories: a group with two private
# projects, each holding the fixed history, and the integration's token,
# which reaches both projects and may mint a project access token, so a
# run's token minted for the first must not reach the second. A group
# access token would reach both too, but GitLab refuses its bot user a
# project access token.
#
# In the container the job starts, the group is at the top and the token is
# the personal access token of a user the root makes the group's
# Maintainer. On gitlab.com the group is a subgroup of parent_group, named
# as a run repository is, and the token is the parent group's owner's,
# which the run hands in: making a user and minting another user's token
# are administrator calls gitlab.com refuses.

locals {
  names = {
    lab   = "infraweave-lab-${var.suffix}"
    other = "infraweave-lab-${var.suffix}-other"
  }
  nested = var.parent_group != null
}

data "gitlab_group" "parent" {
  count = var.parent_group == null ? 0 : 1

  full_path = var.parent_group
}

resource "gitlab_group" "lab" {
  # A subgroup's name is unique among its siblings, as its path is.
  name             = local.nested ? local.names.lab : "infraweave lab"
  path             = local.nested ? local.names.lab : var.group
  parent_id        = local.nested ? data.gitlab_group.parent[0].group_id : null
  visibility_level = "private"
  # Destroying the group only marks it for deletion and renames it, as
  # GitLab refuses to remove it at once: in the container it goes with the
  # container, and on gitlab.com its renamed path no longer answers the
  # readback, and GitLab removes it when its retention ends.
}

resource "gitlab_project" "lab" {
  for_each = local.names

  name                   = each.value
  path                   = each.value
  namespace_id           = gitlab_group.lab.id
  visibility_level       = "private"
  initialize_with_readme = false
  # A group that delays deletion would otherwise keep the project.
  permanently_delete_on_destroy = true
}

resource "time_offset" "token" {
  count = var.parent_group == null ? 1 : 0

  offset_days = 2
}

resource "gitlab_user" "integration" {
  count = var.parent_group == null ? 1 : 0

  name                  = "infraweave lab"
  username              = "infraweave-lab"
  email                 = "lab@infraweave.invalid"
  force_random_password = true
  skip_confirmation     = true
}

resource "gitlab_group_membership" "integration" {
  count = var.parent_group == null ? 1 : 0

  group_id     = gitlab_group.lab.id
  user_id      = gitlab_user.integration[0].id
  access_level = "maintainer"
}

resource "gitlab_personal_access_token" "integration" {
  count = var.parent_group == null ? 1 : 0

  user_id    = gitlab_user.integration[0].id
  name       = "infraweave-lab-${var.suffix}"
  scopes     = ["api"]
  expires_at = formatdate("YYYY-MM-DD", time_offset.token[0].rfc3339)
}

# SEED_USER and SEED_TOKEN come from the environment that runs apply.
resource "terraform_data" "seed" {
  for_each = local.names

  triggers_replace = gitlab_project.lab[each.key].id

  # Runs <lab_executable> seed-repository <URL>: local-exec appends the
  # command to the interpreter's arguments, so no shell is involved.
  provisioner "local-exec" {
    interpreter = [var.lab_executable, "seed-repository"]
    command     = gitlab_project.lab[each.key].http_url_to_repo
  }
}
