// Package runnerimage is the catalogue of infraweave's runner images, the
// images deploy/docker-bake.hcl's runner-<kind> targets build from
// deploy/images: terraform, opentofu, pulumi, ansible and test-support.
//
// ReadInputs reads deploy/images/versions.json, the reviewed pins every
// image is built from, and Matrix lists each image to build with its
// release tag: each kind at its default version, then each approved other
// version. Recipe hashes what builds the images, which each published
// image carries as its io.infraweave.recipe label; ValidateRevision
// refuses a changed recipe whose revision, the suffix of every release
// tag, does not advance, since a published tag is immutable. Generate
// renders the pins into each runner Dockerfile, as bake cannot read
// versions.json, and writes internal/platform/runnerimages/images.gen.go,
// the constants that pin each kind's published image from
// deploy/images/images.lock.json. CohortContext is the build context of an
// approved other version: a rendered copy of the kind's directory.
//
// # Input and output
//
// Recipe, ReadInputs, ReadLock and Generate read the files below
// deploy/images of the repository root they are given; Generate writes the
// runner Dockerfiles and images.gen.go unless it only checks them.
// RecipeAt and ValidateRevision run git ls-tree and git show in the
// repository. CohortContext writes a temporary directory its cleanup
// removes.
//
// # Dependencies
//
// internal/devtools/image's Tools run git. go/format formats the
// generated source, as gofmt does.
package runnerimage
