// Package fipsgate is the fips-only check: every certified FIPS shard a
// change selects must have passed on the exact source the run tested.
//
// Each FIPS job records its shard's receipt with Record: the job step's
// outcome, the tested source and run (revision.Identity), the seconds the shard
// took and, for a passing shard, its proof: a parallel job partition's
// gherkin feature scenario and step census, every step passed, or go-acceptance-packages' certified crypto
// mode. Validate takes the test selection's FIPS matrix, whose shards Catalogue
// checks, the FIPS jobs' results and every receipt of the run's attempts,
// and passes only when each selected shard's latest attempt succeeded with
// its proof on the tested source, refusing duplicate, foreign and future
// receipts. A partial rerun keeps an earlier attempt's success.
//
// NewCommand is infraweave-lab fips-gate, whose record and check
// subcommands the fips-unit, fips-tests and fips-only jobs call.
//
// # Input and output
//
// record reads the start-time file, the shard's cucumber report or crypto
// mode below the checkout, the environment's PR_HEAD, PR_BASE,
// GITHUB_RUN_ID and GITHUB_RUN_ATTEMPT and git's commit and tree, and
// writes result.json and revision.json. check reads every result.json
// below its directory and FIPS_CHILDREN, and writes summary.json and its
// lines on standard output. Every file is written readable by its owner
// alone; nothing touches the network.
//
// # Dependencies
//
// internal/devtools/lab/acceptancerun for the cover directories and the
// cucumber census, revision for the tested source and its revision.json,
// and evidence for owner-only files.
package fipsgate
