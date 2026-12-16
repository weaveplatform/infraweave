// Package image builds infraweave's images from deploy/docker-bake.hcl,
// which declares the targets server, server-cover, worker and worker-cover,
// and runner-<kind> for each runner image, whose group is runner. Bake
// computes everything a target is but what it cannot read from the
// repository: the revision, each image's recipe and the directories the
// binaries are in, which Bake passes as the bake file's BAKE_* variables.
// It refuses a runner target without the runner images' recipe, which
// internal/devtools/image/runnerimage computes, and builds a target from
// another directory, such as a runner image rendered for another tool
// version, when the settings name one. Targets lists the bake file's
// targets with the Dockerfile and context of each, evaluating the file's
// variable defaults, matrices and inherits without Docker, and fails on a
// block it cannot evaluate rather than list fewer images.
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
// package of the module for the -cover targets and adds, uninstrumented,
// infraweave-coverflush-linux-<arch>, which only the cover stage of each
// Dockerfile copies in.
//
// Chart packages the worker chart, deploy/helm/infraweave-workers, with its
// controller image pinned to a digest by replacing the image block of a copy's
// values.yaml as text, so the repository's values.yaml keeps an empty digest.
//
// Smoke runs a server or worker image as a deployment does and refuses it
// unless it keeps its target's Contract (user, entrypoint, exposed ports),
// reports the version and revision with the certified FIPS 140-3 module,
// and starts: the worker's controller prints its help, and the server
// starts with only --config on a read-only root file system against the
// PostgreSQL the acceptance tests run, reports ready on the admin port,
// serves its OAuth metadata on the API port and exits 0 on SIGTERM.
// Verify checks a pushed image as the registry serves it: exactly
// Platforms, an SPDX SBOM and SLSA provenance recording its recipe and
// revision, and anonymous pulls. Inspect, PlatformDigests, Attestations and
// AnonymousPull are those registry checks one by one. ManifestWorker and
// ManifestServer write worker-artifacts.json and server-image.json, the
// contracts a release publishes, with WriteJSON's sorted, two-space
// indented bytes.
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
// Targets reads deploy/docker-bake.hcl below the root it is given and runs
// nothing.
// Bake runs git rev-parse HEAD, docker buildx bake --print and docker buildx
// bake in the repository root, and, after a load, docker image inspect. It reads the targets' Dockerfiles and the SHA256SUMS of the
// binaries' directories, writes bake's metadata to a temporary file it
// removes, and writes the images.json the settings name. A push reaches
// the registry the tags name through the Docker CLI's credentials.
// Smoke runs docker image inspect, docker run, and for the server docker
// network, exec, port, inspect, stop, logs and rm on containers and a
// network it names infraweave-smoke-<random>, and removes them however it
// ends; it writes the server's configuration to a temporary directory it
// bind-mounts and removes, GETs the server's published loopback ports and
// prints its results to Tools.Stdout and a failed server's log to
// Tools.Stderr. Verify and the registry checks run docker buildx
// imagetools inspect, and docker pull with an empty temporary Docker
// configuration. The manifests read the binaries' SHA256SUMS, the chart
// package and deploy/images/images.lock.json, inspect the image's index
// and write the file the settings name.
// Tools.GitOutput runs git in the repository root for other packages, and
// Tools.Cosign names the cosign other packages sign and verify with.
//
// # Dependencies
//
// internal/devtools/lab/command starts and bounds the commands, and
// internal/devtools/lab/evidence carries their heartbeat lines. Docker with
// the buildx plugin, git and helm are on PATH. test/deps names the
// PostgreSQL image the server's smoke test starts, the acceptance tests'
// pin. The HCL parser, hclsyntax, and go-cty parse and evaluate the bake
// file for Targets. internal/devtools/image/cli is the command tree
// tools/infraweave-image runs.
package image
