// Package maps reads the selection map each pull request's run records and
// main publishes: reads.json, the read map, what each package's tests read
// from the repository. It is strict JSON of Schema 4 with the commit it
// belongs to:
//
//	{"schema": 4, "commit": "<40 hex>",
//	 "reads": {"<package dir>": {"files": ["<path>"], "dirs": ["<dir>"],
//	   "sources": {"<recording job>": {"files": ["<path>"], "dirs": ["<dir>"]}}}}}
//
// Paths are relative to the repository. The directory "." is the root's
// listing: the names directly at the root. Each source is what one
// recording job read for the package, such as unit-linux,
// go-acceptance-packages or a parallel job partition's ID; files and dirs
// are their Union, which the test selection reads. A map of another schema, with an
// unknown key, whose union differs from its sources or that does not
// decode is refused with ErrMaps.
//
// # Input and output
//
// Load reads reads.json from a directory and ignores any other file there;
// Parse and ParseReads decode the file's bytes.
//
// The record of a commit of main is the pair of GitHub Actions artifacts
// selection-maps-<commit> and coverage-baseline-<commit> that describe its
// tree. Published finds the pair a run on main of this repository
// uploaded; an artifact of the same name from another branch or a fork is
// never read. Landed finds, before the publish workflow has rekeyed them,
// the selection-maps-<M> and coverage-baseline-<M> artifacts of the landed
// pull request's successful run whose test selection artifact names a merge commit M
// with the commit's tree. A run whose test selection was not due to record one of
// them uploads none, and the record takes that of the commit's first
// parent, at most LandedDepth parents deep; one that was due and is
// missing leaves no record. A commit merged behind main or with a red
// run, and a direct push, have neither. Fetch takes the record of the
// first of a first-parent chain that has one, a landed one only among the
// first LandedDepth, downloads its maps and rekeys them to that commit;
// Require refuses a commit without a record with ErrNoRecord rather than
// take an ancestor's beyond what Landed takes. Contributions finds the
// coverage baselines the runs on main of Contributors uploaded, which hold
// the coverage no pull request's run records. An artifact that holds any
// file but reads.json is refused. Every lookup goes through gh api;
// nothing is written.
//
// # Dependencies
//
// The standard library, and gh on PATH for Command.
package maps
