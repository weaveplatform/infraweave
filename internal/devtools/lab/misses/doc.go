// Package misses is infraweave-lab misses, the merge queue's miss report.
//
// A pull request runs only what its plan selects, and the queue runs
// everything. A test that fails in the queue outside every grouped pull
// request's plan would have passed unseen on the pull request, so it is a
// selector bug. Build reads the plans, one per grouped pull request, and
// the results of the queue's run: go test output, as -json events or as
// text, whose failed packages it takes, and cucumber reports, whose
// features with a failed or undefined step it takes. Each failure carries
// the result directories it failed in and the plans that selected it; a
// plan that selects everything selects every failure. Every plan selects
// every package, since Go's test cache, not the plan, decides which
// packages run, so only a feature can be a miss. A failure no plan
// selected is a miss.
//
// ref: docs/testing/README.md
//
// # Input and output
//
// Build reads the plan files and walks the results directory. The command
// prints the report as Markdown to standard output and, with --output,
// writes the misses as JSON, readable by its owner alone. It never fails
// for a failure it reports, only for plans or results it cannot read.
// Nothing touches the network.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads, and
// internal/devtools/lab's plan, for the plan's format, and evidence, for
// owner-only files.
package misses
