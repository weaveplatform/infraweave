// Package plan is infraweave-lab plan: it reads a change and prints the
// one plan that CI and developers run from, the acceptance features,
// runner-local suites and images the change selects, whether the FIPS
// shards run and which Go jobs run, each with its reasons, or everything
// with the rule that forced it. Which packages the unit and native runs
// test again is not in the plan: Go's test cache restored from main
// reruns a package whose test binary, opened files or read environment
// changed. The plan decides only whether those runs start: a change to no
// package's directory and to nothing a package's tests read starts
// neither.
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
// select features: a file it read, a path below a directory it walked,
// or, when it listed the root ("."), a path directly at the root that the
// change adds or deletes, both sides of a rename included. Features are
// grouped by the pull request partitions their scenarios run in. A suite
// is selected only when its platform runs on the runner, and then when it
// runs a selected feature, a root it applies changes, or its platform's
// package under internal/devtools/lab is or links a changed package; on
// local-testcontainers that last selects the features the suite runs, as the
// partitions' jobs run them. A suite on local-docker-services or local-k3s-cluster,
// whose deployment's servers are not the harness's subprocesses, records
// its whole run as its own entry in the feature map, and is selected
// when that entry covers a changed package or the map has none. A suite
// of target deployed runs the server image, so it is also selected with
// server-image, or when internal/devtools/lab/deployedserver is or links a
// changed package. runner-images follows the paths of deploy/images that
// build an image; server-image follows deploy/infraweave-image,
// deploy/docker-bake.hcl, the image tool's tools/infraweave-image and
// internal/devtools/image, and the packages cmd/infraweave links.
// FIPS is selected when a changed path belongs to a package whose own code
// or tests import crypto, crypto/..., golang.org/x/crypto or
// golang.org/x/crypto/... directly; a dependency change reaches FIPS
// through go.mod and go.sum, which select everything. Each Go job runs
// when an input of it changed: the tests for a path in a package's
// directory or one a package of the tree read, as the read map records;
// the build for a package's source; the lint for a Go file, the depguard
// fixtures, a lab root or the pinned linter version; and the workers for
// their build tooling, the bake file, the image tool, the chart, the base
// image lock or a package cmd/infraweave links.
//
// Everything is selected, never as an error exit, when a path on the
// closed list changes (go.mod, go.sum, the Makefile, the workflows, the
// lint and coverage configuration, the suite files and the selector
// itself), the base or head does not resolve, go list fails, a feature
// cannot be read or placed, or the maps are missing, of another schema,
// undecodable or of two commits. Every section then lists all its entries,
// and FIPS and every Go job are selected.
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
// Measure, the plan measure command, replays the last product commits of
// the checked-out history against the current import graph and one set of
// maps, and prints a markdown table of what the plan selects for each,
// with a pass or fail verdict on the feature coverage map. It reads the
// commits with git and writes nothing but the table.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads; the
// subpackages graph, maps and repo for go list, the maps and git;
// test/lab/capabilityprofile for the capability profiles and partitions;
// the gherkin parser and Cucumber tag expressions to place scenarios and
// match capability profiles' tags.
package plan
