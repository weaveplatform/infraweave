// Package image builds infraweave's images from deploy/docker-bake.hcl,
// which declares the targets server, server-cover, worker and worker-cover,
// and runner-<kind> for each runner image, whose group is runner. Bake
// computes everything a target is but what it cannot read from the
// repository: the revision, each image's recipe and the directories the
// binaries are in, which Bake passes as the bake file's BAKE_* variables.
// It refuses a runner target without the runner images' recipe, which
// internal/devtools/image/runnerimage computes, and builds a target from
// another directory, such as a runner image rendered for another tool
// version, when the settings name one.
//
// Bake refuses loading more than one platform into the daemon, and loading
// and pushing together. It pushes with max-mode provenance and an SBOM,
// which a load into the default image store cannot carry, and records what
// it built in an images.json: after a push, each target's repository
// pinned by its index digest; after a load, the image ID the daemon holds.
// Recipe is an image's recipe, the SHA-256 of its Dockerfile and its
// binaries' SHA256SUMS together, which the io.infraweave.recipe label and
// the provenance verification compare.
//
// PullRequest opens or updates the one automated pull request of a branch
// with the working tree's changes to some paths, committing as the App and
// pushing with a lease, and makes no commit or push when the branch already
// holds those changes, so a repeated update does not restart its CI.
//
// Binaries builds the binaries the images hold: infraweave for each platform,
// static, trimmed, with the certified FIPS module and stamped with the version,
// the commit and the commit's time in UTC, so one commit builds the same bytes
// anywhere, and writes SHA256SUMS beside them. With Cover it instruments every
// package of the module for the -cover targets.
//
// Chart packages the worker chart, deploy/helm/infraweave-workers, with its
// controller image pinned to a digest by replacing the image block of a copy's
// values.yaml as text, so the repository's values.yaml keeps an empty digest.
//
// # Input and output
//
// Binaries runs git rev-parse HEAD, git show and go build in the repository
// root and writes the binaries and SHA256SUMS to the directory the settings
// name. Chart runs helm package on a temporary copy of the chart and writes
// infraweave-workers-<version>.tgz to the directory the settings name.
// PullRequest runs git diff, ls-files, ls-remote, add, fetch, switch,
// commit and push and gh pr list and pr create in the repository root,
// printing what git and gh print.
// Tools.DockerOutput runs docker in the repository root for other packages.
// Bake runs git rev-parse HEAD, docker buildx bake --print and docker buildx
// bake in the repository root, and, after a load, docker image inspect. It reads the targets' Dockerfiles and the SHA256SUMS of the
// binaries' directories, writes bake's metadata to a temporary file it
// removes, and writes the images.json the settings name. A push reaches
// the registry the tags name through the Docker CLI's credentials.
// Tools.GitOutput runs git in the repository root for other packages.
//
// # Dependencies
//
// internal/devtools/lab/command starts and bounds the commands, and
// internal/devtools/lab/evidence carries their heartbeat lines. Docker with
// the buildx plugin, git and helm are on PATH. internal/devtools/image/cli is
// the command tree tools/infraweave-image runs.
package image
