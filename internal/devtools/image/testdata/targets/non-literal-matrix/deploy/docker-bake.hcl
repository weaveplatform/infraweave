variable "KIND" { default = "terraform" }

target "runner" {
  name = "runner-${kind}"
  matrix = {
    kind = [KIND, "pulumi"]
  }
  context = "deploy/images/runner-${kind}"
}
