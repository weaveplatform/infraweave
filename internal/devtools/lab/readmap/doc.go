// Package readmap builds, fetches and publishes the read map, reads.json:
// what each package's tests read from the repository, which the plan
// reads to select the Go tests and, through the features' test binary's
// entry, every parallel job partition.
//
// NewCommand is infraweave-lab maps. Its reads subcommand merges the
// recordings test/repofiles writes under INFRAWEAVE_TEST_READS into the
// read map for --commit, with main's entries for the tested packages the
// run did not record; fetch downloads the read map of a commit or its
// newest first parent that has one; and publish rekeys a landed run's read
// map to the main commit it lands as. maps check, which infraweave-lab
// adds beside them, reports what the published read map lacks.
//
// ref: docs/testing/product-feature-acceptance.md
//
// # Input and output
//
// maps reads reads the recording directory and main's read map under
// --base, maps fetch the artifact through the Repository, and maps
// publish the maps directory; each writes --output, readable by its owner
// alone. The tested packages and the fetched read map come through a
// Repository, which infraweave-lab backs with go list and gh; nothing else
// touches the network.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads, and
// internal/devtools/lab's evidence and plan/maps for owner-only files and
// the read map's format, which the plan reads, and test/repofiles to merge
// the recorded reads.
package readmap
