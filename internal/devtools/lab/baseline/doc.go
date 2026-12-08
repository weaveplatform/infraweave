// Package baseline is infraweave-lab baseline: main's coverage baseline,
// which each pull request's coverage gate merges for what its run skipped.
//
// A baseline holds one entry per unit system, unit/<system>, one for the
// native packages, native, one per feature file, feature/<feature>, and
// one per suite, suite/<suite>. Unit and native entries are text profiles
// from go test -coverprofile, which Go's test cache replays, so a run
// always produces them; feature and suite entries are the counters of the
// GOCOVERDIRs a recorded partition and a lab suite write. A meta file
// describes a whole binary and every feature that ran it would hold a
// copy, so the baseline keeps one copy of each in its meta directory and
// each covdata entry its counters alone, compacted to one file per binary
// with go tool covdata merge.
//
// Collect reads a run's downloaded cover-* artifacts into entries. Merge
// writes a run's baseline: the entries the run produced, and main's other
// entries while the tree still has their feature or suite, so a deleted
// feature or suite drops out. A suite entry holds what the suite's test
// binary and shared processes covered, which a run of some of its features
// covers only in part, so main's earlier suite entries stay beside the
// run's as parts, suite/<suite>@<commit>, until the others cover every
// block they alone covered.
//
// An entry recorded at an older commit holds the blocks of each file
// changed since at the file's old line ranges. Expand writes a baseline as
// one text profile for make cover without them: a feature the plan skipped
// covers nothing in a changed package, so they are uncovered statements
// the tree no longer has. Fetch downloads the coverage-baseline-<commit>
// artifact main published beside the selection maps, and Publish rekeys a
// landed run's baseline to the main commit it became. Check reads a
// baseline back as a coverage gate reads it, so a job that writes one
// publishes it only when it loads. NewCommand is infraweave-lab baseline,
// with merge, check, fetch and publish.
//
// ref: docs/testing/README.md
//
// # Input and output
//
// Merge reads the run directory and the base baseline and writes a new
// baseline directory: baseline.json, entries/<entry>/ and meta/. It runs
// go tool covdata merge and textfmt in the repository, and asks the
// repository which files changed since each suite part's commit; Expand
// asks the same of every entry's commit and writes
// <cover>/baseline/coverage.out. Publish copies between directories. Fetch
// lists and downloads one artifact through gh. The merge command prints
// what came from where as Markdown. Check reads a baseline directory and
// writes nothing.
//
// # Dependencies
//
// cobra for the command; go tool covdata through internal/devtools/lab's
// command runner; git through the caller's Changed; gh through the plan's
// maps package, which names the artifact; featuremap for the per-feature
// coverage layout.
package baseline
