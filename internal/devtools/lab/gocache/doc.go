// Package gocache is infraweave-lab gocache: it carries Go's build and
// test cache from a pull request's run to main, which saves it for the
// next pull requests to restore, and waits for main to save the cache a
// pull request's jobs restore.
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
// A pull request's jobs restore the cache of the commit their checkout
// merges into, which main's publish run of that commit saves minutes after
// the push. Waiter.Wait waits for that run's go cache job of each system,
// PublishWorkflow's legs of CacheJobName, within PublishBound of the run's
// start. It does not wait when the commit has no publish run, when the
// run's cache jobs were skipped or it ended without them, or when the
// bound has passed; the jobs then restore the newest older cache.
//
// ref: docs/testing/README.md
//
// # Input and output
//
// Aged changes the times of a cache directory's entries. Pack reads them
// and writes a zstd-compressed tar of the entries newer than a time and
// the outputs their index entries name.
// Unpack reads archives and writes their entries into a cache directory.
// Waiter.Wait reads a commit's publish runs and a run's jobs through
// Actions, which NewActions reads from the GitHub API with a token that
// has actions: read, and returns a Result. NewRuns reads a workflow's
// pull-request runs of a head through the same client, for the wait
// infraweave-lab maps makes for a landed run.
// The commands print the age time, a Markdown line of what was packed, a
// count of what was unpacked and a Markdown line of how the wait ended;
// wait also prints each change of the publish run it reads to standard
// error.
//
// # Dependencies
//
// cobra for the command; klauspost/compress for zstd; go-github for the
// Actions API.
package gocache
