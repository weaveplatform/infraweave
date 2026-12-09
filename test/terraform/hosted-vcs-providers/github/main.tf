# vcs-provider-integration's GitHub repositories: two private ones, each
# holding the fixed history. The lab App is installed on all of the
# organization's repositories, so it reaches the second and a run's token
# minted for the first must not.

locals {
  names = {
    lab   = "infraweave-lab-${var.suffix}"
    other = "infraweave-lab-${var.suffix}-other"
  }
}

resource "github_repository" "lab" {
  for_each = local.names

  name        = each.value
  description = "infraweave vcs-provider-integration repository; the run deletes it"
  visibility  = "private"
  # The fixed history is pushed to an empty repository.
  auto_init = false
}

# SEED_USER and SEED_TOKEN come from the environment that runs apply.
resource "terraform_data" "seed" {
  for_each = local.names

  triggers_replace = github_repository.lab[each.key].node_id

  # Runs <lab_executable> seed-repository <URL>: local-exec appends the
  # command to the interpreter's arguments, so no shell is involved.
  provisioner "local-exec" {
    interpreter = [var.lab_executable, "seed-repository"]
    command     = github_repository.lab[each.key].http_clone_url
  }
}
