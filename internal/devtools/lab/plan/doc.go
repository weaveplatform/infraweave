// Package plan is infraweave-lab plan: it reads a change and prints the
// one plan that CI and developers run from, the unit and acc packages,
// acceptance features, runner-local suites and images the change
// selects, each with its reasons, or everything with the rule that forced
// it.
//
// The change is the diff from the merge-base of HEAD and origin/main, or
// --base, to the working tree, or to --head when it is the checked-out
// commit. A package is selected when a changed file is in it, when its
// test binary, in-package and external tests included, links a changed
// package, or when the read map records its tests reading a changed path.
// A recorded listing of the root, ".", matches a path directly at the root
// that the change adds or deletes, both sides of a rename included, and no
// edit of an existing file nor any path below a subdirectory.
// A _test.go file, testdata or any other file under a package's directory
// that the package does not compile or embed selects that package alone.
// The import graph is the union of go list's over linux, darwin and
// windows, so OS-suffixed and build-tagged files count as their package.
// Unit lists the selected packages with TestUnit tests, acc those with a
// TestAcc test other than TestAccFeatures.
//
// A feature is selected when its file changes, when the feature map
// records it covering a changed package, when a step package it uses links
// one, or when the features' test binary does outside the step packages; a
// feature the map lacks is selected too. Features are grouped by the pull
// request partitions their scenarios run in. A suite is selected only when
// its platform runs on the runner, and then when it runs a selected
// feature or a root it applies changes. runner-images follows the paths
// of deploy/images that build an image; server-image follows
// deploy/infraweave-image and the packages cmd/infraweave links.
//
// Everything is selected, never as an error exit, when a path on the
// closed list changes (go.mod, go.sum, the Makefile, the workflows, the
// lint and coverage configuration, the suite files and the selector
// itself), the base or head does not resolve, go list fails, a feature
// cannot be read or placed, or the maps are missing, of another schema,
// undecodable or of two commits. Every section then lists all its entries.
//
// # Input and output
//
// Plan runs git and go list in the repository, reads the feature files
// under test/acceptance/features, and reads the maps from --maps or
// downloads the selection-maps-<commit> artifact of the merge-base, or of
// the newest of its 50 first-parent ancestors that has one, through gh.
// The command prints the plan as JSON or text, or with --explain the chain
// of reasons for one entry or changed path, to standard output. Nothing is
// written to the repository.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads; the
// subpackages graph, maps and repo for go list, the maps and git;
// test/lab/suite for the suites and partitions; the gherkin parser and
// Cucumber tag expressions to place scenarios and match suites' tags.
package plan
