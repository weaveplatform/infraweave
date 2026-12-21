// Package testselection is infraweave-lab select-tests: it reads a change and prints the
// one test selection that CI and developers run from, the pull-request
// parallel job partitions of the product gherkin feature scenarios, the runner-local
// capability profiles and images the change selects, whether the FIPS
// shards run, which Go jobs run and whether the workflow lint runs, each
// with its reasons, or everything with the rule that forced it. The Go
// tests take a mode: all, every package on linux, darwin and windows, for
// a path in a package's directory or a run-everything rule; packages, the
// packages whose recorded reads match a changed path, on linux alone, when
// no path lies in a package's directory, since no Go code changed and
// every other package would replay; none otherwise. The mode, the
// packages, the systems and whether go-acceptance-packages runs, which it
// does in mode all or when a listed package has TestAcc tests, are the
// test selection's; which of those packages run again is Go's test cache's. A change
// to no package's directory and to nothing a package's tests read starts
// neither run.
//
// The test selection also labels the change's class by its paths, release-only for
// release-please's files alone and documentation-only for those, paths
// under docs and Markdown files at the root, marks release-please's pull
// request by its head branch, and says what the run is due to record:
// coverage when the Go tests' mode is all or a parallel job partition or
// capability profile is selected, reads when the Go tests run at all or
// one of those is. Neither label selects anything; a run due to record
// nothing skips the coverage and maps jobs, and the commit it lands as
// keeps its first parent's record.
//
// The change is the diff from the merge-base of HEAD and origin/main, or
// --base, to the working tree, or to --head when it is the checked-out
// commit. The read map is that of the base's record: the maps and
// coverage baseline a run on main published for it, or, on the base and
// its two first parents while the publish workflow has not finished,
// those of the landed pull request's run whose test selection artifact names a merge
// commit with its tree, with its first parent's for an artifact the run
// was not due to record.
// The maps and the baseline describe the tree they were recorded on, so
// when the nearest record is an older first parent, no run tested the
// base's tree, as for a pull request merged behind main or with a red run,
// or a direct push: the diff then starts at that parent, its changes since
// are selected as the test selection's own, and the test selection names the base as
// unrecorded. The import graph is the union of
// go list's over linux, darwin and windows, so OS-suffixed and build-tagged
// files count as their package, and a changed path belongs to the package
// of its directory or the nearest one above.
//
// A pull-request parallel job partition is selected, and then runs whole,
// when a changed feature file places one of its gherkin feature scenarios
// there by its tags, and every one is selected when a change reaches what
// every gherkin feature scenario runs: a file of the features' test
// binary's directory other than a feature file, a package that binary
// links with its tests, step packages included, a package a main package
// under cmd links, since the features run those binaries as subprocesses
// without linking them, or a path the read map records the features' test
// binary reading: a file it read, a path below a directory it walked, or,
// when it listed the root ("."), a path directly at the root that the
// change adds or deletes, both sides of a rename included. The features'
// test binary is the one package whose recorded reads select anything
// beyond the Go tests. A change to the local testcontainers
// infrastructure's package, or a package it links, selects every
// parallel job partition too, since the capability profile placed in them runs on
// it.
//
// A capability profile is selected only when its provisioned test
// infrastructure runs on the runner, and then, when it runs
// gherkin feature scenarios, for every change that selects every parallel job partition,
// for a changed feature file one of whose gherkin feature scenarios it
// runs, and, when it is placed in the parallel job partitions, for each
// selected one. Any capability profile is also selected when a root it
// applies changes or its infrastructure's package under
// internal/devtools/lab is or links a changed package, and when its
// capability profile file, its hosting environment's settings file,
// environment.yaml, or, for one that runs gherkin feature scenarios, the
// placement file changes. Those files lie in test/lab/hosting-environments,
// whose package embeds them; a change to one selects by what it defines,
// never as a source of the packages that link the catalogue. The placement
// file, and the capability profile file and settings file of the
// capability profile placed in the parallel job partitions, select every
// parallel job partition. A capability
// profile of target deployed runs the server image, so it is also selected
// with the server image, or when internal/devtools/lab/deployedserver is
// or links a changed package.
//
// The images are the bake file's targets that a gate job builds on its
// own, each named by its target: server, worker and runner-<kind> for
// each runner image; the -cover targets have none. internal/devtools/image
// lists the targets from deploy/docker-bake.hcl without Docker, and a
// table here gives each its gate job and its inputs: the server's
// Dockerfile; the worker's Dockerfile, deploy/helm and the runner image
// lock; both the sources of cmd/infraweave, which they copy, and of every
// package it links; a runner image's build context, deploy/images/contract.sh,
// deploy/images/tests and versions.json when a key other than its revision
// differs from the base's, or the base lacks it or it does not decode.
// Every image also follows the bake file and the sources of
// tools/infraweave-image and the packages it links. A selected runner image
// puts each of its candidates of versions.json, at its default version and
// its approved other versions, in the test selection's runner image matrix, which
// the gate's runner image job builds.
//
// FIPS is selected when a changed path belongs to a package whose own code
// or tests import crypto, crypto/..., golang.org/x/crypto or
// golang.org/x/crypto/... directly; a dependency change reaches FIPS
// through go.mod and go.sum, which select everything. Each Go job runs
// when an input of it changed: the tests, in the mode above, for a path in
// a package's directory or one a package of the tree read, as the read map
// records;
// the build for a package's source; the lint for a Go file, the depguard
// fixtures, a provisioned test infrastructure root or the pinned linter version or its
// configuration. The workflow lint runs for
// a change under .github/workflows or .github/actions. The reference check
// (make verify-reference) runs for a change to a reference, a spec it
// compares, an inventory or the action catalogue, or under or linked by
// tools/specref; the generated check (make verify-generate) for a change
// to a file make generate reads or writes, or under or linked by one of
// the generators it runs. The cloud-controls check (infraweave-lab
// controls managed-cloud-platform, which proves the managed cloud
// platform on the fake provider) runs for a change under a cloud hosting
// environment's directory, the fake provider's fixture roots or the
// runner services root, and for a changed source of a package below
// internal/devtools/lab/managedcloudplatform, of internal/devtools/lab
// itself or of a package they link: never for a Go change alone, since
// the job takes minutes. Their lists are held to the Makefile, to
// specref's products and to the tree by this package's tests.
//
// Everything is selected, never as an error exit, when a path on the
// closed list changes (go.mod, go.sum, the Makefile, .testcoverage.yml and
// the selector itself), when the gate workflow or what it uses changes,
// the base or head does not resolve, go list fails, a feature cannot be
// read or placed, or the read map is missing, of another schema or
// undecodable. The gate workflow is a changed workflow that has a job
// named Quality gate at the head, or at the base when the head deleted it,
// or that does not parse; what it uses are the local actions and reusable
// workflows its uses: ./... values reach, through the composite actions
// and reusable workflows they name in turn. When a workflow, a used action
// or a used reusable workflow cannot be followed, or no workflow is the
// gate, every changed workflow and local action counts as used by it.
// Every section then lists all its entries, and FIPS, every Go job and
// every check are selected. A bake file whose targets cannot be listed,
// or a versions.json that does not read when a runner image is selected,
// fails the sel: the images and their matrix are named by those files.
//
// # Input and output
//
// Selection runs git and go list in the repository, reads the feature files
// under test/acceptance/features, the bake file and
// deploy/images/versions.json in the working tree and versions.json at the
// base through git, and reads the read map from --maps or downloads that
// of the record of the merge-base, or of the newest of its 50 first-parent
// ancestors that has one, through gh. Rebuilt reads the same repository,
// bake file and import graph, but no read map, and returns the images
// whose inputs changed from a commit to HEAD, which infraweave-lab
// publications reads.
// The command prints the test selection as JSON or text, or with --explain the chain
// of reasons for one entry, fips or a changed path, to standard output.
// --read renders a stored test selection instead of selecting, and the formats
// github-output and github-summary render the test selection for the gate workflow:
// one name=value line per output its jobs read, and the table of its job
// summary. The matrix builders and GateJobs, which those outputs and the Quality
// gate's expression are built from, are in this package. Nothing is
// written to the repository.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads; the
// subpackages graph, maps and repo for go list, the read map and git;
// internal/devtools/image for the bake file's targets and their names,
// and internal/devtools/image/runnerimage for the runner kinds and the
// candidates of versions.json;
// test/lab/capabilityprofile for the capability profiles and
// parallel job partitions; the gherkin parser and Cucumber tag expressions to place
// gherkin feature scenarios and match capability profiles' tags.
package testselection
