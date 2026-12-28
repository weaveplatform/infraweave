// Package baseline is infraweave-lab baseline: main's coverage baseline,
// which each pull request's coverage gate merges for what its run skipped.
//
// A baseline holds one entry per unit system, unit/<system>, one for the
// Go acceptance packages, go-acceptance-packages, one per capability
// profile,
// capability-profile/<hosting-environment>/<name>, and one per
// parallel job partition,
// capability-profile/<hosting-environment>/<capability-profile>/<parallel job partition>.
// Unit and go-acceptance-packages entries are text profiles from go test
// -coverprofile, which Go's test cache replays, so a run always produces
// them; the other entries are the counters of the GOCOVERDIRs a
// parallel job partition's and a capability profile's run write. A meta file
// describes a whole binary and every entry whose run ran it would hold a
// copy, so the baseline keeps one copy of each in its meta directory and
// each covdata entry its counters alone, compacted to one file per binary
// with go tool covdata merge.
//
// Collect reads a run's downloaded cover-* artifacts into entries,
// matching each artifact name exactly against the tree's capability
// profiles and parallel job partitions. Merge writes a run's baseline: the
// entries the run produced, and main's other entries while the tree still
// has their capability profile or parallel job partition, so a deleted
// one drops out. A capability profile's or parallel job partition's entry
// holds what its run covered, which a run of some of its features covers
// only in part, so main's earlier such entries stay beside
// the run's as parts, <entry>@<commit>, until the others cover every block
// they alone covered.
//
// An entry recorded at an older commit holds the blocks of each file
// changed since at the file's old line ranges. Expand writes a baseline as
// one text profile for make cover without them: a parallel job partition
// the test selection skipped covers nothing in a changed package, so they are uncovered statements
// the tree no longer has. Fetch downloads the baseline of a commit's
// record: the coverage-baseline-<commit> artifact main published beside
// the selection maps, or the landed pull request's run's of the same tree,
// which it rekeys as Publish does, or, when that run recorded no
// coverage, the first parent's the landed record names; it refuses a
// commit without a record with ErrNoBaseline. Publish rekeys a landed run's baseline to the main
// commit it became. Check reads a
// baseline back as a coverage gate reads it, so a job that writes one
// publishes it only when it loads. NewCommand is infraweave-lab baseline,
// with merge, check, fetch and publish.
//
// A main-only entry is that of a capability profile no pull request runs,
// Tree.MainOnly. Its workflow's run on main uploads its coverage as a
// baseline of its own, and Contribute joins every such upload of a commit
// the checkout descends from into a baseline: the newest commit's coverage
// is the entry and the older ones' its parts. The fetch and publish
// commands both end with it, so no run writes main's baseline and none that
// end together can lose another's coverage. FetchMainOnly takes the
// main-only entries alone, for a run that produces every other entry
// itself.
//
// ref: docs/testing/README.md
//
// # Input and output
//
// Merge reads the run directory and the base baseline and writes a new
// baseline directory: baseline.json, entries/<entry>/ and meta/. It runs
// go tool covdata merge and textfmt in the repository, and asks the
// repository which files changed since each part's commit; Expand
// asks the same of every entry's commit and writes
// <cover>/baseline/coverage.out. Publish copies between directories. Fetch
// looks the record up and downloads one artifact through gh; Contribute
// downloads each upload it joins and asks the repository for the commits
// the checkout descends from. The merge command prints what came from
// where, and fetch and publish the main-only entries, as Markdown. Check reads a baseline directory and
// writes nothing.
//
// # Dependencies
//
// cobra for the command; go tool covdata through internal/devtools/lab's
// command runner; git through the caller's Changed and Ancestry; gh through the test selection's
// maps package, which finds the record.
package baseline
