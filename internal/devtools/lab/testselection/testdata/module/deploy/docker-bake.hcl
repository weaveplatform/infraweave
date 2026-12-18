variable "BAKE_BINARIES" { default = "dist" }

target "server" {
  context    = BAKE_BINARIES
  dockerfile = "cwd://deploy/infraweave-image/server.Dockerfile"
}

target "worker" {
  context    = BAKE_BINARIES
  dockerfile = "cwd://deploy/infraweave-image/Dockerfile"
}

target "runner" {
  name = "runner-${kind}"
  matrix = {
    kind = ["terraform", "pulumi"]
  }
  context = "deploy/images/runner-${kind}"
}
