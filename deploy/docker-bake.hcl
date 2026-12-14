# Every infraweave image, built from the repository root:
#
#   docker buildx bake -f deploy/docker-bake.hcl --print
#
# infraweave-image bake sets the BAKE_* variables bake cannot compute: the
# revision, the recipes and the directories infraweave-image binaries wrote.
# ref: decision 0020

variable "BAKE_REGISTRY" { default = "ghcr.io/weaveplatform" }
variable "BAKE_VERSION" { default = "0.0.0-dev" }
variable "BAKE_TAG" { default = "0.0.0-dev" }
variable "BAKE_REVISION" { default = "" }
# The directories holding infraweave-linux-<arch> and SHA256SUMS: the
# release build's and the -cover build's.
variable "BAKE_BINARIES" { default = "dist" }
variable "BAKE_COVER_BINARIES" { default = "dist-cover" }
variable "BAKE_RECIPE_SERVER" { default = "" }
variable "BAKE_RECIPE_SERVER_COVER" { default = "" }
variable "BAKE_RECIPE_WORKER" { default = "" }
variable "BAKE_RECIPE_WORKER_COVER" { default = "" }

group "default" {
  targets = ["server", "worker"]
}

group "cover" {
  targets = ["server-cover", "worker-cover"]
}

target "_infraweave" {
  platforms = ["linux/amd64", "linux/arm64"]
  labels = {
    "org.opencontainers.image.source"   = "https://github.com/weaveplatform/infraweave"
    "org.opencontainers.image.licenses" = "MIT"
    "org.opencontainers.image.version"  = BAKE_VERSION
    "org.opencontainers.image.revision" = BAKE_REVISION
  }
}

target "server" {
  inherits   = ["_infraweave"]
  context    = BAKE_BINARIES
  dockerfile = "cwd://deploy/infraweave-image/server.Dockerfile"
  target     = "release"
  tags       = ["${BAKE_REGISTRY}/infraweave:${BAKE_TAG}"]
  labels = {
    "org.opencontainers.image.title" = "infraweave"
    "io.infraweave.recipe"           = BAKE_RECIPE_SERVER
  }
}

# The server built with -cover: the cover stage sets GOCOVERDIR, where the
# binary writes its counters as it exits.
target "server-cover" {
  inherits = ["server"]
  context  = BAKE_COVER_BINARIES
  target   = "cover"
  tags     = ["${BAKE_REGISTRY}/infraweave:${BAKE_TAG}-cover"]
  labels = {
    "io.infraweave.recipe" = BAKE_RECIPE_SERVER_COVER
  }
}

target "worker" {
  inherits   = ["_infraweave"]
  context    = BAKE_BINARIES
  dockerfile = "cwd://deploy/infraweave-image/Dockerfile"
  target     = "release"
  tags       = ["${BAKE_REGISTRY}/infraweave-worker:${BAKE_TAG}"]
  labels = {
    "org.opencontainers.image.title" = "infraweave-worker"
    "io.infraweave.recipe"           = BAKE_RECIPE_WORKER
  }
}

target "worker-cover" {
  inherits = ["worker"]
  context  = BAKE_COVER_BINARIES
  target   = "cover"
  tags     = ["${BAKE_REGISTRY}/infraweave-worker:${BAKE_TAG}-cover"]
  labels = {
    "io.infraweave.recipe" = BAKE_RECIPE_WORKER_COVER
  }
}

# The runner images. Their pins are in each Dockerfile, which
# infraweave-image runner generate renders from deploy/images/versions.json:
# bake cannot read a file. The targets therefore take no args.
variable "BAKE_RECIPE_RUNNER" { default = "" }

target "_runner" {
  platforms = ["linux/amd64", "linux/arm64"]
  labels = {
    "io.infraweave.recipe"              = BAKE_RECIPE_RUNNER
    "org.opencontainers.image.revision" = BAKE_REVISION
  }
}

target "runner" {
  name     = "runner-${kind}"
  inherits = ["_runner"]
  matrix = {
    kind = ["terraform", "opentofu", "pulumi", "ansible", "test-support"]
  }
  context = "deploy/images/runner-${kind}"
  tags    = ["${BAKE_REGISTRY}/infraweave-runner-${kind}:${BAKE_TAG}"]
}
