// Package revision names and records the revision a CI job tested: the
// pull request's head and base, the checked-out commit and its tree, and
// the workflow run and attempt.
//
// Identity reads the source and run, and Write writes it as revision.json,
// the file every job that records coverage, reads or a FIPS receipt
// uploads as its validation- artifact. Write is the one writer of
// revision.json: NewCommand is infraweave-lab revision, whose record
// subcommand the test jobs call, and fipsgate's record writes the file
// beside a FIPS shard's receipt through the same function.
//
// # Input and output
//
// Identity reads PR_HEAD, PR_BASE, GITHUB_RUN_ID and GITHUB_RUN_ATTEMPT
// through the getenv it is given and runs git rev-parse HEAD and
// HEAD^{tree} through the git it is given. Write creates its directory and
// writes revision.json readable by its owner alone. Nothing touches the
// network.
//
// # Dependencies
//
// cobra for the command, and evidence for the owner-only file and its
// JSON layout.
package revision
