// Package gocache is infraweave-lab gocache: it carries Go's build and
// test cache from a pull request's run to main, which saves it for the
// next pull requests to restore.
//
// A pull request's Actions cache is scoped to its branch, so main cannot
// restore it. Each job that builds and tests on the cache restored from
// main ages every entry with Aged, packs the entries it used or wrote with
// Pack into an artifact, and the push to main unpacks the landed run's
// artifacts with Unpack on each system and saves the result as main's
// cache. Go sets an entry's time to the time of use only when the time is
// more than an hour old, so Aged sets every entry's time two hours back
// and the entries whose time is later are the job's. Go also keeps the
// time of an output it writes again with the same content, so Pack adds
// the output each of the job's index entries names.
//
// ref: docs/testing/README.md
//
// # Input and output
//
// Aged changes the times of a cache directory's entries. Pack reads them
// and writes a zstd-compressed tar of the entries newer than a time and
// the outputs their index entries name.
// Unpack reads archives and writes their entries into a cache directory.
// The commands print the age time, a Markdown line of what was packed and
// a count of what was unpacked.
//
// # Dependencies
//
// cobra for the command; klauspost/compress for zstd.
package gocache
