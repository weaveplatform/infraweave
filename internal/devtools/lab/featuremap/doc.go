// Package featuremap writes the feature map, features.json, from a
// recorded acceptance run, and joins the maps of several runs; its maps
// command also merges recorded repository reads into the read map.
//
// A run against a deployment, whose servers are not the harness's
// subprocesses, records with RecordSuite: the suite's entry alone, every
// package that ran in any GOCOVERDIR below the run's coverage directory.
//
// A run recorded with INFRAWEAVE_ACCEPT_FEATURE_COVERAGE=1 leaves below
// its coverage directory one GOCOVERDIR per feature in by-feature, at the
// feature's path relative to test/acceptance, the GOCOVERDIR of the
// processes several features share in by-feature-shared, and
// feature-steps.json, the step definition packages each feature's steps
// matched. Recorder.Map credits each feature with the packages of its own
// directory and of the shared one in which a statement ran, so a server
// several features share selects all of them, and with its step packages.
// The test binary's own counters stay at the top of the coverage
// directory and are credited to no feature: the plan already selects
// every feature when that binary links a changed package outside the step
// packages. Recorder.Record writes the map and keeps the per-feature and
// shared directories, from which the coverage baseline takes one entry per
// feature. Join takes the union of the maps of the partitions' and
// suites' runs at one commit, as a feature whose scenarios run in several
// partitions has its coverage recorded by each, and refuses maps of two
// commits and a feature or suite that covers no package. Each entry
// records the commit whose run recorded it, its last pass, and each
// feature entry the paths confirmed selection misses joined to it. Rebase
// joins a pull request's run with main's maps: a feature or suite the run
// recorded replaces main's entry, a feature keeping main's missed paths,
// one it skipped keeps main's entry, and one no longer in the repository
// drops out. AddPaths
// joins a miss's paths into an entry, and Rekey moves a landed run's maps
// to the main commit it lands as.
//
// NewCommand is infraweave-lab maps. Its features subcommand joins the
// files it is given, with main's maps under --base, into the one --output
// names; reads merges the recordings test/repofiles writes under
// INFRAWEAVE_TEST_READS into the read map, reads.json, for --commit, with
// main's entries for the tested packages the run did not record; fetch
// downloads the maps of a commit or its newest first parent that has
// them; and publish rekeys a landed run's maps and joins the misses files
// misses --output writes.
//
// ref: docs/testing/acceptance-process.md
//
// # Input and output
//
// Recorder reads the coverage directory and runs go tool covdata textfmt
// and merge through a command.Runner; Record writes the map to the file
// it is given, readable by its owner alone, merges, and removes the
// per-feature directories and the steps record. Read reads one map; Join,
// Rebase, AddPaths and Rekey read nothing; maps features reads its
// fragments, maps reads the recording directory, both main's maps under
// --base, and maps publish the maps directory and the misses files, and
// each writes --output. The tested packages, the feature files and the
// fetched maps come through a Repository, which infraweave-lab backs with
// go list, the repository's tree and gh; nothing else touches the
// network.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads, and
// internal/devtools/lab's command, evidence, misses and plan/maps for the
// bounded commands, owner-only files, the misses file and the map's
// format, which the plan reads, and test/repofiles to merge the recorded
// reads.
package featuremap
