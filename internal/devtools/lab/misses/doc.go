// Package misses is infraweave-lab misses, the pull request's miss report.
//
// A pull request runs only the features its plan selects, so a feature an
// earlier change broke without selecting it passes unseen until a later
// plan selects it. When a pull request's job fails, CI runs each failed
// feature again on the pull request's base, and a feature that fails there
// too is a confirmed miss of an earlier change: main is red. Failed reads
// a results directory, a subdirectory per job, taking each cucumber
// report's features with a failed or undefined step and the capability
// profile, parallel job partition and FIPS mode from the job's
// result.json; Reruns groups them into the runs the base needs. Build reads the pull request's results and the base's
// reruns, confirms each feature that failed on both, and gives each
// confirmed miss the paths changed between the feature's recorded commit
// in main's maps, its last pass, and the base: the change that broke it
// is among them, and maps publish joins them into the feature's entry, so
// the plan selects the feature when they change again. Every plan selects
// every package, since Go's test cache, not the plan, decides which
// packages run, so only a feature can be a miss. NewCommand is
// infraweave-lab misses, with its rerun subcommand.
//
// ref: docs/testing/README.md
//
// # Input and output
//
// Failed and Build walk the results directories and Build reads main's
// features.json and runs git diff --no-renames --name-only -z through the
// Git it is given. The command prints the report as Markdown to standard
// output and, with --output, writes the confirmed misses as JSON, readable
// by its owner alone, which ReadOutput reads back; rerun prints the runs
// as JSON. Neither fails for a failure it reports, only for results, maps
// or a base it cannot read. Nothing touches the network.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads;
// internal/devtools/lab's plan and plan/maps, for the acceptance directory
// and the feature map's format, and evidence, for owner-only files; git
// through the caller's Git.
package misses
