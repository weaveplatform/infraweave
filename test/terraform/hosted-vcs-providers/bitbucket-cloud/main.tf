# vcs-provider-integration's Bitbucket Cloud repositories: two private ones
# in the lab workspace, each holding the fixed history. Bitbucket Cloud mints
# a run no narrower token, so a run borrows the integration's, which
# reaches both.

locals {
  names = {
    lab   = "infraweave-lab-${var.suffix}"
    other = "infraweave-lab-${var.suffix}-other"
  }
}

resource "bitbucket_repository" "lab" {
  for_each = local.names

  owner       = var.workspace
  name        = each.value
  slug        = each.value
  project_key = var.project_key
  is_private  = true
  fork_policy = "no_forks"
}

# The provider reads a repository straight after creating it and drops it
# from the state when that read answers 404, which Bitbucket Cloud can do
# for a repository it has just made: the apply then fails with "Root object was
# present, but now absent" while the workspace holds the repository. The
# apply that retries it imports the repository rather than creating it
# again, which Bitbucket refuses for a slug it holds. An import block for
# a repository already in the state does nothing.
import {
  for_each = var.adopt
  to       = bitbucket_repository.lab[each.key]
  id       = "${var.workspace}/${local.names[each.key]}"
}

# SEED_USER and SEED_TOKEN come from the environment that runs apply.
resource "terraform_data" "seed" {
  for_each = local.names

  triggers_replace = bitbucket_repository.lab[each.key].uuid

  # Runs <lab_executable> seed-repository <URL>: local-exec appends the
  # command to the interpreter's arguments, so no shell is involved.
  provisioner "local-exec" {
    interpreter = [var.lab_executable, "seed-repository"]
    command     = "https://bitbucket.org/${var.workspace}/${bitbucket_repository.lab[each.key].slug}.git"
  }
}
