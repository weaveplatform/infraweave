variable "OUT" { default = "dist" }
variable "UNSET" {}

group "default" {
  targets = ["app", "app-debug", "plain"]
}

target "_base" {
  platforms = ["linux/amd64"]
}

target "app" {
  inherits   = ["_base"]
  context    = OUT
  dockerfile = "cwd://deploy/app.Dockerfile"
}

target "app-debug" {
  inherits = ["_base", "app"]
  context  = "${OUT}-debug${UNSET}"
}

target "plain" {
  context    = "deploy/plain"
  dockerfile = "build/Dockerfile"
}

target "runner" {
  name     = "runner-${kind}"
  inherits = ["_base"]
  matrix = {
    kind = ["one", "two"]
  }
  context = "deploy/runner-${kind}"
}
