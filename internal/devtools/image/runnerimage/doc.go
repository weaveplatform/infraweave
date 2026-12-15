// Package runnerimage is the catalogue of infraweave's runner images, the
// images deploy/docker-bake.hcl's runner-<kind> targets build from
// deploy/images: terraform, opentofu, pulumi, ansible and test-support.
//
// ReadInputs reads deploy/images/versions.json, the reviewed pins every
// image is built from, and Matrix lists each image to build with its
// release tag: each kind at its default version, then each approved other
// version. Recipe hashes what builds the images, the files below
// deploy/images and the runner blocks of deploy/docker-bake.hcl, which each
// published image carries as its io.infraweave.recipe label; ValidateRevision
// refuses a changed recipe whose revision, the suffix of every release
// tag, does not advance, since a published tag is immutable. Generate
// renders the pins into each runner Dockerfile, as bake cannot read
// versions.json, and writes internal/platform/runnerimages/images.gen.go,
// the constants that pin each kind's published image from
// deploy/images/images.lock.json. CohortContext is the build context of an
// approved other version: a rendered copy of the kind's directory.
//
// Refresh adds the stable upstream releases of the images' tools that
// deploy/images/upstream.json has not seen to versions.json, each with its
// official checksums or, for ansible-core, its dependency lock, which
// AnsibleLock resolves; VerifyUpstreams checks the default versions
// against the official checksums without changing a file. Upstream reads
// the releases and checksums, retrying throttling and server errors.
//
// Contract holds a runner image the Docker daemon holds to its kind's
// contract by running the scripts of deploy/images/tests inside it, which
// stay shell because they run in the image, and checks the records the
// Ansible callback wrote for each phase with CheckAnsibleRecord.
//
// Record writes the lock of the candidates a publication pushed, and
// LockReusable reports whether the committed lock already records the
// current recipe. VerifyCandidate checks each locked image's attestations
// and anonymous pulls; Promote copies the locked indexes to their
// immutable release tags once every image passes every check, refusing a
// tag RegistryTag finds at another digest; and AcceptPromotion proves
// Promote and its refusals against the real registry with preview tags.
//
// # Input and output
//
// Recipe, ReadInputs, ReadLock and Generate read the files below
// deploy/images of the repository root they are given; Generate writes the
// runner Dockerfiles and images.gen.go unless it only checks them.
// RecipeAt and ValidateRevision run git ls-tree and git show in the
// repository. CohortContext writes a temporary directory its cleanup
// removes. Upstream GETs GitHub's release downloads, HashiCorp's releases,
// PyPI's JSON API and Docker Hub's tag list, and POSTs to GitHub's GraphQL
// API with the token it is given. AnsibleLock runs docker run on the base
// image, which downloads the wheels with the image's own Python and writes
// them as a tar to standard output. Refresh also runs docker buildx
// imagetools inspect, writes versions.json, upstream.json and the Ansible
// locks below deploy/images once every lookup has finished, and prints
// what it did to Tools.Stdout; VerifyUpstreams prints a line per tool.
// Contract runs docker image inspect, docker run with deploy/images
// bind-mounted read-only, and for the Ansible image docker cp and docker rm
// on a container it names infraweave-contract-<random>, copying the records
// to a temporary directory it removes; it prints the scripts' output and
// its results to Tools.Stdout and Tools.Stderr.
// Record runs git rev-parse and docker buildx imagetools inspect, reads
// images.json files and writes the lock. VerifyCandidate, Promote and
// AcceptPromotion run docker buildx imagetools inspect and docker pull with
// an empty configuration; Promote and AcceptPromotion also run docker
// buildx imagetools create, which writes tags to the registry, and
// AcceptPromotion runs cosign sign and cosign verify, writes its proposals
// to a temporary directory it removes and prints its results to
// Tools.Stdout.
//
// # Dependencies
//
// internal/devtools/image's Tools run git, docker and cosign, and
// internal/devtools/lab/command starts docker with standard input.
// go/format formats the generated source, as gofmt does.
// hashicorp/hcl/v2/hclsyntax parses the bake file for its runner blocks.
package runnerimage
