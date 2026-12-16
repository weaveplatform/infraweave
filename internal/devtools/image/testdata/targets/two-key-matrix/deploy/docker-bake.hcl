target "runner" {
  name = "runner-${kind}-${arch}"
  matrix = {
    kind = ["terraform"]
    arch = ["amd64"]
  }
  context = "deploy/images/runner-${kind}"
}
