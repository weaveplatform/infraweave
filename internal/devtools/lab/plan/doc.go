// Package plan is infraweave-lab plan: it reads a change and prints the
// one plan that CI and developers run from, the acceptance features,
// runner-local suites and images the change selects and whether the FIPS
// shards run, each with its reasons, or everything with the rule that
// forced it. Go packages are not in the plan: the unit and native runs
// leave them to Go's test cache restored from main, which reruns a
// package whose test binary, opened files or read environment changed.
//
// The change is the diff from the merge-base of HEAD and origin/main, or
// --base, to the working tree, or to --head when it is the checked-out
// commit. Fetched maps older than the base move the diff's start to their
// commit: a commit between them landed without publishing, so its changes
// are selected as the plan's own. The import graph is the union of go list's over linux, darwin
// and windows, so OS-suffixed and build-tagged files count as their
// package, and a changed path belongs to the package of its directory or
// the nearest one above.
//
// A feature is selected when its file changes, when the feature map
// records it covering a changed package, when a step package it uses links
// one, or when the features' test binary links one outside the step
// packages or reads a changed path; a feature the map lacks is selected
// too, unless its scenarios all run in labs, which no pull request
// partition's run records. The features' test binary is the one package whose recorded reads
// the plan consults: a file it read, a path below a directory it walked,
// or, when it listed the root ("."), a path directly at the root that the
// change adds or deletes, both sides of a rename included. Features are
// grouped by the pull request partitions their scenarios run in. A suite
// is selected only when its platform runs on the runner, and then when it
// runs a selected feature, a root it applies changes, or its platform's
// package under internal/devtools/lab is or links a changed package; on
// containers that last selects the features the suite runs, as the
// partitions' jobs run them. A suite on dockerservices or kubecluster,
// whose deployment's servers are not the harness's subprocesses, records
// its whole run as its own entry in the feature map, and is selected
// when that entry covers a changed package or the map has none.
// runner-images
// follows the paths of deploy/images that build an image; server-image
// follows deploy/infraweave-image and the packages cmd/infraweave links.
// FIPS is selected when a changed path belongs to a package whose own code
// or tests import crypto, crypto/..., golang.org/x/crypto or
// golang.org/x/crypto/... directly; a dependency change reaches FIPS
// through go.mod and go.sum, which select everything.
//
// Everything is selected, never as an error exit, when a path on the
// closed list changes (go.mod, go.sum, the Makefile, the workflows, the
// lint and coverage configuration, the suite files and the selector
// itself), the base or head does not resolve, go list fails, a feature
// cannot be read or placed, or the maps are missing, of another schema,
// undecodable or of two commits. Every section then lists all its entries,
// and FIPS is selected.
//
// # Input and output
//
// Plan runs git and go list in the repository, reads the feature files
// under test/acceptance/features, and reads the maps from --maps or
// downloads the selection-maps-<commit> artifact of the merge-base, or of
// the newest of its 50 first-parent ancestors that has one and a
// coverage-baseline-<commit> artifact beside it, through gh.
// The command prints the plan as JSON or text, or with --explain the chain
// of reasons for one entry, fips or a changed path, to standard output.
// Nothing is written to the repository.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads; the
// subpackages graph, maps and repo for go list, the maps and git;
// test/lab/suite for the suites and partitions; the gherkin parser and
// Cucumber tag expressions to place scenarios and match suites' tags.
package plan
