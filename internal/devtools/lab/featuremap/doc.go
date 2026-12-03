// Package featuremap writes the feature map, features.json, from a
// recorded acceptance run, and joins the maps of several runs; its maps
// command also merges recorded repository reads into the read map.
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
// packages. Recorder.Merge then merges the per-feature and shared
// directories into the coverage directory and removes them, leaving the
// counters an unrecorded run writes there. Join takes the union of the
// maps of the partitions' runs at one commit, as a feature whose
// scenarios run in several partitions has its coverage recorded by each,
// and refuses maps of two commits and a feature that covers no package.
// NewCommand is infraweave-lab maps, whose features subcommand joins the
// files it is given into the one --output names, and whose reads
// subcommand merges the recordings test/repofiles writes under
// INFRAWEAVE_TEST_READS into the read map, reads.json, for --commit.
//
// ref: docs/testing/acceptance-process.md
//
// # Input and output
//
// Recorder reads the coverage directory and runs go tool covdata textfmt
// and merge through a command.Runner; Record writes the map to the file
// it is given, readable by its owner alone, merges, and removes the
// per-feature directories and the steps record. Read reads one map; Join
// reads nothing; maps features reads its fragments and maps reads the
// recording directory, and each writes --output.
// Nothing touches the network.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads, and
// internal/devtools/lab's command, evidence and plan/maps for the bounded
// commands, owner-only files and the map's format, which the plan reads,
// and test/repofiles to merge the recorded reads.
package featuremap
