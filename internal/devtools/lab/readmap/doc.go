// Package readmap builds, fetches and publishes the read map, reads.json:
// what each package's tests read from the repository, which the test selection
// reads to select the Go tests and, through the features' test binary's
// entry, every parallel job partition.
//
// NewCommand is infraweave-lab maps. Its reads subcommand merges the
// recordings internal/platform/testkit/repofiles writes under INFRAWEAVE_TEST_READS, one
// directory per recording job's reads- artifact, into the read map for
// --commit, each job kept as a source of its own: for every tested package
// and source, the run's recording, or main's entry for a source that
// recorded nothing, as one whose tests Go's test cache replayed or whose
// job did not run; fetch downloads the read map of the record of a
// commit or its newest first parent that has one; landed finds the
// pull-request run that tested the tree a main commit holds, naming the
// first parent each artifact comes from when that run was not due to
// record it and whether the run packed the Go cache; and publish rekeys
// that run's read map, or the parent's, to the main commit it landed as. wait
// waits, within LandedBound of its start, for the gate run of the pull
// request that landed a main commit to pass and leave the commit's landed
// record, and, when that leaves none, within LandedBound of its start, for
// the publish run of the commit's push, which runs the gate on the pushed
// commit, to publish the commit's record, and prints its outcome as one
// Markdown line. maps check,
// which infraweave-lab adds beside them, reports what the published read
// map lacks.
//
// ref: docs/testing/product-feature-acceptance.md
//
// # Input and output
//
// maps reads reads the recording directory and main's read map under
// --base, and the catalogue's capability profile and
// parallel job partition IDs, which name the recording jobs, through the Repository; maps fetch the artifact and maps landed the run listings through
// the Repository, and maps publish the maps directory. Each but landed
// writes --output, readable by its owner alone; landed appends its outputs
// to it. The tested packages, the fetched read map and the landed run
// come through a Repository, which infraweave-lab backs with go list and
// gh; maps wait also reads the gate's runs and the publish runs through
// gocache's Actions client. Nothing else touches the network.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads;
// internal/devtools/lab's evidence and testselection/maps for owner-only
// files and the read map's format, which the test selection reads, and
// gocache for the Actions client and its poll interval; and
// internal/platform/testkit/repofiles to merge the recorded reads.
package readmap
