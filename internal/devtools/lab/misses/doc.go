// Package misses is infraweave-lab misses, the pull request's miss report.
//
// A pull request runs only the parallel job partitions and capability
// profiles its plan selects, so a feature an earlier change broke without
// selecting it passes unseen until a later plan selects it. When a pull
// request's job fails, CI runs each failed feature again on the pull
// request's base, and a feature that fails there too is a confirmed miss
// of an earlier change: main is red, and the failure is not the pull
// request's. Every confirmed miss is a bug in the selector, which is fixed
// in the selector's code. Failed reads a results directory, a subdirectory
// per job, taking each cucumber report's features with a failed or
// undefined step and the capability profile, parallel job partition and
// FIPS mode from the job's result.json; Reruns groups them into the runs
// the base needs. Build reads the pull request's results and the base's
// reruns and confirms each feature that failed on both. Every plan selects
// every package, since Go's test cache, not the plan, decides which
// packages run, so only a feature can be a miss. The reruns stay per
// feature: a rerun on the base proves a failure, and rerunning only the
// failed features costs less than rerunning their parallel job partition.
// NewCommand is infraweave-lab misses, with its rerun subcommand.
//
// ref: docs/testing/README.md
//
// # Input and output
//
// Failed and Build walk the results directories. The command prints the
// report as Markdown to standard output, saying for each confirmed miss
// that main is red and the selector is to be fixed, and, with --output,
// writes the base and each confirmed miss's feature, capability profile,
// parallel job partition and FIPS mode as JSON, readable by its owner
// alone, for the selector-miss issue; rerun prints the runs as JSON.
// Neither fails for a failure it reports, only for results or a base it
// cannot read. Nothing touches the network.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads;
// internal/devtools/lab's plan, for the acceptance directory, and
// evidence, for owner-only files.
package misses
