// Package changed is infraweave-lab changed: whether a scheduled job has
// something to run, because something it covers changed since its last
// pass.
//
// Nothing reruns unchanged code on a schedule, so a scheduled job runs
// only when an input changed since the newest run in which it passed.
// LastPass finds that run among the workflow's newest completed runs on
// main: one in which every job of the job's name, or matrix leg of it,
// concluded success, so a run that skipped the job is no pass. Decide
// diffs the pass's commit to HEAD and reports a change for a changed path
// a path pattern matches, for an input of the main-module packages that
// named package patterns and their tests depend on, for a plan from the
// pass that selects a feature of a named parallel job partition or
// everything, and for an inputs file that differs from the one the pass
// uploaded as inputs-<job>. Whatever it cannot establish counts as a
// change, so the job runs. Write prints the decision as one Markdown line, and the
// command appends run=<true|false> and last-pass=<commit> to --output,
// $GITHUB_OUTPUT in Actions.
//
// ref: decision 0016
//
// # Input and output
//
// It runs gh api against the repository's workflow runs, jobs and
// artifacts, git cat-file and git diff in the repository, go list, and
// the plan from the pass's commit, all through the Tools it is given;
// reads the --inputs file; prints to standard output; and appends to the
// --output file. It changes nothing else.
//
// # Dependencies
//
// cobra for the command, whose settings infraweave-lab loads, and
// internal/devtools/lab's plan, for the plan's format.
package changed
