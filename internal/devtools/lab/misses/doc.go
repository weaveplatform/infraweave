// Package misses is infraweave-lab misses, the pull request's miss report.
//
// A pull request runs only the parallel job partitions and capability
// profiles its test selection selects, so a feature an earlier change broke without
// selecting it passes unseen until a later test selection selects it. When a pull
// request's job fails, CI runs each failed feature again on the pull
// request's base, and a feature that fails there the same way is a
// confirmed miss of an earlier change: main is red, and the failure is
// not the pull request's. Every confirmed miss is a bug in the selector,
// which is fixed in the selector's code. Failed reads a results directory,
// a subdirectory per job, taking each cucumber report's features with a
// failed or undefined step, each failing gherkin feature scenario's name
// and first failed or undefined step (keyword, text and line), and the capability profile,
// parallel job partition and FIPS mode from the job's result.json; Reruns
// groups them into the runs the base needs.
//
// Build reads the pull request's results and the base's reruns and
// confirms a feature that failed on both only when it failed the same way:
// a gherkin feature scenario failed on both sides in the same step, and
// that step is one of the feature's own that ran past setup. A failure in
// setup came before the gherkin feature scenario's own steps: a Before
// hook, which godog reports on the first step, or a dependency the
// gherkin feature scenario's tags name that the Docker daemon would not start, as
// when a registry refuses the runner's login, which the harness reports,
// prefixed with the tag, from the step that first uses it, in a Background
// or the gherkin feature scenario. A feature whose every failure
// on either side came in setup is not confirmed, failed in setup; one with
// no shared step is not confirmed, failed differently on the base. Either
// is no miss: a runner's outage fails the pull request and its base alike
// and says nothing of main. A pull request can merge while its run fails:
// a feature that a merged pull request's own run failed the same way was
// selected, so main is red but it is no miss either, and the report names
// that pull request. Every test selection selects
// every package, since Go's test cache, not the sel, decides which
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
// that main is red and the selector is to be fixed, then naming each
// feature that failed on the base too but is not confirmed, with its
// reason, and each that merged while failing, with its pull request, and, with --output, writes the base and each confirmed miss's
// feature, capability profile, parallel job partition and FIPS mode as
// JSON, readable by its owner alone, for the selector-miss issue; the
// features not confirmed or merged while failing stay out of it. rerun prints the runs as JSON.
// Neither fails for a failure it reports, only for results or a base it
// cannot read. Nothing touches the network.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads;
// internal/devtools/lab's sel, for the acceptance directory, and
// evidence, for owner-only files.
package misses
